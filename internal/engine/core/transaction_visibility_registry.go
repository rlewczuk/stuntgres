package core

import (
	"context"
	"errors"

	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqltype"
)

// Admission serializes this incarnation. Register with the manager first, then
// associate its exact ticket before any command can reach canonical assignment.
// This function holds neither manager.mu nor TX synchronization while taking
// Engine.mu; the general order is documented on lock.Manager.
func (e *Engine) registerTransactionLocks(ref ids.TxRef) (*lock.Ticket, error) {
	if !session.TxOwnerAttached(ref) {
		return nil, errors.New("stuntgres: invalid lock owner")
	}
	ticket, err := e.Locks.Register(ref)
	if err != nil {
		return nil, err
	}
	e.Mu.Lock()
	if ref.Epoch() != e.Catalog.State.Epoch() {
		e.Mu.Unlock()
		e.EndLockOwner(ticket)
		return nil, ids.ErrCatalogReplaced
	}
	e.Visibility.AttachTicketLocked(ref, ticket)
	e.Mu.Unlock()
	return ticket, nil
}

// VisibilityWriteLocked fences ref against this engine's current catalog
// epoch before the registry orders it as a writer.
func (e *Engine) VisibilityWriteLocked(ref ids.TxRef) error {
	if ref.Domain() != DomainOf(e) || ref.Epoch() != e.Catalog.State.Epoch() {
		return ids.ErrCatalogReplaced
	}
	return e.Visibility.WriteLocked(ref)
}

// VisibilitySnapshotLocked fences ref against this engine's current catalog
// epoch before the registry advertises its snapshot.
func (e *Engine) VisibilitySnapshotLocked(ref ids.TxRef, safeBuilder bool) (uint64, error) {
	if ref.Domain() != DomainOf(e) || ref.Epoch() != e.Catalog.State.Epoch() {
		return 0, ids.ErrCatalogReplaced
	}
	return e.Visibility.SnapshotLocked(ref, safeBuilder)
}

// enrollQuerySnapshotLocked keeps the inherited maintenance snapshot lexical.
// Its live lock ticket already protects the versions that the phase can read.
func (e *Engine) enrollQuerySnapshotLocked(s *StatementScope) error {
	ref := s.TxRef
	if !s.snap.maintenancePhase {
		_, err := e.VisibilitySnapshotLocked(ref, false)
		return err
	}
	if ref.Domain() != DomainOf(e) || ref.Epoch() != e.Catalog.State.Epoch() {
		return ids.ErrCatalogReplaced
	}
	return nil
}

func (e *Engine) endStatementVisibility(ref ids.TxRef, stable bool) {
	if stable {
		return
	}
	e.Mu.Lock()
	defer e.Mu.Unlock()
	e.Visibility.DropSnapshotLocked(ref)
}

// AssignTransactionXIDLocked assigns the current transaction, including actual
// savepoint/exception ancestors. Top-XID inquiry deliberately uses the separate
// top-only entrypoint and never assigns a read-only child.
func (e *Engine) AssignTransactionXIDLocked(ref ids.TxRef) error {
	_, err := e.assignWritingXIDLocked(ref)
	return err
}

// assignWritingXIDLocked returns the creator of newly accepted row versions:
// the innermost active savepoint's full XID, or the top full XID.
func (e *Engine) assignWritingXIDLocked(ref ids.TxRef) (uint64, error) {
	if ref.Domain() != DomainOf(e) || ref.Epoch() != e.Catalog.State.Epoch() {
		return 0, ids.ErrCatalogReplaced
	}
	owner := session.TxOwnerOf(ref)
	var marks []session.SavepointMark
	if owner != nil && owner.Ref == ref {
		marks = owner.Savepoints[canonicalXIDFloorLocked(owner):]
	}
	count := 0
	if e.Visibility.FullXIDLocked(ref) == 0 {
		count++
	}
	for i := range marks {
		if marks[i].FullXID == 0 {
			count++
		}
	}
	if err := e.Visibility.PreflightXIDsLocked(count); err != nil {
		return 0, err
	}
	if err := e.AssignTopTransactionXIDLocked(ref); err != nil {
		return 0, err
	}
	parent := e.Visibility.FullXIDLocked(ref)
	for i := range marks {
		mark := &marks[i]
		if mark.FullXID == 0 {
			mark.FullXID = e.Visibility.AssignChildXIDLocked(ref, parent)
		}
		mark.Assigned = true
		parent = mark.FullXID
	}
	return parent, nil
}

func (e *Engine) AssignTopTransactionXIDLocked(ref ids.TxRef) error {
	if ref.Domain() != DomainOf(e) || ref.Epoch() != e.Catalog.State.Epoch() {
		return ids.ErrCatalogReplaced
	}
	return e.Visibility.AssignTransactionXIDLocked(ref)
}

// transactionAgeLocked fences ref against the current catalog epoch.
func (e *Engine) transactionAgeLocked(ref ids.TxRef, xid uint32) (int32, error) {
	if ref.Domain() != DomainOf(e) || ref.Epoch() != e.Catalog.State.Epoch() {
		return 0, ids.ErrCatalogReplaced
	}
	return e.Visibility.TransactionAgeLocked(ref, xid)
}

// pinUniqueKey hashes the claimed values, then pins their interned lock
// resource. Hashing and comparison run outside every metadata mutex.
func (e *Engine) pinUniqueKey(
	ctx context.Context,
	ticket *lock.Ticket,
	ref ids.ObjectRef,
	ordering index.Ordering,
	grouping []sqltype.Grouping,
	values []sqltype.Value,
) (lock.Resource, func(), error) {
	hash, err := index.UniqueKeyHash(ctx, ordering, grouping, values)
	if err != nil {
		return lock.Resource{}, nil, err
	}
	return e.Locks.PinUniqueKey(ctx, ticket, ref, hash, &index.UniqueKeyValues{Ordering: ordering, Values: values})
}
