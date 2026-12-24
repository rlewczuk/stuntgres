package core

import (
	"fmt"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqlstate"
)

// BrinMaintenance publishes independently of StatementScope's rollback-able
// journal. Engine.mu owns capture/fences/swaps, never key execution or waits.
func (h *functionHost) BrinMaintenance(request functions.BrinMaintenanceRequest) (int64, error) {
	s, e := h.scope(), h.scope().Engine()
	if err := s.Active(); err != nil {
		return 0, err
	}
	if exec.InParallelOperation(s.executionContext()) {
		return 0, sqlstate.New("25000", "cannot execute BRIN control functions during a parallel operation")
	}
	maxBlock := int64(4294967295)
	if request.Kind == functions.BrinDesummarizeRange {
		maxBlock--
	}
	if request.Kind != functions.BrinSummarizeNew && (request.Block < 0 || request.Block > maxBlock) {
		return 0, sqlstate.New("22003", fmt.Sprintf("block number out of range: %d", request.Block))
	}
	address := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: request.OID}
	var target, parent *catalog.Relation
	var ref, parentRef ids.ObjectRef
	// Recheck current callable actor and descriptors at every lock boundary.
	capture := func(initial bool) error {
		auth, err := s.callableAuthorizationLocked(e)
		if err != nil {
			return err
		}
		auth.Catalog = e.PrivateCatalogLocked(s.PendingCatalog())
		auth.Recapture(auth.Catalog)
		if auth.Catalog.Epoch() != s.TxRef.Epoch() {
			return ids.ErrCatalogReplaced
		}
		d, ok := auth.Catalog.Relation(address)
		if !ok {
			return sqlstate.New("XX000", fmt.Sprintf("could not open relation with OID %d", request.OID))
		}
		if d.RelationKind != catalog.IndexRelation || d.SQLIndex == nil {
			return sqlstate.New("42809", fmt.Sprintf("\"%s\" is not an index", d.Name()))
		}
		p, parentOK := auth.Catalog.Relation(d.SQLIndex.Parent)
		if d.SQLIndex.Method != catalog.BrinMethod || (parentOK && p.Partition != nil) {
			return sqlstate.New("42809", fmt.Sprintf("\"%s\" is not a BRIN index", d.Name()))
		}
		currentRef := e.Catalog.Domain.Ref(auth.Catalog.Epoch(), address)
		if err := auth.Check(access.Requirement{Object: currentRef, OwnerOnly: true}); err != nil {
			return err
		}
		if !parentOK {
			return sqlstate.New("42P01", fmt.Sprintf("could not open parent table of index \"%s\"", d.Name()))
		}
		if !initial && (target != d || parent != p) {
			return catalog.Conflict{}
		}
		target, parent, ref = d, p, currentRef
		parentRef = e.Catalog.Domain.Ref(auth.Catalog.Epoch(), p.Address())
		return s.Op.Context().Err()
	}
	e.Mu.Lock()
	err := capture(true)
	e.Mu.Unlock()
	if err != nil {
		return 0, err
	}
	var heapContribution, indexContribution lock.RelationContribution
	defer e.Locks.ReleaseRelation(&heapContribution)
	defer e.Locks.ReleaseRelation(&indexContribution)
	acquire := func(object ids.ObjectRef, contribution *lock.RelationContribution) error {
		policy := lock.Policy{TimeoutSlot: &s.Op.LockWait, Timeout: s.Op.LockTimeout, StatementDeadline: s.Op.StatementDeadline, Source: s.Op.SourceContext}
		wait, err := e.Locks.StartAcquireRelation(s.Op.Context(), s.LockTicket, lock.Resource{ObjectRef: object}, lock.ShareUpdateExclusive, policy, contribution)
		if wait != nil {
			s.admissionWaited = true
			if s.ReplacementRead {
				e.ReplacementMu.RUnlock()
				s.ReplacementRead = false
			}
			err = wait.Wait()
		}
		if err != nil {
			return err
		}
		s.Owner.Mu.Lock()
		implicit := s.Owner.State == session.TxImplicit
		s.Owner.Mu.Unlock()
		if implicit && !s.ReplacementRead {
			e.ReplacementMu.RLock()
			s.ReplacementRead = true
		}
		s.Owner.Mu.Lock()
		e.Mu.Lock()
		err = capture(false)
		if err == nil {
			e.markTemporaryAccessLocked(s, object, temporaryTargetAttempt)
		}
		e.Mu.Unlock()
		s.Owner.Mu.Unlock()
		return err
	}
	if err := acquire(parentRef, &heapContribution); err != nil {
		return 0, err
	}
	if err := acquire(ref, &indexContribution); err != nil {
		return 0, err
	}
	e.Mu.Lock()
	err = capture(false)
	if err == nil && !target.SQLIndex.Valid {
		e.Mu.Unlock()
		return 0, nil
	}
	if err == nil {
		err = access.CheckTemporaryStorageAccess(e.PrivateCatalogLocked(s.PendingCatalog()), parent, s.Op.Session.SessionToken)
	}
	stored := e.PrivateStorageLocked(s.PendingCatalog(), parent.Address())
	old := index.EffectiveRoot(e.Storage.IndexRoots, s.PendingCatalog(), address)
	var snapshot storage.Relation
	var incarnation *index.BrinIncarnation
	var generation uint64
	if err == nil {
		if stored == nil || old == nil || old.Brin == nil {
			err = catalog.Conflict{}
		} else {
			snapshot = *stored
			snapshot.IndexSource = stored.IndexIdentity()
			if changes := s.PendingCatalog(); changes != nil {
				if candidate, ok := index.JournalIndexesOrZero(changes).Candidates[address]; ok {
					if !candidate.MatchesIndex(target, stored) || candidate.Maintenance == nil {
						err = catalog.Conflict{}
					} else {
						incarnation = candidate.Maintenance
						generation = incarnation.Generation
					}
				}
			}
		}
	}
	e.Mu.Unlock()
	if err != nil {
		return 0, err
	}
	var next *storage.IndexRoot
	var changed int64
	err = s.WithMaintenanceOwner(parent, func(evaluation *exec.Context) error {
		var err error
		next, changed, err = index.MaintainBrin(evaluation, parent, target, &snapshot, old, request.Kind, request.Block)
		return err
	})
	if err != nil {
		return 0, err
	}
	e.Mu.Lock()
	defer e.Mu.Unlock()
	if err := capture(false); err != nil {
		return 0, err
	}
	currentStore := e.PrivateStorageLocked(s.PendingCatalog(), parent.Address())
	if currentStore != stored || currentStore.Generation != snapshot.Generation || currentStore.Ends != snapshot.Ends || len(currentStore.Versions) != len(snapshot.Versions) || index.EffectiveRoot(e.Storage.IndexRoots, s.PendingCatalog(), address) != old {
		return 0, catalog.Conflict{}
	}
	if incarnation != nil && (incarnation.Generation != generation || generation == ^uint64(0)) {
		return 0, catalog.Conflict{}
	}
	if err := s.Op.Context().Err(); err != nil {
		return 0, err
	}
	if next != old {
		if incarnation != nil {
			incarnation.Root = next
			incarnation.Generation++
		} else {
			e.Storage.InstallIndexRootLocked(address, next)
		}
	}
	return changed, nil
}
