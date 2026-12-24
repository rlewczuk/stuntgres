package core

import (
	"slices"
	"sync/atomic"

	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/storage"
)

// A row record (raw xmax and MultiXact members, lock/row_records.go) belongs to
// a row version. Whoever takes versions away from a relation notes the relation
// under Engine.mu: VACUUM, every replaced or removed heap, and every rolled-back
// private heap. When the noting transaction has released its locks, the records
// whose version is in no heap are forgotten. A missed note only delays that to
// the next VACUUM of the relation, which always notes.
//
// VACUUM cannot make up for a relation that is not installed. So one that has row
// records always has a note, unless the ticket that made the first of them still
// runs. Three places keep that rule, and nobody can pass them by:
//   - noteVanishedRelations notes it at the end of that ticket;
//   - replaceRelationsLocked notes a relation that leaves the installed ones;
//   - forgetRowRecords uses the note up only when no record is left.
type rowRecordRetirement struct {
	pending atomic.Int32 // len(notes); an ordinary commit pays only this load
	notes   map[ids.ObjectAddress]rowRecordNote
	lowest  uint64 // no note has a lower boundary, so an older snapshot blocks all
	// Set only by a test, before any use: runs just before the note of a relation
	// that is not installed goes back.
	beforeReturn func()
}

// rowRecordNote merges all notes of one relation that are not yet claimed.
type rowRecordNote struct {
	boundary uint64 // snapshots with an Xmin up to it may still read an old heap
	// Transactions that may still run: those that noted the relation, and those
	// that keep records of it although it is gone.
	noters []*lock.Outcome
}

// NoteRowRecordsLocked notes that row versions were taken away from the relation
// at address, and that its records stay at least until the noters have ended. The
// caller passes the Outcome of the ticket that it is about to end: by the time of
// a rollback the visibility registry no longer knows the transaction. A nil noter
// says that no transaction owns the change. Caller holds Engine.mu.
func (e *Engine) NoteRowRecordsLocked(address ids.ObjectAddress, noters ...*lock.Outcome) {
	e.rowRecords.putLocked(address, e.Visibility.RowRecordBoundaryLocked(), noters)
}

func (r *rowRecordRetirement) putLocked(address ids.ObjectAddress, boundary uint64, noters []*lock.Outcome) {
	if r.notes == nil {
		r.notes = make(map[ids.ObjectAddress]rowRecordNote)
	}
	if len(r.notes) == 0 {
		r.lowest = boundary
	}
	r.lowest = min(r.lowest, boundary)
	note := r.notes[address]
	note.boundary = max(note.boundary, boundary)
	note.noters = slices.DeleteFunc(note.noters, (*lock.Outcome).OwnershipEnded)
	for _, noter := range noters {
		if noter != nil && !slices.Contains(note.noters, noter) {
			note.noters = append(note.noters, noter)
		}
	}
	r.notes[address] = note
	r.pending.Store(int32(len(r.notes)))
}

// claimLocked takes the notes whose noters have all ended and whose old heaps no
// snapshot can read, oldest being the lowest Xmin of all snapshots. The caller
// alone settles them. Caller holds Engine.mu.
func (r *rowRecordRetirement) claimLocked(oldest uint64) []ids.ObjectAddress {
	if len(r.notes) == 0 || r.lowest >= oldest {
		return nil
	}
	var ready []ids.ObjectAddress
	r.lowest = ^uint64(0)
	for address, note := range r.notes {
		if note.boundary < oldest && !slices.ContainsFunc(note.noters, func(o *lock.Outcome) bool { return !o.OwnershipEnded() }) {
			ready = append(ready, address)
			delete(r.notes, address)
			continue
		}
		r.lowest = min(r.lowest, note.boundary)
	}
	r.pending.Store(int32(len(r.notes)))
	return ready
}

func (r *rowRecordRetirement) clearLocked() {
	r.notes = nil
	r.pending.Store(0)
}

// replaceRelationsLocked installs next within the current epoch, on behalf of the
// transaction of noter, and notes every relation whose heap changes, appears or
// vanishes with it. Caller holds Engine.mu.
func (e *Engine) replaceRelationsLocked(next map[ids.ObjectAddress]*storage.Relation, noter *lock.Outcome) {
	for address, installed := range e.Storage.Relations {
		if replacement := next[address]; installed != replacement && !sameHeapRoots(installed, replacement) {
			e.NoteRowRecordsLocked(address, noter)
		}
	}
	for address := range next {
		if e.Storage.Relations[address] == nil {
			// The transaction may have truncated or rewritten its new relation.
			e.NoteRowRecordsLocked(address, noter)
		}
	}
	e.Storage.ReplaceRelationsLocked(next)
}

