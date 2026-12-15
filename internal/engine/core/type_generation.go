package core

import (
	"cmp"
	"context"
	"maps"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/typedef"
)

// MissingTypeGenerationConsumers identifies only derived relation writes.
// An index replacement also needs the grant on its parent, where output lives.
func (stage *CatalogStage) MissingTypeGenerationConsumers(hasGrant func(ids.ObjectAddress) bool) []ids.ObjectAddress {
	var missing []ids.ObjectAddress
	add := func(address ids.ObjectAddress) {
		if !hasGrant(address) {
			missing = append(missing, address)
		}
	}
	for address, relation := range catalog.OfKind[*catalog.Relation](stage.Descriptors()) {
		if relation == stage.Base.Get(address) {
			continue
		}
		add(address)
		if relation.SQLIndex != nil {
			add(relation.SQLIndex.Parent)
		}
	}
	slices.SortFunc(missing, func(a, b ids.ObjectAddress) int { return cmp.Compare(a.ObjectID, b.ObjectID) })
	return slices.Compact(missing)
}

// Engine.mu is held. Reuse replacement's copy-on-change type/expression/value
// reownership without changing OIDs, object references, or old catalog roots.
func (e *Engine) ReownStagedTypeGenerationsLocked(stage *CatalogStage) error {
	ctx := context.Background()
	if stage.statement != nil {
		ctx = stage.statement.Op.Context()
	}
	return e.reownStagedTypeGenerationsLocked(ctx, stage, false)
}

