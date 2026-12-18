package core

import (
	"fmt"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/logical"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
)

// Convert an already validated ordinary catalog stage into the transaction's
// immutable overlay. changes must be an independently owned Clone, including
// its fence slice; installed, saved and prepared journals remain immutable.
// New stores use committed absence as their honest fence.
func (e *Engine) StageCatalogOverlay(scope *StatementScope, stage *CatalogStage, changes *session.Journal) error {
	e.Mu.Lock()
	prior, err := e.captureCatalogOverlayLocked(scope, stage, changes)
	e.Mu.Unlock()
	if err != nil {
		return err
	}
	if stage.RemovalCount() > 0 {
		scope.DiscardRemovedWrites(stage)
	}
	if err = scope.projectCatalogOverlayShapes(stage, changes); err != nil {
		return err
	}
	if err = scope.reownTypeOverlayRows(stage, changes); err != nil {
		return err
	}
	if r := stage.MaterializedOrZero().Replacement; r != nil {
		// A private CREATE WITH DATA has own rows on the old empty store.
		// REFRESH replaces that complete target, not an append to those rows.
		a := r.Original.Address()
		scope.Owner.Mu.Lock()
		e.Mu.Lock()
		if previous := e.PrivateStorageLocked(prior, a); previous != nil && previous != e.Storage.Relations[a] {
			batch := e.captureDiscardedRowsLocked(scope.TxRef, prior, a, previous.Versions, nil)
			scope.Stage.DiscardedHeaps = appendHeapDiscard(scope.Stage.DiscardedHeaps, batch)
		}
		e.Mu.Unlock()
		scope.Owner.Mu.Unlock()
		if len(scope.OwnWrites[a]) != 0 || scope.OwnDeletes[a] != nil || len(scope.Stage.Rows[a]) != 0 || scope.Stage.Deletes[a] != nil {
			scope.projectPrivateRoots()
			scope.Owner.Mu.Lock()
			e.Mu.Lock()
			batch := e.captureDiscardedRowsLocked(scope.TxRef, prior, a, scope.Stage.Rows[a], scope.Owner.Writes[a])
			scope.Stage.DiscardedHeaps = appendHeapDiscard(scope.Stage.DiscardedHeaps, batch)
			e.Mu.Unlock()
			scope.Owner.Mu.Unlock()
			scope.StageProjectedColumnRoots(a, nil, nil)
			delete(scope.Stage.Rows, a)
			delete(scope.Stage.Deletes, a)
		}
	}
	if len(stage.Initial.tables) > 0 {
		if scope.Stage.Rows == nil {
			scope.Stage.Rows = make(map[ids.ObjectAddress][]storage.RowVersion, len(stage.Initial.tables))
		}
		for a, store := range stage.Initial.tables {
			scope.Stage.Rows[a] = store.Versions
		}
	}
	if err = e.prepareCatalogOverlayIndexes(scope, stage, changes); err != nil {
		return err
	}
	e.Mu.Lock()
	scope.Op.Session.Mu.Lock()
	err = PublishOperationLocked(e, scope.Op)
	if err == nil && scope.TxRef.Epoch() != e.Catalog.State.Epoch() {
		err = ids.ErrCatalogReplaced
	}
	if err == nil && !index.RoutineSourcesMatch(index.JournalIndexesOrZero(changes).Candidates, e.Catalog.Current(), e.Storage.IndexRoots, e.Storage.Relations) {
		err = catalog.Conflict{}
	}
	// Descriptor predecessors retain conflict precedence when an ACL update
	// also advances role authority. Both proofs remain required for transfer.
	var checked catalog.DescriptorVersion
	var checkedBase catalog.DescriptorVersion
	var checkedMark session.DescriptorEditMark
	var dependencies []session.DependencyObservation
	if err == nil {
		err = e.catalogPreflightLocked(changes, &dependencies)
		if err == nil {
			// Capture the journal position first, then the private and committed
			// versions it certifies. No fence receipt may outrun its mark.
			checkedMark = changes.DescriptorEditMark()
			checked = e.PrivateCatalogLocked(changes).CaptureDescriptorVersion()
			checkedBase = e.Catalog.Current().CaptureDescriptorVersion()
		}
	}
	if err == nil &&
		stage.Authorization.Session != nil &&
		(stage.Authorization.Session != scope.Op.Session ||
			scope.Op.Session.Authorization.Revision != stage.Authorization.Revision ||
			!stage.Authorization.rolesCurrent(e.OperationRolesLocked(scope.Op))) {
		err = fmt.Errorf("stuntgres: authorization changed before publication")
	}
	if err == nil {
		err = scope.CheckPendingRelationDrops(stage)
	}
	if err == nil {
		err = e.AssignTransactionXIDLocked(scope.TxRef)
	}
	if err == nil {
		err = scope.Op.Context().Err()
	}
	var installed catalog.Read
	if err == nil {
		installed = e.PrivateCatalogLocked(changes)
		err = e.validateCatalogStageGrantsLocked(scope, stage, e.PrivateCatalogLocked(scope.PendingCatalog()), installed)
	}
	if err == nil {
		if dependencies != nil {
			changes.Dependencies = dependencies
		}
		// Only complete admission certifies this exact checked private inventory
		// over the committed base at that journal position. Replace values in the
		// fresh slice, never parent/savepoint fence payloads; an identical receipt
		// needs no reboxing because its delta is empty by mark.
		for i, fence := range changes.Fences {
			truncate, ok := fence.(truncateGraphFence)
			if !ok || (truncate.ReceiptMark == checkedMark && truncate.ReceiptBase == checkedBase) {
				continue
			}
			truncate.Checked = checked
			truncate.ReceiptBase = checkedBase
			truncate.ReceiptMark = checkedMark
			changes.Fences[i] = truncate
		}
		scope.appendLogicalEventLocked(logical.CatalogEvent, nil)
		scope.commit.LogicalChanges = append(scope.commit.LogicalChanges, stage.Initial.logicalChanges...)
		for _, batch := range scope.Stage.DiscardedHeaps {
			changes.DiscardedHeaps = appendHeapDiscard(changes.DiscardedHeaps, batch)
		}
		scope.Stage.DiscardedHeaps = nil
		e.Cluster.transferReplicationOriginsLocked(stage, scope.TxRef)
		scope.absorbStatsPopulation()
		scope.Catalog = changes
		e.commitCatalogStageGrantsLocked(scope, stage, installed, changes)
		if scope.CatalogAuthority == nil {
			scope.CatalogAuthority = stage.FinishAuthority
		}
		for _, removal := range stage.Removals() {
			if !removal.Internal {
				scope.recordDroppedProvenance(removal.Dropped, stage.DropFlags)
			}
		}
		scope.recordDroppedProvenance(stage.DropRecords, stage.DropFlags)
		if scope.EventCommand != nil && scope.EventCommand.CollectDDL {
			scope.EventCommand.Commands = append(scope.EventCommand.Commands, stage.DDLCommands...)
		}
		stage.Lifecycle = catalogPublished
		stage.dictionaryInitialization.owned = false
	}
	scope.Op.Session.Mu.Unlock()
	e.Mu.Unlock()
	return err
}