// noteVanishedRelations notes the relations with row records of ticket that are
// not installed now that it has ended: its transaction created them and dropped
// them again or rolled back, in whatever way. Neither Engine.mu nor the lock
// manager's mutex is held.
func (e *Engine) noteVanishedRelations(ticket *lock.Ticket) {
	records := ticket.FirstRecords()
	if len(records) == 0 {
		return
	}
	e.Mu.Lock()
	defer e.Mu.Unlock()
	epoch := e.Catalog.State.Epoch()
	for ref := range records {
		if ref.Domain() == e.Catalog.Domain && ref.Epoch == epoch && e.Storage.Relations[ref.Address] == nil {
			e.NoteRowRecordsLocked(ref.Address)
		}
	}
}

// sameHeapRoots reports that b still has every version of a. Two empty heaps have
// the same roots, but the transaction between them can have thrown away versions
// that only it saw: by TRUNCATE, ON COMMIT DELETE ROWS or a rewrite. So they never
// count as the same.
func sameHeapRoots(a, b *storage.Relation) bool {
	return a != nil && b != nil && len(a.Versions) != 0 && storage.SameVersionRoot(a.Versions, b.Versions) &&
		a.Retained == b.Retained && a.Discarded == b.Discarded && a.Headers == b.Headers
}

// settleRowRecords forgets the records of versions that no snapshot and no open
// transaction can reach any more. It runs after a ticket has ended, with neither
// Engine.mu nor the lock manager's mutex held. Notes that are not ready stay for
// a later ticket end. It looks again after settling: a transaction that ends
// while its note is claimed cannot see the note that forgetRowRecords puts back.
func (e *Engine) settleRowRecords() {
	for e.rowRecords.pending.Load() != 0 {
		e.Mu.Lock()
		epoch := e.Catalog.State.Epoch()
		ready := e.rowRecords.claimLocked(e.Visibility.OldestSnapshotXminLocked())
		e.Mu.Unlock()
		if len(ready) == 0 {
			return
		}
		for _, address := range ready {
			e.forgetRowRecords(e.Catalog.Domain.Ref(epoch, address))
		}
	}
}

// forgetRowRecords settles the claimed note of ref: it forgets the ended records
// whose version is in no root of the installed heap. The heap is read after the
// records are listed: an ended transaction published or discarded its versions
// before its ticket ended, so a listed version that is missing now is gone for
// good. A snapshot taken since the claim can still read a heap that was replaced
// since then; that replacement has noted the relation again, and the new note
// then settles the records of both.
//
// Records with a running member or creator stay. The next VACUUM settles them,
// but there is none for a relation that is not installed: its note goes back
// until no record is left, and waits for those transactions. They need not have
// noted the relation themselves. One that rolled back to a savepoint, for
// example, no longer locks the relation, so another session can drop it.
func (e *Engine) forgetRowRecords(ref ids.ObjectRef) {
	records := e.Locks.EndedRowRecords(ref)
	var heap storage.Relation
	e.Mu.Lock()
	_, notedAgain := e.rowRecords.notes[ref.Address]
	if notedAgain || e.Catalog.State.Epoch() != ref.Epoch {
		e.Mu.Unlock()
		return
	}
	installed := e.Storage.Relations[ref.Address]
	if installed != nil {
		heap = storage.Relation{Versions: installed.Versions, Retained: installed.Retained, Discarded: installed.Discarded, Headers: installed.Headers}
	}
	e.Mu.Unlock()
	left := e.Locks.ForgetRowRecords(ref, recordsWithoutVersion(records, &heap))
	if installed != nil || !left {
		return
	}
	running := e.Locks.RowRecordOwners(ref)
	if e.rowRecords.beforeReturn != nil {
		e.rowRecords.beforeReturn()
	}
	e.Mu.Lock()
	defer e.Mu.Unlock()
	if e.Catalog.State.Epoch() == ref.Epoch {
		e.NoteRowRecordsLocked(ref.Address, running...)
	}
}

// recordsWithoutVersion returns the records whose version is in no root of heap.
// It reuses the memory of records.
func recordsWithoutVersion(records []lock.RowRecord, heap *storage.Relation) []lock.RowRecord {
	if len(records) == 0 {
		return nil
	}
	missing := make(map[ids.VersionID]bool, len(records))
	for _, record := range records {
		missing[record.Version()] = true
	}
	for version := range heap.PhysicalVersions() {
		delete(missing, version)
		if len(missing) == 0 {
			return nil
		}
	}
	return slices.DeleteFunc(records, func(record lock.RowRecord) bool { return !missing[record.Version()] })
}