func (e *Engine) reownStagedTypeGenerationsLocked(ctx context.Context, stage *CatalogStage, temporaryOnly bool) error {
	view := e.StageRead(stage)
	next := view.State()
	// Only a genuine catalog-owned same-identity enum successor enters the
	// enum transport path; ordinary layout capture keeps exact Usage equality.
	enumGeneration := temporaryOnly
	hstoreGeneration := false
	for address, typ := range catalog.OfKind[*catalog.Type](stage.Descriptors()) {
		if !typ.SQLType.IsEnum() {
			continue
		}
		old, exists := stage.Base.Type(address)
		if exists && old.SQLType.IsEnum() && old.SQLType != typ.SQLType && old.SQLType.ID() == typ.SQLType.ID() {
			enumGeneration = true
		}
	}
	if _, err := typedef.ReownDomainTypes(next, nil, false, routine.RangeTypeRebinder(ctx, next, nil), nil); err != nil {
		return err
	}
	// Nominal installed codecs reject ordinary same-OID generation Retag.
	// Authorize only the exact published source pointer of a changed catalog-owned role,
	// using the existing transient scalar-import seam for nested values/recipes.
	imports := next.ScalarImports()
	authorized := false
	for address, typ := range catalog.OfKind[*catalog.Type](view.UnseededDescriptors()) {
		if !typ.SQLType.IsHstore() &&
			!typ.SQLType.IsLquery() &&
			!typ.SQLType.IsLtree() &&
			!typ.SQLType.IsLtxtquery() &&
			!typ.SQLType.IsLtreeGiST() &&
			!typ.SQLType.IsCitext() &&
			!typ.SQLType.IsEan13() &&
			!typ.SQLType.IsIsbn() &&
			!typ.SQLType.IsIsbn13() &&
			!typ.SQLType.IsIsmn() &&
			!typ.SQLType.IsIsmn13() &&
			!typ.SQLType.IsIssn() &&
			!typ.SQLType.IsIssn13() &&
			!typ.SQLType.IsUpc() &&
			!typ.SQLType.IsVector() &&
			!typ.SQLType.IsHalfvec() &&
			!typ.SQLType.IsSparsevec() {
			continue
		}
		old, exists := stage.Base.Type(address)
		if !exists ||
			!(old.SQLType.IsHstore() && typ.SQLType.IsHstore() ||
				old.SQLType.IsLquery() && typ.SQLType.IsLquery() ||
				old.SQLType.IsLtree() && typ.SQLType.IsLtree() ||
				old.SQLType.IsLtxtquery() && typ.SQLType.IsLtxtquery() ||
				old.SQLType.IsLtreeGiST() && typ.SQLType.IsLtreeGiST() && old.Origin == typ.Origin && typ.Origin.Valid(address) ||
				old.SQLType.IsCitext() && typ.SQLType.IsCitext() ||
				old.SQLType.IsEan13() && typ.SQLType.IsEan13() ||
				old.SQLType.IsIsbn() && typ.SQLType.IsIsbn() ||
				old.SQLType.IsIsbn13() && typ.SQLType.IsIsbn13() ||
				old.SQLType.IsIsmn() && typ.SQLType.IsIsmn() ||
				old.SQLType.IsIsmn13() && typ.SQLType.IsIsmn13() ||
				old.SQLType.IsIssn() && typ.SQLType.IsIssn() ||
				old.SQLType.IsIssn13() && typ.SQLType.IsIssn13() ||
				old.SQLType.IsUpc() && typ.SQLType.IsUpc() ||
				old.SQLType.IsVector() && typ.SQLType.IsVector() ||
				old.SQLType.IsHalfvec() && typ.SQLType.IsHalfvec() ||
				old.SQLType.IsSparsevec() && typ.SQLType.IsSparsevec()) ||
			old.SQLType == typ.SQLType ||
			old.Extension != typ.Extension ||
			old.Array != typ.Array {
			continue
		}
		if !authorized {
			next.SetScalarImports(maps.Clone(imports))
			authorized = true
		}
		next.SetScalarImport(old.SQLType, typ.SQLType)
		hstoreGeneration = hstoreGeneration || hstoreTypeSuccessor(old, typ)
	}
	defer next.SetScalarImports(imports)
	if err := stored.ReownScalarTypes(next, nil, nil); err != nil {
		return err
	}
	if err := stored.ReownTypeGenerationExpressions(ctx, stage.Base, view); err != nil {
		return err
	}
	// ALTER changes executable domain recipes, unlike mere retained-value
	// reownership. Every changed same-ID consumer must invalidate held analysis.
	if stage.domainAlter.AlterContext() != nil {
		for address, descriptor := range next.Descriptors() {
			previous := stage.Get(address)
			if previous == nil {
				previous = stage.Base.Get(address)
			}
			if previous == nil || previous == descriptor || descriptor.Revision() != previous.Revision() {
				continue
			}
			revision, err := stage.cascadeMetadataRevision(previous.Revision())
			if err != nil {
				return err
			}
			switch descriptor := descriptor.(type) {
			case *catalog.Type:
				copy := *descriptor
				copy.ObjectRevision = revision
				next.SetDescriptor(address, &copy)
			case *catalog.Relation:
				copy := *descriptor
				copy.ObjectRevision = revision
				next.SetDescriptor(address, &copy)
			}
		}
	}
	var stores map[ids.ObjectAddress]*storage.Relation
	for address, descriptor := range next.Descriptors() {
		previous := stage.Get(address)
		if previous == nil {
			previous = stage.Base.Get(address)
		}
		if descriptor == previous {
			continue
		}
		if temporaryOnly {
			ns, ok := next.Namespace(descriptor.Namespace())
			if !ok || ns.Temporary == (ids.SessionToken{}) {
				continue
			}
		}
		if relation, ok := descriptor.(*catalog.Relation); ok &&
			(relation.RelationKind == catalog.TableRelation || relation.RelationKind == catalog.MaterializedViewRelation) {
			old, _ := previous.(*catalog.Relation)
			columnsChanged := false
			for i, column := range relation.Columns {
				columnsChanged = columnsChanged || old.Columns[i].Usage.Type != column.Usage.Type
			}
			if columnsChanged && !stage.Alter.deferredRows[address] {
				store := e.StageStorageLocked(stage, address)
				if shape, ok := stage.RowShapes[address]; ok {
					store = shape.Replacement
				}
				if store != nil {
					if stores == nil {
						stores = make(map[ids.ObjectAddress]*storage.Relation)
					}
					stores[address] = store
				}
			}
		}
		if stage.domainAlter.AlterContext() != nil || enumGeneration || hstoreGeneration {
			if index, ok := descriptor.(*catalog.Relation); ok && index.SQLIndex != nil {
				parent := index.SQLIndex.Parent
				if stores[parent] == nil {
					store := e.StageStorageLocked(stage, parent)
					if shape, ok := stage.RowShapes[parent]; ok {
						store = shape.Replacement
					}
					if store != nil {
						if stores == nil {
							stores = make(map[ids.ObjectAddress]*storage.Relation)
						}
						stores[parent] = store
					}
				}
			}
		}
		if stage.Base.Get(address) == nil {
			stage.UpdateDescriptor(descriptor)
		} else if err := stage.ReplaceDescriptor(descriptor, false, false); err != nil {
			return err
		}
	}
	if len(stores) == 0 {
		return nil
	}
	if err := stored.ReownScalarTypes(next, stores, nil); err != nil {
		return err
	}
	if stage.domainAlter.AlterContext() != nil {
		if err := e.stageDomainIndexGenerationsLocked(stage, next, stores); err != nil {
			return err
		}
	} else if enumGeneration || hstoreGeneration {
		if err := e.stageIndexGenerationsLocked(ctx, stage, next, stores, false); err != nil {
			return err
		}
	}
	if stage.RowShapes == nil {
		stage.RowShapes = make(map[ids.ObjectAddress]storage.RowShape)
	}
	for address, replacement := range stores {
		if shape, ok := stage.RowShapes[address]; ok {
			// A metadata-only stage can become its first preserving copy here.
			// An already destructive replacement must not regain provenance.
			if !shape.Rewritten && shape.Replacement == shape.Original && replacement != shape.Original {
				shape.PreservesVisibility = true
				shape.ObservedVisibility = replacement.Visibility
				shape.ObservedAuxiliary = replacement.Auxiliary
			}
			shape.Replacement = replacement
			stage.RowShapes[address] = shape
			continue
		}
		original := e.StageStorageLocked(stage, address)
		stage.RowShapes[address] = storage.RowShape{
			Original:            original,
			Root:                original.Versions,
			Replacement:         replacement,
			ObservedLength:      len(original.Versions),
			ObservedEnds:        original.Ends,
			ObservedVisibility:  original.Visibility,
			ObservedAuxiliary:   original.Auxiliary,
			PreservesVisibility: replacement != original,
			Generation:          original.Generation,
		}
	}
	return nil
}

func hstoreTypeSuccessor(old, next *catalog.Type) bool {
	return old != nil && next != nil && old.SQLType.IsHstore() && next.SQLType.IsHstore() &&
		old.SQLType != next.SQLType && old.Address() == next.Address() && old.Array == next.Array &&
		old.Extension == next.Extension && old.Origin != nil && old.Origin == next.Origin &&
		old.Origin.Installation.Implementation == extension.StockHstore
}
