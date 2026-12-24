package index

import (
	"fmt"
	"slices"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ddl"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// Capture accompanies one genuine DDL build. It includes evaluated exclusions
// and NULL hash keys that intentionally have no physical index entry.
type BuildCapture struct {
	Progress BuildProgress
	Index    *catalog.Relation
	Outputs  []storage.IndexOutput
}

// UtilitySnapshotHost is the statement host of an ALTER COLUMN TYPE index
// rebuild. The existing index pipeline selects the actual index targets;
// snapshot admission happens before any of their executable recipes open.
type UtilitySnapshotHost interface {
	PrepareUtilityIndexSnapshot(catalog.Read, []*catalog.Relation) error
}

type AlterIndexBuild struct {
	Root    *storage.IndexRoot
	Index   *catalog.Relation
	Store   *storage.Relation
	Outputs []storage.IndexOutput
}

// TYPE reconstruction and changed-value validation share stable dependency keys.
func UniqueIndexTypeAffected(definition *catalog.IndexDefinition, transformations []ColumnTransformation) bool {
	for _, change := range transformations {
		if indexAttributeAffected(definition, change.Attribute) {
			return true
		}
	}
	return false
}

func uniqueIndexValuesAffected(definition *catalog.IndexDefinition, transformations []ColumnTransformation, generations []int32) bool {
	if UniqueIndexTypeAffected(definition, transformations) {
		return true
	}
	for _, attribute := range generations {
		if indexAttributeAffected(definition, attribute) {
			return true
		}
	}
	return false
}

func indexAttributeAffected(definition *catalog.IndexDefinition, attribute int32) bool {
	if slices.Contains(definition.Include, attribute) {
		return true
	}
	dependent := func(ref ids.ObjectRef) bool {
		return ref.Address.ClassID == definition.Parent.ClassID && ref.Address.ObjectID == definition.Parent.ObjectID && ref.Address.SubID == attribute
	}
	for _, key := range definition.Keys {
		if key.Derived == nil {
			if key.Attribute == attribute {
				return true
			}
		} else {
			for _, ref := range key.Derived.Dependencies {
				if dependent(ref) {
					return true
				}
			}
		}
	}
	if predicate := definition.Predicate; predicate != nil {
		for _, ref := range predicate.Dependencies {
			if dependent(ref) {
				return true
			}
		}
	}
	return false
}

// TYPE must fail at Execute, including private writes. Merge overlay successors
// before building a real unique root; this is not a commit-only integrity fence.
func ValidateAlterIndexBuilds(
	evaluation *exec.Context,
	view access.View,
	env DisclosureEnv,
	candidate catalog.Read,
	parent *catalog.Relation,
	store *storage.Relation,
	writes []storage.RowVersion,
	deletes *visibility.PrivateDeletes,
	schema string,
	output sqltype.OutputEnvironment,
	transformations []ColumnTransformation,
	generations []int32,
	added []ids.ObjectAddress,
	physicalRewrite bool,
	withOwner func(func(*exec.Context) error) error,
) (map[string]*AlterIndexBuild, error) {
	ctx := evaluation.Context
	if parent.Partition != nil {
		return nil, nil
	}
	var indexes []*catalog.Relation
	if physicalRewrite || len(transformations) != 0 || len(generations) != 0 {
		for _, index := range catalog.OfKind[*catalog.Relation](candidate.Descriptors()) {
			if index.SQLIndex == nil || index.SQLIndex.Parent != parent.Address() || !index.SQLIndex.Ready || !index.SQLIndex.Live || !index.SQLIndex.Valid {
				continue
			}
			if !slices.Contains(added, index.Address()) && (physicalRewrite || uniqueIndexValuesAffected(index.SQLIndex, transformations, generations)) {
				indexes = append(indexes, index)
			}
		}
	}
	for _, address := range added {
		index, ok := candidate.Relation(address)
		if !ok || index.SQLIndex == nil || index.SQLIndex.Parent != parent.Address() {
			return nil, ids.ErrCatalogReplaced
		}
		indexes = append(indexes, index)
	}
	if len(indexes) == 0 {
		return nil, nil
	}
	slices.SortFunc(indexes, func(a, b *catalog.Relation) int {
		if a.Address().ObjectID < b.Address().ObjectID {
			return -1
		}
		if a.Address().ObjectID > b.Address().ObjectID {
			return 1
		}
		return 0
	})
	if host, ok := evaluation.LiveHost().(UtilitySnapshotHost); ok {
		if err := host.PrepareUtilityIndexSnapshot(candidate, indexes); err != nil {
			return nil, err
		}
	}
	builds := make(map[string]*AlterIndexBuild, len(indexes))
	validationStore, err := BuildVisibleStore(ctx, store, writes, deletes)
	if err != nil {
		return nil, err
	}
	view.Recapture(candidate)
	build := func(local *exec.Context) error {
		local.Catalog, local.Output = candidate, output
		named := false
		for _, index := range indexes {
			var capture *BuildCapture
			if index.SQLIndex.HasRuntimeDomainConversion() && !named {
				var err error
				local.Input.TypeDiagnosticName, err = env.TypeDiagnosticNames(view)
				if err != nil {
					return err
				}
				named = true
			}
			if index.SQLIndex.HasRuntimeDomainConversion() || len(writes) != 0 || index.SQLIndex.Method == catalog.BrinMethod {
				capture = &BuildCapture{Index: index, Outputs: make([]storage.IndexOutput, len(validationStore.Versions))}
			}
			method, err := exec.InitializeIndexMethod(local, index.SQLIndex.MethodIdentity())
			if err != nil {
				return err
			}
			root, err := BuildRelationIndexRoot(local, parent, index, method, validationStore, capture)
			if err != nil {
				return err
			}
			if index.SQLIndex.Valid || index.SQLIndex.Constraint != nil {
				if err := (KeyCheck{
					Parent:   parent,
					Index:    index,
					Schema:   schema,
					Output:   output,
					View:     &view,
					Env:      env,
					Building: true,
					Input:    local.FunctionInput(),
				}).Root(ctx, root); err != nil {
					return err
				}
			}
			built := &AlterIndexBuild{Index: index, Root: root, Store: validationStore}
			if capture != nil {
				built.Outputs = capture.Outputs
			}
			builds[index.Name()] = built
		}
		return nil
	}
	// Selection and retention precede the restricted execution environment.
	// Metadata-only/unselected indexes do not enter it or evaluate recipes.
	if withOwner != nil {
		err = withOwner(build)
	} else {
		err = build(evaluation)
	}
	if err != nil {
		return nil, err
	}
	return builds, nil
}

// A genuine DDL build is reusable even with an own overlay: derive the baseline
// from produced entries, and carry exact private pins rather than invoking SQL.
func PrepareAlterIndexRoots(
	evaluation *exec.Context,
	changes *session.Journal,
	source catalog.Read,
	parent *catalog.Relation,
	baseline *storage.Relation,
	validated map[string]*AlterIndexBuild,
	metadataOnly bool,
) error {
	if parent.Partition != nil {
		return nil
	}
	var positions map[RowIdentity]int
	for _, build := range validated {
		if build.Store != baseline {
			var err error
			positions, err = BuildPositions(evaluation.Context, baseline)
			if err != nil {
				return err
			}
			break
		}
	}
	for _, build := range validated {
		descriptor, changed := changes.Descriptors[build.Index.Address()]
		if !changed {
			descriptor = evaluation.Catalog.Get(build.Index.Address())
		}
		index, ok := descriptor.(*catalog.Relation)
		if !ok || !SameIndexKeySemantics(build.Index, index) {
			return ids.ErrCatalogReplaced
		}
		var root *storage.IndexRoot
		err := asMaintenanceOwner(evaluation, parent, func(local *exec.Context) (err error) {
			root, err = build.BaselineRoot(local, index, baseline, positions)
			return err
		})
		if err != nil {
			return err
		}
		RetainIndexBuild(changes, index, baseline, root)
	}
	for address, descriptor := range changes.Descriptors {
		index, ok := descriptor.(*catalog.Relation)
		if !ok || index.SQLIndex == nil || index.SQLIndex.Parent != parent.Address() || !index.SQLIndex.Ready || !index.SQLIndex.Live || !index.SQLIndex.Valid {
			continue
		}
		if build := validated[index.Name()]; build != nil && build.Index.Address() == address && SameIndexKeySemantics(build.Index, index) {
			continue
		}
		if candidate, produced := JournalIndexesOrZero(changes).Candidates[address]; produced && candidate.MatchesIndex(index, baseline) {
			continue
		}
		if original := changes.Originals[address]; original == descriptor {
			continue
		}
		if metadataOnly {
			if previous, ok := source.Relation(address); ok && SameIndexKeySemantics(previous, index) {
				continue
			}
		}
		var root *storage.IndexRoot
		err := asMaintenanceOwner(evaluation, parent, func(local *exec.Context) (err error) {
			root, err = BuildRelationIndexRoot(local, parent, index, index.SQLIndex.Method, baseline, nil)
			return err
		})
		if err != nil {
			return err
		}
		RetainIndexBuild(changes, index, baseline, root)
	}
	return evaluation.Context.Err()
}

type ColumnTransformation struct {
	Attribute    int32
	Expression   expr.Expr
	Dependencies []catalog.ExpressionDependency // Original USING binder manifest; borrowed by serial execution preparation.
	Rewrite      bool
	EventRewrite bool // PostgreSQL semantic heap rewrite, independent of native representation replacement.
}

// A TYPE action rebuilds each affected constraint/backing relation as one
// removal-and-create candidate, retaining the parent and stable attribute keys.
// The caller rebuilds the NOT NULL constraints next.
func RebuildAlterUniques(h Host, parent *catalog.Relation, transformations []ColumnTransformation) (*catalog.Relation, error) {
	if len(transformations) == 0 {
		return parent, nil
	}
	var next *catalog.Relation
	for i, old := range parent.Constraints.Unique {
		idx, ok := h.StageBase().Relation(old.Index)
		if !ok {
			// A TYPE-reminted standalone index was already rebuilt before its
			// USING INDEX attachment. Do not allocate another backing identity.
			if current, exists := h.Stage().Get(old.Index).(*catalog.Relation); exists && current.SQLIndex != nil {
				continue
			}
			return nil, fmt.Errorf("stuntgres: invalid TYPE unique backing index")
		}
		if idx.SQLIndex == nil {
			return nil, fmt.Errorf("stuntgres: invalid TYPE unique backing index")
		}
		if current, exists := h.Stage().Get(old.Index).(*catalog.Relation); exists && current.SQLIndex != nil {
			idx = current
		}
		if !UniqueIndexTypeAffected(idx.SQLIndex, transformations) {
			continue
		}
		if next == nil {
			clone := *parent
			clone.Constraints.Unique = slices.Clone(parent.Constraints.Unique)
			next = &clone
		}
		c := &next.Constraints.Unique[i]
		if err := h.RemoveInternalObject(stageRef(h, old.Index), false); err != nil {
			return nil, err
		}
		var err error
		c.OID, err = h.AllocateOID()
		if err != nil {
			return nil, err
		}
		id, err := h.AllocateOID()
		if err != nil {
			return nil, err
		}
		c.Index = ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: id}
		clone := *idx
		clone.ObjectAddress = c.Index
		clone.StorageLocator = 0
		clone.ObjectRevision, err = h.Revision()
		if err != nil {
			return nil, err
		}
		definition := *idx.SQLIndex
		definition.Keys = slices.Clone(idx.SQLIndex.Keys)
		definition.Constraint = UniqueBacking(c)
		clone.SQLIndex = &definition
		clone.Columns = slices.Clone(idx.Columns)
		var operators []sqltype.ExclusionOperator
		if c.WithoutOverlaps {
			lastSlot := slices.Index(parent.Attributes, c.Attributes[len(c.Attributes)-1])
			if lastSlot < 0 || !sqltype.IsRangeInspectType(parent.Columns[lastSlot].Usage.Type) {
				colName := ""
				if lastSlot >= 0 {
					colName = parent.Columns[lastSlot].Name
				}
				return nil, sqlstate.New("42804", fmt.Sprintf(`column "%s" in WITHOUT OVERLAPS is not a range or multirange type`, colName))
			}
			operators = make([]sqltype.ExclusionOperator, len(definition.Keys))
		}
		for j, key := range definition.Keys {
			attribute, expression, err := CatalogKey(parent, key)
			if err != nil || expression != nil {
				return nil, fmt.Errorf("stuntgres: invalid TYPE unique key")
			}
			slot := slices.Index(parent.Attributes, attribute)
			clone.Columns[j].Name = parent.Columns[slot].Name
			clone.Columns[j].Usage = parent.Columns[slot].Usage
			class, err := defaultUniqueKeyClass(h.StageBase(), definition.MethodIdentity(), clone.Columns[j].Usage.Type)
			if err != nil {
				return nil, err
			}
			if c.WithoutOverlaps {
				op, err := routine.BindTemporalKeyOperator(h.StageBase(), clone.Columns[j].Usage, class, j == len(definition.Keys)-1)
				if err != nil {
					return nil, err
				}
				operators[j] = op
			}
			definition.Keys[j].Class = class
			clone.Columns[j].OriginTable = uint32(id)
		}
		if c.WithoutOverlaps {
			definition.Exclusion = operators
			c.Operators = operators
		}
		for j, attribute := range definition.Include {
			slot := slices.Index(parent.Attributes, attribute)
			column := &clone.Columns[len(definition.Keys)+j]
			column.Name, column.Usage, column.OriginTable = parent.Columns[slot].Name, parent.Columns[slot].Usage, uint32(id)
		}
		for j, column := range clone.Columns {
			if column.Name != idx.Columns[j].Name {
				clone.Index = make(map[string]int, len(clone.Columns))
				for slot, renamed := range clone.Columns {
					clone.Index[renamed.Name] = slot
				}
				break
			}
		}
		if err := h.Stage().Create(&clone); err != nil {
			return nil, err
		}
	}
	if next == nil {
		return parent, nil
	}
	if err := h.Stage().Replace(next); err != nil {
		return nil, err
	}
	return next, nil
}

// stageRef is the reference to address in the stage's base catalog.
func stageRef(h ddl.StageAccess, address ids.ObjectAddress) ids.ObjectRef {
	base := h.StageBase()
	return base.CatalogOwner().Domain.Ref(base.Epoch(), address)
}
