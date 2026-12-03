package index

import (
	"fmt"
	"slices"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ddl"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func transformIndexKeys(h Host, auth ddl.Authority, parent *catalog.Relation, keys []parser.IndexKey, input sqltype.InputEnvironment) ([]ExpressionTransform, error) {
	var transforms []ExpressionTransform
	for i, key := range keys {
		if key.Expression == nil {
			continue
		}
		if transforms == nil {
			transforms = make([]ExpressionTransform, len(keys))
		}
		transformed, err := h.TransformIndexExpression(auth, parent, key.Expression, nil, input)
		if err != nil {
			return nil, err
		}
		transforms[i] = transformed
	}
	return transforms, nil
}

// CreatePlan is a CREATE INDEX decision: the index descriptor to stage, its
// name key and namespace (for the IF NOT EXISTS recheck after a conflict),
// or Skip when IF NOT EXISTS found the name taken.
type CreatePlan struct {
	Relation  *catalog.Relation
	Key       ids.NameKey
	Namespace ids.ObjectRef
	Skip      bool
}

// PrepareCreate keeps parse transformation separate from physical-definition
// admission. TEMP predicate/key transformation precedes destination consumption;
// destination checks precede method lookup, physical clauses and provider work.
// Permanent creation retains its existing admission order.
func PrepareCreate(
	h Host,
	auth ddl.Authority,
	parent *catalog.Relation,
	s *parser.CreateIndex,
	input sqltype.InputEnvironment,
	reservedNames []ids.NameKey,
) (CreatePlan, error) {
	trusted, err := h.TrustedRestoreDestination(auth, "index")
	if err != nil {
		return CreatePlan{}, err
	}
	if len(s.Keys)+len(s.Include) > 32 {
		return CreatePlan{}, sqlstate.New("54011", "cannot use more than 32 columns in an index")
	}
	if parent.RelationKind != catalog.TableRelation &&
		parent.RelationKind != catalog.MaterializedViewRelation &&
		parent.RelationKind != catalog.PartitionedRelation {
		if parent.RelationKind == catalog.IndexRelation {
			return CreatePlan{}, &sqlstate.Error{
				Severity:            "ERROR",
				SeverityUnlocalized: "ERROR",
				Code:                "42809",
				Message:             fmt.Sprintf(`cannot open relation "%s"`, parent.Name()),
				Detail:              "This operation is not supported for indexes.",
			}
		}
		kind, _ := h.RelationDiagnostic(auth, parent)
		return CreatePlan{}, &sqlstate.Error{
			Severity:            "ERROR",
			SeverityUnlocalized: "ERROR",
			Code:                "42809",
			Message:             fmt.Sprintf(`cannot create index on relation "%s"`, parent.Name()),
			Detail:              fmt.Sprintf("This operation is not supported for %ss.", kind),
		}
	}
	ns := ddl.ObjectRef(h, auth, parent.Namespace())
	// A trusted Restore already proved its authority above, so the 42501
	// exception of CheckCreateIn applies exactly to it.
	if err = h.CheckCreateIn(auth, ns); err != nil {
		return CreatePlan{}, err
	}
	var predicateTransform ExpressionTransform
	var keyTransforms []ExpressionTransform
	if parent.Persistence == "temporary" {
		predicateTransform, err = h.TransformIndexPredicate(auth, parent, s.Predicate, input)
		if err != nil {
			return CreatePlan{}, err
		}
		keyTransforms, err = transformIndexKeys(h, auth, parent, s.Keys, input)
		if err != nil {
			return CreatePlan{}, err
		}
		if err := h.CheckCreationTablespace(auth, parent.Persistence, parent.Partition != nil); err != nil {
			return CreatePlan{}, err
		}
	}
	view := h.AccessView(auth).Catalog
	method, err := resolveIndexMethod(view, s)
	if err != nil {
		return CreatePlan{}, err
	}
	physical, err := h.InitializeIndexMethod(auth, method)
	if err != nil {
		return CreatePlan{}, err
	}
	if err := validateIndexMethod(s, physical, method.Name()); err != nil {
		return CreatePlan{}, err
	}
	partialConcurrent := s.Concurrent.Character != 0 && s.Predicate != nil
	if partialConcurrent && (s.Unique || physical != catalog.BtreeMethod ||
		parent.RelationKind != catalog.TableRelation ||
		(parent.Persistence != "" && parent.Persistence != "logged") ||
		catalog.HierarchyRelation(parent) || catalog.InheritanceParticipant(view, parent)) {
		return CreatePlan{}, sqlstate.New("0A000", "partial concurrent indexes are unsupported")
	}
	if len(s.Options) != 0 {
		if err := validateIndexReloptions(s.Options, physical, false); err != nil {
			return CreatePlan{}, err
		}
	}
	if parent.Persistence != "temporary" {
		predicateTransform, err = h.TransformIndexPredicate(auth, parent, s.Predicate, input)
		if err != nil {
			return CreatePlan{}, err
		}
	}
	predicate, err := h.CompleteIndexPredicate(auth, parent, predicateTransform)
	if err != nil {
		return CreatePlan{}, err
	}
	definition, columns, attributes, lookup, err := bindAttributes(h, auth, input, parent, s, method, physical, keyTransforms, nil)
	if err != nil {
		return CreatePlan{}, err
	}
	if partialConcurrent {
		simple, err := catalogSimpleIndexKeys(parent, definition.Keys)
		if err != nil {
			return CreatePlan{}, err
		}
		if !simple {
			return CreatePlan{}, sqlstate.New("0A000", "partial concurrent indexes are unsupported")
		}
	}
	definition.Predicate = predicate
	name := s.Name.Text
	if name == "" {
		var addition strings.Builder
		for i, column := range columns {
			if i > 0 {
				addition.WriteByte('_')
			}
			addition.WriteString(column.Name)
			if addition.Len() >= 64 {
				break
			}
		}
		name = ddl.GeneratedRelationName(parent.Name(), addition.String(), "idx", func(n string) bool {
			key := ids.NameKey{ClassID: ids.RelationClassID, Namespace: parent.Namespace(), Name: n}
			_, ok := view.LookupName(key)
			return ok || slices.Contains(reservedNames, key)
		})
	}
	key := ids.NameKey{ClassID: ids.RelationClassID, Namespace: parent.Namespace(), Name: name}
	if _, exists := view.LookupName(key); exists {
		if s.IfNotExists {
			return CreatePlan{Key: key, Namespace: ns, Skip: true}, nil
		}
		return CreatePlan{}, sqlstate.New("42P07", fmt.Sprintf(`relation "%s" already exists`, name))
	}
	if parent.Persistence != "temporary" {
		if err := h.CheckCreationTablespace(auth, parent.Persistence, parent.Partition != nil); err != nil {
			return CreatePlan{}, err
		}
	}
	// The released provider-options phase follows catalog name admission.
	for i, raw := range s.Keys {
		options, err := BindClassOptions(view, definition.Keys[i].Class, raw.Options)
		if err != nil {
			return CreatePlan{}, err
		}
		definition.Keys[i].ClassOptions = options
	}
	definition.Unique, definition.NullsNotDistinct = s.Unique, s.NullsNotDistinct
	if s.Unique && s.Concurrent.Character == 0 && !trusted {
		if err := ValidateUniqueProviders(view, parent, definition, s.Keys); err != nil {
			return CreatePlan{}, err
		}
	}
	if err := PartitionUniqueCoverage(view, parent, definition); err != nil {
		return CreatePlan{}, DefaultClassDiagnostic(h, auth, err)
	}
	var storageOptions catalog.RelationOptions
	if len(s.Options) != 0 {
		if physical != catalog.BrinMethod &&
			physical != catalog.GistMethod &&
			physical != catalog.SpgistMethod &&
			physical != catalog.BloomMethod &&
			physical != catalog.GinMethod {
			return CreatePlan{}, capability("index storage parameters are unsupported", s.WithPos)
		}
		storageOptions, err = transformIndexOptions(catalog.RelationOptions{}, &parser.AlterIndex{Action: parser.AlterIndexActionSet, Options: s.Options}, physical)
		if err != nil {
			return CreatePlan{}, err
		}
	}
	oid, err := h.AllocateOID()
	if err != nil {
		return CreatePlan{}, err
	}
	revision, err := h.Revision()
	if err != nil {
		return CreatePlan{}, err
	}
	for i := range columns {
		columns[i].OriginTable = uint32(oid)
		columns[i].OriginAttribute = int16(i + 1)
	}
	d := &catalog.Relation{
		ObjectAddress:   ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: oid},
		ObjectNamespace: parent.Namespace(),
		ObjectName:      name,
		ObjectRevision:  revision,
		Owner:           parent.Owner,
		Columns:         columns,
		Attributes:      attributes,
		Index:           lookup,
		RelationKind:    catalog.IndexRelation,
		SQLIndex:        definition,
	}
	d.StorageOptions = storageOptions
	d.ColumnMeta.HighWater = int32(len(attributes))
	if err := CopyColumnStorage(view, parent, d); err != nil {
		return CreatePlan{}, err
	}
	if s.Concurrent.Character != 0 {
		definition.Ready, definition.Valid = false, false
	}
	return CreatePlan{Relation: d, Key: key, Namespace: ns}, nil
}

// StageCreate stages a prepared index on parent. On a partitioned parent,
// ONLY leaves it valid only without partitions; otherwise every partition
// gets an attached child
func StageCreate(h Host, auth ddl.Authority, parent, idx *catalog.Relation, only bool) error {
	if err := ddl.CreateCommand(h.Stage(), "CREATE INDEX", idx); err != nil {
		return err
	}
	if parent.Partition == nil {
		return nil
	}
	if only {
		// The staged descriptor shares this definition.
		idx.SQLIndex.Valid = len(parent.Partition.Children) == 0
		return nil
	}
	return StagePartitionIndexChildren(h, auth, parent, idx, true)
}