// captureCatalogOverlayLocked is the lock window of StageCatalogOverlay.
// Engine.Mu is held on entry and on every return.
func (e *Engine) captureCatalogOverlayLocked(scope *StatementScope, stage *CatalogStage, changes *session.Journal) (*session.Journal, error) {
	if scope.TxRef.Epoch() != e.Catalog.State.Epoch() {
		return nil, ids.ErrCatalogReplaced
	}
	if stage.Initial.Tx != (ids.TxRef{}) && stage.Initial.Tx != scope.TxRef {
		return nil, ids.ErrCatalogReplaced
	}
	if err := scope.CheckPendingRelationDrops(stage); err != nil {
		return nil, err
	}
	prior := scope.Catalog
	if prior == nil {
		prior = scope.Owner.Catalog
	}
	if !index.RoutineSourcesMatch(stage.IndexesOrZero().Candidates, e.Catalog.Current(), e.Storage.IndexRoots, e.Storage.Relations) {
		return nil, catalog.Conflict{}
	}
	err := e.captureCatalogStageLocked(stage, changes, e.PrivateCatalogLocked(prior).State(), scope.CatalogAuthority)
	if err == nil {
		e.stageCatalogChangesLocked(stage, changes)
	}
	return prior, err
}

func (e *Engine) stageCatalogChangesLocked(stage *CatalogStage, changes *session.Journal) {
	changes.RecordCandidateDefaults(e.Catalog.State, &stage.Candidate)
	if stage.RawDatabaseDML {
		changes.RawDatabaseDML = true
	}
	if stage.RoleCandidateRecord != nil {
		// captureCatalogStageLocked validated this immutable candidate. A later
		// descriptor-only stage must retain, not clear, the pending role root.
		changes.Roles = stage.RoleCandidateRecord
	}
	changes.RecordRowShapes(stage.RowShapes, &stage.Candidate)
	for address, shape := range stage.RowShapes {
		if shape.Rewritten {
			relation := changes.Storage[address].Relation
			if relation != nil && relation.RelationKind == catalog.TableRelation {
				e.resetImportedRelationStatisticsLocked(
					changes,
					relation,
					storage.ImportedRelationStatistics{Mask: storage.RelationStatisticsAll, Tuples: -1},
					shape.Replacement,
				)
			}
		}
	}
	if r := stage.MaterializedOrZero().Replacement; r != nil {
		a := r.Original.Address()
		changes.RecordMaterializedRefresh(
			session.MaterializedRefresh{
				Address:     a,
				Predecessor: r.Predecessor,
				Storage:     r.Storage,
				Ends:        r.Ends,
				Generation:  r.Generation,
				Descriptor:  r.Descriptor,
				Concurrent:  r.Concurrent,
				Committed:   r.Predecessor == e.Storage.Relations[a],
				Frontier:    e.Visibility.CommitSeq(),
			},
		)
		if !r.Concurrent {
			replacement := storage.ImportedRelationStatistics{Mask: storage.RelationStatisticsAll, Tuples: -1}
			if r.Storage.Maintenance.Scanned {
				replacement.Tuples = float32(r.Storage.Maintenance.Tuples)
			}
			e.resetImportedRelationStatisticsLocked(changes, r.Descriptor, replacement, r.Storage)
		}
	}
	for a := range stage.Removals() {
		e.CatalogChangeLocked(changes, a, nil)
		delete(changes.Generators, a)
		delete(changes.Storage, a)
		index.JournalOf(changes.Indexes).Forget(a)
		delete(index.JournalIndexesOrZero(changes).Rebuilds, a)
	}
	for a, d := range stage.Descriptors() {
		e.CatalogChangeLocked(changes, a, d)
		if table, ok := d.(*catalog.Relation); ok && table.RelationKind.Stored() && e.PrivateStorageLocked(changes, a) == nil {
			changes.Storage[a] = session.StorageChange{Shape: storage.RowShape{Replacement: &storage.Relation{}}, Relation: table}
		}
	}
	for address, candidate := range stage.IndexesOrZero().Candidates {
		candidate.OwnBrinIncarnation()
		if index.JournalIndexesOrZero(changes).Candidates == nil {
			index.JournalIndexes(changes).Candidates = make(map[ids.ObjectAddress]index.RootCandidate)
		}
		if index.JournalIndexesOrZero(changes).UniqueRoots == nil {
			index.JournalIndexes(changes).UniqueRoots = make(map[ids.ObjectAddress]*storage.IndexRoot)
		}
		index.JournalIndexes(changes).Candidates[address], index.JournalIndexes(changes).UniqueRoots[address] = candidate, candidate.Root
	}
	for a, g := range stage.Sequence.StagedGenerators() {
		changes.Generators[a] = g
	}
}

// DiscardRemovedWrites retains complete private roots for surviving relations,
// including the current callback suffix, and removes roots retired by stage.
func (s *StatementScope) DiscardRemovedWrites(stage *CatalogStage) {
	s.projectPrivateRoots()
	rows, deletes := s.Stage.Rows, s.Stage.Deletes
	s.Stage.Rows = make(map[ids.ObjectAddress][]storage.RowVersion, len(rows))
	for a, values := range rows {
		if _, removed := stage.Removal(a); removed {
			s.Owner.Mu.Lock()
			e := s.Engine()
			e.Mu.Lock()
			batch := e.captureDiscardedRowsLocked(s.TxRef, s.PendingCatalog(), a, values, s.Owner.Writes[a])
			s.Stage.DiscardedHeaps = appendHeapDiscard(s.Stage.DiscardedHeaps, batch)
			e.Mu.Unlock()
			s.Owner.Mu.Unlock()
		} else {
			s.Stage.Rows[a] = values
		}
	}
	s.Stage.Deletes = make(map[ids.ObjectAddress]*visibility.PrivateDeletes, len(deletes))
	for a, root := range deletes {
		if _, removed := stage.Removal(a); !removed {
			s.Stage.Deletes[a] = root
		}
	}
}
