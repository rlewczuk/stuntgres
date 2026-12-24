package lock

import (
	"slices"
	"testing"

	"stuntgres/internal/engine/ids"
)

// endedVersions lists the versions whose records the relation of multiTuple
// could lose now, if no heap had them.
func (f *lockFixture) endedVersions() []ids.VersionID {
	var versions []ids.VersionID
	records := f.m.EndedRowRecords(f.multiTuple(1).ObjectRef)
	for _, record := range records {
		versions = append(versions, record.Version())
	}
	slices.Sort(versions)
	return versions
}

// forget removes the records of versions, as core does for versions that are in
// no heap, and returns the versions that still have a record.
func (f *lockFixture) forget(records []RowRecord, versions ...ids.VersionID) []ids.VersionID {
	records = slices.DeleteFunc(slices.Clone(records), func(r RowRecord) bool { return !slices.Contains(versions, r.Version()) })
	left := f.m.ForgetRowRecords(f.multiTuple(1).ObjectRef, records)
	recorded := f.recorded()
	if left != (len(recorded) != 0) {
		f.t.Fatal("records left:", left, recorded)
	}
	return recorded
}

func (f *lockFixture) recorded() []ids.VersionID {
	var left []ids.VersionID
	for tuple := range f.m.Inspect().MultiRows {
		left = append(left, tuple.Version)
	}
	slices.Sort(left)
	return left
}

// wantRunning checks which transactions keep records of the relation.
func (f *lockFixture) wantRunning(what string, want ...*Ticket) {
	f.t.Helper()
	running := f.m.RowRecordOwners(f.multiTuple(1).ObjectRef)
	if len(running) != len(want) {
		f.t.Fatalf("%s: %d running transactions, want %d", what, len(running), len(want))
	}
	for _, ticket := range want {
		if !slices.Contains(running, ticket.Outcome()) {
			f.t.Fatalf("%s: transaction %d is missing", what, ticket.AssignedPublicXID())
		}
	}
}

func (f *lockFixture) wantVersions(what string, got []ids.VersionID, want ...ids.VersionID) {
	f.t.Helper()
	if !slices.Equal(got, want) {
		f.t.Fatalf("%s: versions %v, want %v", what, got, want)
	}
}

// writer is a transaction with an XID.
func (f *lockFixture) writer(xid uint64) *Ticket {
	f.t.Helper()
	ticket := f.tx()
	ticket.MirrorFullXID(xid)
	return ticket
}

// update makes owner replace tuple by successor.
func (f *lockFixture) update(owner *Ticket, tuple MultiTuple, successor ids.VersionID) MultiTuple {
	f.t.Helper()
	f.multiGrant(owner, tuple, ForNoKeyUpdate)
	if err := f.m.PhysicalEvents(owner, []MultiEvent{{Tuple: tuple, Mode: MultiNoKeyAction, Successor: successor}}); err != nil {
		f.t.Fatal(err)
	}
	next := tuple
	next.Version = successor
	return next
}

func (f *lockFixture) end(ticket *Ticket, state ids.TxCompletion) {
	ticket.MirrorCompletion(state)
	f.m.End(ticket)
}

func TestRowRecordsOfRunningMembersStay(t *testing.T) {
	f := newLockFixture(t)
	a, b := f.writer(30), f.writer(40)
	one, two := f.multiTuple(1), f.multiTuple(2)
	f.multiGrant(a, one, ForKeyShare)
	f.multiEmit(a, one, MultiKeyShare)
	f.multiGrant(b, one, ForKeyShare)
	f.multiEmit(b, one, MultiKeyShare)
	f.multiGrant(a, two, ForUpdate)
	f.multiEmit(a, two, MultiUpdateLock)
	f.wantVersions("both run", f.endedVersions())
	f.wantRunning("both run", a, b)
	// A recorded completion is not yet the end of ownership.
	a.MirrorCompletion(ids.TxCommitted)
	f.wantVersions("before release", f.endedVersions())
	f.m.End(a)
	f.wantVersions("one runs", f.endedVersions(), 2)
	f.wantRunning("one runs", b)
	f.end(b, ids.TxAborted)
	f.wantVersions("both ended", f.endedVersions(), 1, 2)
	f.wantRunning("both ended")
	records := f.m.EndedRowRecords(one.ObjectRef)
	f.wantVersions("only the named records go", f.forget(records, 2), 1)
	f.wantVersions("all gone", f.forget(records, 1, 2))
	if len(f.m.rows) != 0 {
		t.Fatal("an empty table stays")
	}
}

func TestRowRecordOfPrivateSuccessorStays(t *testing.T) {
	f := newLockFixture(t)
	locker, updater := f.writer(30), f.writer(40)
	original := f.multiTuple(1)
	f.multiGrant(locker, original, ForKeyShare)
	f.multiEmit(locker, original, MultiKeyShare)
	successor := f.update(updater, original, 100)
	f.end(locker, ids.TxCommitted)
	// All members of the successor's record have ended, but the updater that
	// owns the still private successor has not.
	f.wantVersions("private successor", f.endedVersions())
	f.wantRunning("private successor", updater)
	observer := f.tx()
	if fact := f.tupleFact(observer, successor); !fact.Present || fact.Xmax != 30 {
		t.Fatal("the successor lost the xmax of its locker", fact)
	}
	f.end(updater, ids.TxCommitted)
	f.wantVersions("published successor", f.endedVersions(), 1, 100)
}

