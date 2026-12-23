package core

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/fdw"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/session"
)

// ownerExtension is the root-owned part of a transaction owner (13c decision
// 3): foreign transaction participants and cleanup, exclusion constraint modes,
// SQL cursor cleanup and private unique keys. startSession allocates it with the session; its fields
// keep the owner's admission and owner-lock rules.
type ownerExtension struct {
	foreign         fdw.Transaction
	constraintModes index.ConstraintModes
	cursorCleanup   []*sqlCursor // Detached under owner lock; drained unlocked.
	cursorFailure   []*sqlCursor // Registered producers; drained unlocked.
	largeObjects    largeObjectDescriptors
	largeObjectBase *catalog.State
	// uniqueKeys indexes the transaction's private rows; only its executing
	// statement uses it, and every probe checks it against the rows.
	uniqueKeys *dml.PrivateUniqueKeys
	// Snapshot token association is guarded by Engine.mu, not owner.mu:
	// import/end/fence never acquire a peer owner mutex.
	snapshotRef    ids.TxRef
	snapshotTokens []string

	// Terminal callbacks exclude this existing savepoint prefix from canonical
	// XID attribution only. The marks still own their effects and resources.
	canonicalXIDFloor int
}

func (*ownerExtension) OwnerSlot() {}

// ownerExtensionOf returns t's extension for writing. Session owners always
// have one; an owner built without one (unit-test literals) gets one here.
func ownerExtensionOf(t *session.TransactionOwner) *ownerExtension {
	x, _ := t.Extension.(*ownerExtension)
	if x == nil {
		x = new(ownerExtension)
		t.Extension = x
	}
	return x
}

// ownerExtensionOrZero returns a copy of t's extension for reading; a missing
// extension reads as all zero and is not allocated.
func ownerExtensionOrZero(t *session.TransactionOwner) ownerExtension {
	if x, _ := t.Extension.(*ownerExtension); x != nil {
		return *x
	}
	return ownerExtension{}
}

// canonicalXIDFloorLocked reads the admitted owner's canonical XID view under
// Engine.Mu, without allocating an extension for an owner that has none.
func canonicalXIDFloorLocked(t *session.TransactionOwner) int {
	if x, _ := t.Extension.(*ownerExtension); x != nil {
		return x.canonicalXIDFloor
	}
	return 0
}

// enterTerminalCanonicalXIDs is called with the admitted owner's mutex held.
// Callback exception marks are pushed and popped above the stable prefix.
func (e *Engine) enterTerminalCanonicalXIDs(t *session.TransactionOwner) bool {
	if floor := len(t.Savepoints); floor != 0 {
		e.setCanonicalXIDFloor(t, floor)
		return true
	}
	return false
}

// setCanonicalXIDFloor requires the owner's mutex before taking Engine.Mu.
func (e *Engine) setCanonicalXIDFloor(t *session.TransactionOwner, floor int) {
	e.Mu.Lock()
	ownerExtensionOf(t).canonicalXIDFloor = floor
	e.Mu.Unlock()
}

// retireForeign moves the foreign participants to cleanup.
func (x *ownerExtension) retireForeign() { x.foreign.Retire() }

// ownerHasForeign reports whether t has enlisted foreign participants.
func ownerHasForeign(t *session.TransactionOwner) bool {
	foreign := ownerExtensionOrZero(t).foreign
	return foreign.HasParticipants()
}

func ownerForeignParticipation(t *session.TransactionOwner) session.ForeignParticipation {
	foreign := ownerExtensionOrZero(t).foreign
	return foreign.PrepareParticipation()
}

// detachCursors queues cursors for cleanup outside the owner lock.
func (x *ownerExtension) detachCursors(cursors []*sqlCursor) {
	x.cursorCleanup = append(x.cursorCleanup, cursors...)
}
