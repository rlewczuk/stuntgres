package core

import (
	"maps"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/typedef"
)

// Stage observations describe the exact private entry roots. Outer publication
// instead fences their committed predecessors, never private-vs-committed pointer
// equality and never another execution of the selected CHECK.
func (e *Engine) captureDomainStageLocked(stage *CatalogStage, changes *session.Journal, current *catalog.State) error {
	if fence := stage.domainAlter.ValidationFence(); fence != nil {
		stores := make(map[ids.ObjectAddress]*storage.Relation, len(fence.Uses))
		for _, use := range fence.Uses {
			stores[use.Relation.Address()] = e.StageStorageLocked(stage, use.Relation.Address())
		}
		if !fence.Current(e.Catalog.Read(current), stores) {
			return catalog.Conflict{}
		}
		committed, err := typedef.DomainUsesAt(e.Catalog.Current(), fence.Target, fence.Path)
		if committed == nil {
			return err
		}
		// A prior own DROP may hide a committed stored container. Its presence
		// is an observed predecessor edge, not another validation blocker.
		committed.AllowContainers = true
		for i := range committed.Uses {
			use := &committed.Uses[i]
			use.Storage = e.Storage.Relations[use.Relation.Address()]
			if use.Storage == nil {
				return catalog.Conflict{}
			}
			use.Versions = use.Storage.Versions[:len(use.Storage.Versions):len(use.Storage.Versions)]
			use.Ends, use.Generation = use.Storage.Ends, use.Storage.Generation
		}
		journal := typedef.DomainWritable(changes)
		journal.Validations = append(journal.Validations, committed)
	}
	if len(stage.domainAlter.AlteredIndexRoots()) != 0 {
		journal := typedef.DomainWritable(changes)
		journal.IndexRoots = maps.Clone(journal.IndexRoots)
		if journal.IndexRoots == nil {
			journal.IndexRoots = make(map[ids.ObjectAddress]*storage.IndexRoot)
		}
		for address, root := range stage.domainAlter.AlteredIndexRoots() {
			if e.domainStageIndexRootLocked(stage, address) != root {
				return catalog.Conflict{}
			}
			journal.IndexRoots[address] = e.Storage.IndexRoots[address]
		}
	}
	return nil
}

func (e *Engine) domainStageIndexRootLocked(stage *CatalogStage, address ids.ObjectAddress) *storage.IndexRoot {
	return index.EffectiveRoot(e.Storage.IndexRoots, stageJournalLocked(stage), address)
}

func (scope *StatementScope) reownTypeOverlayRows(stage *CatalogStage, changes *session.Journal) error {
	e := scope.Engine()
	e.Mu.Lock()
	next := e.PrivateCatalogLocked(changes).State()
	e.Mu.Unlock()
	// The overlay can still own writes on the exact predecessor generation.
	// Import their values and produced keys using a local catalog header, not
	// a capability installed on the session's shared cached read.
	if len(stage.RowShapes) != 0 {
		var reown *catalog.State
		for address, descriptor := range stage.Descriptors() {
			typ, ok := descriptor.(*catalog.Type)
			if !ok {
				continue
			}
			old, _ := stage.Base.Type(address)
			current, _ := next.Type(address)
			if current != typ || !hstoreTypeSuccessor(old, current) {
				continue
			}
			if reown == nil {
				copy := *next
				copy.SetScalarImports(maps.Clone(next.ScalarImports()))
				reown = &copy
			}
			reown.SetScalarImport(old.SQLType, current.SQLType)
		}
		if reown != nil {
			next = reown
		}
	}
	for address, rowShape := range stage.RowShapes {
		writes, deletes := scope.ColumnProjectionRoots(address)
		mapped, err := stored.ReownVersions(next, writes)
		if err != nil {
			return err
		}
		original, target := storage.Relation{Versions: writes}, storage.Relation{Versions: mapped}
		rebound, err := index.ReownIndexOutputs(scope.Op.Context(), stage.Base.State(), next, &original, &target)
		if err != nil {
			return err
		}
		scope.StageProjectedColumnRoots(address, rebound.Versions, session.ProjectDeletions(deletes, rowShape.Replacement))
		shape := changes.Storage[address]
		if len(shape.Shape.Fills) != 0 {
			shape.Shape.Fills = maps.Clone(shape.Shape.Fills)
			relation, _ := next.Relation(address)
			for attribute, value := range shape.Shape.Fills {
				reowned, present, err := typedef.ReownAddedColumnFill(next, relation, attribute, value)
				if err != nil {
					return err
				}
				if !present {
					delete(shape.Shape.Fills, attribute)
					continue
				}
				shape.Shape.Fills[attribute] = reowned
			}
		}
		if scope.Owner.Isolation.Stable() && !shape.HasSnapshot && !shape.Shape.Rewritten {
			scope.Owner.Mu.Lock()
			snapshot, exists := scope.Owner.Roots[address]
			scope.Owner.Mu.Unlock()
			if exists {
				shape.Snapshot, shape.HasSnapshot = snapshot.Versions, true
			}
		}
		if shape.HasSnapshot {
			shape.Snapshot, err = stored.ReownVersions(next, shape.Snapshot)
			if err != nil {
				return err
			}
		}
		changes.Storage[address] = shape
	}
	return nil
}
