package typecmds

import (
	"maps"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/typedef"
)

// Existing private replacements, not the superseded committed stores, are
// inputs to enum reownership. Only adoption writes to the pending journal.
func captureEnumGenerationsLocked(scope *core.StatementScope, stage *core.CatalogStage) error {
	if pending := scope.PendingCatalog(); pending != nil && len(pending.Storage) != 0 {
		stage.RowShapes = make(map[ids.ObjectAddress]storage.RowShape, len(pending.Storage))
		for a, shape := range pending.Storage {
			stage.RowShapes[a] = storage.RowShape{
				Original:            shape.Shape.Original,
				Replacement:         shape.Shape.Replacement,
				Generation:          shape.Shape.Generation,
				ObservedEnds:        shape.Shape.ObservedEnds,
				ObservedVisibility:  shape.Shape.ObservedVisibility,
				ObservedAuxiliary:   shape.Shape.ObservedAuxiliary,
				PreservesVisibility: shape.Shape.PreservesVisibility,
				ObservedLength:      len(shape.Shape.Root),
				Rewritten:           shape.Shape.Rewritten,
			}
		}
	}
	return scope.Engine().ReownStagedTypeGenerationsLocked(stage)
}

// Only pure generation writes may be detached. Existing independent writes
// retain their original ownership; later ones invalidate the recorded pointer.
func noteTemporaryEnumGenerations(journal *typedef.EnumJournal, changes *session.Journal, stage *core.CatalogStage) {
	temporary := func(descriptor catalog.Descriptor) bool {
		ns, ok := stage.Base.Namespace(descriptor.Namespace())
		return ok && ns.Temporary != (ids.SessionToken{})
	}
	record := func(address ids.ObjectAddress, projection typedef.TemporaryEnumProjection) {
		if journal.Temporary == nil {
			journal.Temporary = make(map[ids.ObjectAddress]typedef.TemporaryEnumProjection)
		}
		journal.Temporary[address] = projection
	}
	for address, descriptor := range stage.Descriptors() {
		if !temporary(descriptor) {
			continue
		}
		projection := journal.Temporary[address]
		if prior := changes.Descriptors[address]; prior != projection.Descriptor {
			continue
		}
		projection.Descriptor = descriptor
		record(address, projection)
	}
	priorIndexes := index.JournalIndexesOrZero(changes)
	for address, candidate := range stage.IndexesOrZero().Candidates {
		if !temporary(candidate.Index) {
			continue
		}
		projection := journal.Temporary[address]
		if priorIndexes.UniqueRoots[address] != projection.IndexRoot {
			continue
		}
		projection.IndexRoot = candidate.Root
		record(address, projection)
	}
}

func adoptEnumGenerationsLocked(scope *core.StatementScope, changes *session.Journal, stage *core.CatalogStage) error {
	e := scope.Engine()
	next := e.StageRead(stage).State()
	for a, rebound := range stage.RowShapes {
		consumer, ok := stage.Get(a).(*catalog.Relation)
		if !ok {
			continue
		}
		previous, ok := stage.Base.Relation(a)
		if !ok {
			continue
		}
		changed := false
		for i, c := range consumer.Columns {
			changed = changed || c.Usage.Type != previous.Columns[i].Usage.Type
		}
		if !changed {
			continue
		}
		shape, exists := changes.Storage[a]
		if !exists {
			shape = session.StorageChange{
				Shape: storage.RowShape{
					Original:           rebound.Original,
					Root:               rebound.Original.Versions,
					ObservedLength:     len(rebound.Original.Versions),
					ObservedEnds:       rebound.ObservedEnds,
					ObservedVisibility: rebound.ObservedVisibility,
					ObservedAuxiliary:  rebound.ObservedAuxiliary,
					Generation:         rebound.Generation,
				},
			}
		}
		if shape.Shape.Replacement != rebound.Replacement {
			shape.Truncated = false
		}
		if exists && shape.Shape.Replacement == shape.Shape.Original && rebound.PreservesVisibility {
			shape.Shape.ObservedVisibility = rebound.ObservedVisibility
			shape.Shape.ObservedAuxiliary = rebound.ObservedAuxiliary
		}
		shape.Shape.Replacement, shape.Relation = rebound.Replacement, consumer
		// Reowning seeded this stage with the existing chain's provenance.
		shape.Shape.PreservesVisibility = rebound.PreservesVisibility
		if shape.Shape.Fills != nil {
			shape.Shape.Fills = maps.Clone(shape.Shape.Fills)
			for attribute, value := range shape.Shape.Fills {
				target, _ := next.Type(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(value.Type().ID())})
				if target != nil && target.SQLType != value.Type() {
					v, err := typedef.ReownDomainDatum(value, target.SQLType, nil, nil, nil)
					if err != nil {
						return err
					}
					shape.Shape.Fills[attribute] = v
				}
			}
		}
		if scope.Owner.Isolation.Stable() {
			versions := shape.Snapshot
			if !shape.HasSnapshot {
				if root, ok := scope.Owner.Roots[a]; ok {
					versions = root.Versions
					shape.HasSnapshot = true
				}
			}
			if shape.HasSnapshot {
				var err error
				shape.Snapshot, err = stored.ReownVersions(next, versions)
				if err != nil {
					return err
				}
			}
		}
		writes, deletes := scope.ColumnProjectionRoots(a)
		originalWrites := writes
		writes, err := stored.ReownVersions(next, writes)
		if err != nil {
			return err
		}
		original, target := storage.Relation{Versions: originalWrites}, storage.Relation{Versions: writes}
		reboundWrites, err := index.ReownIndexOutputs(scope.Op.Context(), stage.Base.State(), next, &original, &target)
		if err != nil {
			return err
		}
		writes = reboundWrites.Versions
		deletes = session.ProjectDeletions(deletes, shape.Shape.Replacement)
		scope.StageProjectedColumnRoots(a, writes, deletes)
		changes.Storage[a] = shape
	}
	// Enum DDL records descriptors manually, so it must also adopt the real
	// transported candidate and root into its cloned pending journal.
	for address, candidate := range stage.IndexesOrZero().Candidates {
		candidate.OwnBrinIncarnation()
		owned := index.JournalIndexes(changes)
		if owned.Candidates == nil {
			owned.Candidates = make(map[ids.ObjectAddress]index.RootCandidate)
		}
		if owned.UniqueRoots == nil {
			owned.UniqueRoots = make(map[ids.ObjectAddress]*storage.IndexRoot)
		}
		owned.Candidates[address], owned.UniqueRoots[address] = candidate, candidate.Root
	}
	return nil
}