// The updater locks its own successor again: the new record still belongs to
// the running creator, also after a rollback to a savepoint before that lock.
func TestRowRecordOfReplacedSuccessorKeepsCreator(t *testing.T) {
	f := newLockFixture(t)
	locker, updater := f.writer(30), f.writer(40)
	original := f.multiTuple(1)
	f.multiGrant(locker, original, ForKeyShare)
	f.multiEmit(locker, original, MultiKeyShare)
	successor := f.update(updater, original, 100)
	held := f.m.Checkpoint(updater)
	f.update(updater, successor, 101)
	f.m.Restore(updater, held)
	f.end(locker, ids.TxAborted)
	f.wantVersions("creator runs", f.endedVersions())
	f.end(updater, ids.TxAborted)
	f.wantVersions("creator ended", f.endedVersions(), 1, 100, 101)
}

func TestRowRecordOfRevokedContributionStays(t *testing.T) {
	f := newLockFixture(t)
	owner := f.writer(30)
	held := f.m.Checkpoint(owner)
	tuple := f.multiTuple(1)
	f.multiGrant(owner, tuple, ForUpdate)
	f.multiEmit(owner, tuple, MultiUpdateLock)
	f.m.Restore(owner, held)
	if bits := f.m.Inspect(owner).Contributions[owner][tuple]; bits != 0 {
		t.Fatal("the savepoint kept the contribution", bits)
	}
	f.wantVersions("transaction runs", f.endedVersions())
	f.wantRunning("transaction runs", owner)
	f.end(owner, ids.TxCommitted)
	f.wantVersions("transaction ended", f.endedVersions(), 1)
}

func TestRowRecordOfPreparedTransactionStays(t *testing.T) {
	f := newLockFixture(t)
	owner := f.writer(30)
	tuple := f.multiTuple(1)
	f.multiGrant(owner, tuple, ForUpdate)
	f.multiEmit(owner, tuple, MultiUpdateLock)
	f.m.DetachTwoPhase(owner)
	f.wantVersions("prepared", f.endedVersions())
	f.end(owner, ids.TxCommitted)
	f.wantVersions("commit prepared", f.endedVersions(), 1)
}

func TestRowRecordsOfRepairedRow(t *testing.T) {
	f := newLockFixture(t)
	ordinary := f.multiTuple(7)
	repaired, err := TupleResource(ordinary.ObjectRef, 7, 7, 1<<32|5)
	if err != nil {
		t.Fatal(err)
	}
	both := []MultiTuple{ordinary, {repaired, 7}}
	for i, tuple := range both {
		owner := f.writer(uint64(30 + i))
		f.multiGrant(owner, tuple, ForUpdate)
		f.multiEmit(owner, tuple, MultiUpdateLock)
		f.end(owner, ids.TxCommitted)
	}
	rows := f.m.Inspect().MultiRows
	for i, tuple := range both {
		if row := rows[tuple]; len(rows) != 2 || len(row.Members) != 1 || row.Members[0].XID != uint32(30+i) {
			t.Fatal("the two keys of the version share a record", rows)
		}
	}
	f.wantVersions("both keys", f.endedVersions(), 7, 7)
	records := f.m.EndedRowRecords(ordinary.ObjectRef)
	f.wantVersions("both keys go", f.forget(records, 7))
}

func TestForgetRowRecordsRechecks(t *testing.T) {
	f := newLockFixture(t)
	first := f.writer(30)
	for row := ids.RowID(1); row <= 2; row++ {
		f.multiGrant(first, f.multiTuple(row), ForKeyShare)
		f.multiEmit(first, f.multiTuple(row), MultiKeyShare)
	}
	f.end(first, ids.TxCommitted)
	records := f.m.EndedRowRecords(f.multiTuple(1).ObjectRef)
	// Another transaction locks version 1 after the records were listed.
	second := f.writer(40)
	f.multiGrant(second, f.multiTuple(1), ForUpdate)
	f.multiEmit(second, f.multiTuple(1), MultiUpdateLock)
	f.wantVersions("relocked version", f.forget(records, 1, 2), 1)
	if fact := f.tupleFact(second, f.multiTuple(1)); !fact.Active || fact.Xmax != 40 {
		t.Fatal("the new record was changed", fact)
	}
}

// More records than one critical section handles, and a table that gives its
// memory back.
func TestRowRecordsInBatches(t *testing.T) {
	const rows = 3*rowRecordBatch + 17
	f := newLockFixture(t)
	owner := f.writer(30)
	for row := ids.RowID(1); row <= rows; row++ {
		f.multiGrant(owner, f.multiTuple(row), ForUpdate)
		f.multiEmit(owner, f.multiTuple(row), MultiUpdateLock)
	}
	f.end(owner, ids.TxCommitted)
	ref := f.multiTuple(1).ObjectRef
	records := f.m.EndedRowRecords(ref)
	if len(records) != rows {
		t.Fatalf("%d of %d records listed", len(records), rows)
	}
	records = slices.DeleteFunc(records, func(r RowRecord) bool { return r.Version() <= 5 })
	f.m.ForgetRowRecords(ref, records)
	f.wantVersions("survivors", f.recorded(), 1, 2, 3, 4, 5)
	if peak := f.m.rows[ref].peak; peak > 64 {
		t.Fatal("the shrunk table keeps its buckets", peak)
	}
}
