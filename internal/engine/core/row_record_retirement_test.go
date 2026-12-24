package core_test

import (
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/session"
)

// rowRecordFixture has a table t of three rows, each updated once.
func rowRecordFixture(t *testing.T) (e *core.Engine, writer, reader *session.Session, ref ids.ObjectRef) {
	t.Helper()
	e = engine.New()
	writer, reader = enginetest.StartSession(t, e, nil), enginetest.StartSession(t, e, nil)
	enginetest.SessionSQL(t, writer, "CREATE TABLE t(v INT)")
	enginetest.SessionSQL(t, writer, "INSERT INTO t VALUES (1), (2), (3)")
	enginetest.SessionSQL(t, writer, "UPDATE t SET v = v + 1")
	for tuple := range e.Locks.Inspect().MultiRows {
		ref = tuple.ObjectRef
	}
	requireRowRecords(t, e, "after UPDATE", 3, 0)
	return e, writer, reader, ref
}

func requireRowRecords(t *testing.T, e *core.Engine, when string, records, notes int) {
	t.Helper()
	if got := len(e.Locks.Inspect().MultiRows); got != records {
		t.Fatalf("%s: %d row records, want %d", when, got, records)
	}
	if got := core.EngineRowRecordNotes(e); got != notes {
		t.Fatalf("%s: %d notes, want %d", when, got, notes)
	}
}

// A note stays while a snapshot can read the old heap. After that exactly one
// ending transaction claims it, and the others leave its records alone.
func TestRowRecordNoteIsClaimedOnce(t *testing.T) {
	e, writer, reader, ref := rowRecordFixture(t)
	enginetest.SessionSQL(t, reader, "BEGIN ISOLATION LEVEL REPEATABLE READ")
	// The snapshot does not block this older note, but its transaction runs.
	e.Mu.Lock()
	e.NoteRowRecordsLocked(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 999999}, reader.Transactions.Ticket.Outcome())
	e.Mu.Unlock()
	enginetest.SessionSQL(t, writer, "UPDATE t SET v = v + 1")
	enginetest.SessionSQL(t, reader, "SELECT 1")
	enginetest.SessionSQL(t, writer, "TRUNCATE t")
	enginetest.SessionSQL(t, writer, "SELECT 1")
	requireRowRecords(t, e, "open snapshot", 6, 2)
	if claimed := core.EngineClaimRowRecordNotes(e); claimed != nil {
		t.Fatal("claimed under an open snapshot", claimed)
	}

	e.Mu.Lock()
	e.Visibility.DropSnapshotLocked(reader.Transactions.Ref)
	e.Mu.Unlock()
	if claimed := core.EngineClaimRowRecordNotes(e); !slices.Equal(claimed, []ids.ObjectAddress{ref.Address}) {
		t.Fatal("claimed after the snapshot", claimed)
	}
	if again := core.EngineClaimRowRecordNotes(e); again != nil {
		t.Fatal("claimed twice", again)
	}
	enginetest.SessionSQL(t, writer, "SELECT 1")
	requireRowRecords(t, e, "claimed by another transaction", 6, 1)
	core.EngineForgetRowRecords(e, ref)
	requireRowRecords(t, e, "settled", 0, 1)
	enginetest.SessionSQL(t, reader, "COMMIT")
	requireRowRecords(t, e, "end of the last noting transaction", 0, 0)
}

// A note waits for every transaction that noted the relation, whichever ends first.
func TestRowRecordNoteWaitsForNotingTransactions(t *testing.T) {
	e, _, reader, ref := rowRecordFixture(t)
	other, _ := blockingUnitOwner(t, e)
	enginetest.SessionSQL(t, reader, "BEGIN")
	e.Mu.Lock()
	for _, noter := range []*session.Session{reader, other, reader} {
		e.NoteRowRecordsLocked(ref.Address, noter.Transactions.Ticket.Outcome())
	}
	e.Mu.Unlock()
	enginetest.SessionSQL(t, reader, "COMMIT")
	requireRowRecords(t, e, "one noting transaction runs", 3, 1)
	enginetest.SessionSQL(t, other, "COMMIT")
	requireRowRecords(t, e, "both have ended", 3, 0) // the versions still exist
}

// A snapshot that begins after the claim keeps the heap that a later TRUNCATE
// replaces, so the claimed note must not settle against the new heap.
func TestRowRecordClaimYieldsToNewNote(t *testing.T) {
	e, writer, reader, ref := rowRecordFixture(t)
	e.Mu.Lock()
	e.NoteRowRecordsLocked(ref.Address, nil)
	e.Mu.Unlock()
	if claimed := core.EngineClaimRowRecordNotes(e); len(claimed) != 1 {
		t.Fatal("claimed", claimed)
	}
	enginetest.SessionSQL(t, reader, "BEGIN ISOLATION LEVEL REPEATABLE READ")
	enginetest.SessionSQL(t, reader, "SELECT 1")
	enginetest.SessionSQL(t, writer, "TRUNCATE t")
	core.EngineForgetRowRecords(e, ref)
	requireRowRecords(t, e, "snapshot of the replaced heap", 3, 1)
	enginetest.SessionSQL(t, reader, "COMMIT")
	requireRowRecords(t, e, "after the snapshot", 0, 0)
}

// A catalog stage that is published before the end of its transaction removes a
// table. The note waits for that transaction, which has row records itself.
func TestRowRecordNoteOfPublishedStageWaits(t *testing.T) {
	e, writer, owner, ref := rowRecordFixture(t)
	enginetest.SessionSQL(t, owner, "BEGIN")
	enginetest.SessionSQL(t, owner, "UPDATE t SET v = v + 1")
	stage := e.BeginCatalogStage(e.CatalogRead())
	stage.Initial.Tx = owner.Transactions.Ref
	if err := stage.Remove(ref); err != nil {
		t.Fatal(err)
	}
	enginetest.PublishStage(t, e, stage)
	enginetest.SessionSQL(t, writer, "SELECT 1")
	requireRowRecords(t, e, "the publishing transaction runs", 6, 1)
	enginetest.SessionSQL(t, owner, "ROLLBACK")
	requireRowRecords(t, e, "after its end", 0, 0)
}

// However a relation went that its own transaction had created: the end of the
// ticket that made its row records notes it, here with a snapshot still open.
func TestRowRecordsOfVanishedRelation(t *testing.T) {
	e, writer, reader, ref := rowRecordFixture(t)
	other, ticket := blockingUnitOwner(t, e)
	e.Mu.Lock()
	err := e.AssignTransactionXIDLocked(ticket.Ref())
	e.Mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	gone := ref
	gone.Address.ObjectID = 999999
	tuple := lock.MultiTuple{Resource: lock.Resource{ObjectRef: gone, Row: 1}, Version: 1}
	if err := e.Locks.Acquire(t.Context(), ticket, tuple.Resource, lock.ForUpdate); err != nil {
		t.Fatal(err)
	}
	if err := e.Locks.PhysicalEvents(ticket, []lock.MultiEvent{{Tuple: tuple, Mode: lock.MultiUpdateLock}}); err != nil {
		t.Fatal(err)
	}
	enginetest.SessionSQL(t, reader, "BEGIN ISOLATION LEVEL REPEATABLE READ")
	enginetest.SessionSQL(t, reader, "SELECT 1")
	enginetest.SessionSQL(t, writer, "SELECT 1")
	requireRowRecords(t, e, "its transaction runs", 4, 0)
	enginetest.SessionSQL(t, other, "COMMIT")
	requireRowRecords(t, e, "a snapshot is open", 4, 1)
	enginetest.SessionSQL(t, reader, "COMMIT")
	requireRowRecords(t, e, "after the snapshot", 3, 0)
}

// The relation is gone, but a transaction that rolled back to a savepoint runs
// and has row records of it. The settled note goes back and waits for it.
func TestRowRecordNoteWaitsForRunningMembers(t *testing.T) {
	e, writer, owner, _ := rowRecordFixture(t)
	other, _ := blockingUnitOwner(t, e)
	for _, s := range []*session.Session{owner, other} {
		enginetest.SessionSQL(t, s, "BEGIN")
		enginetest.SessionSQL(t, s, "SAVEPOINT a")
		enginetest.SessionSQL(t, s, "SELECT * FROM t WHERE v = 2 FOR KEY SHARE")
	}
	enginetest.SessionSQL(t, owner, "ROLLBACK TO a")
	enginetest.SessionSQL(t, other, "ROLLBACK TO a")
	requireRowRecords(t, e, "locked in savepoints", 4, 0)
	enginetest.SessionSQL(t, writer, "DROP TABLE t")
	requireRowRecords(t, e, "two members run", 1, 1)
	enginetest.SessionSQL(t, owner, "COMMIT")
	requireRowRecords(t, e, "one member runs", 1, 1)
	enginetest.SessionSQL(t, writer, "SELECT 1")
	requireRowRecords(t, e, "another transaction ends", 1, 1)
	enginetest.SessionSQL(t, other, "ROLLBACK")
	requireRowRecords(t, e, "both have ended", 0, 0)
}

// VACUUM always notes an installed relation again, so its note does not wait for
// running members.
func TestRowRecordNoteOfInstalledRelationIsUsedUp(t *testing.T) {
	e, writer, owner, _ := rowRecordFixture(t)
	enginetest.SessionSQL(t, owner, "BEGIN")
	enginetest.SessionSQL(t, owner, "SELECT * FROM t FOR UPDATE")
	enginetest.SessionSQL(t, writer, "VACUUM t")
	requireRowRecords(t, e, "a member runs", 6, 0)
	enginetest.SessionSQL(t, owner, "COMMIT")
}

// The last running member ends after the settling session has listed it and before
// the note goes back. The note was claimed, so the end of the member cannot settle
// it, and no other ticket ends afterwards: the settling session must look again.
func TestRowRecordMemberEndsBesideDrop(t *testing.T) {
	e, writer, owner, _ := rowRecordFixture(t)
	enginetest.SessionSQL(t, owner, "BEGIN")
	enginetest.SessionSQL(t, owner, "SAVEPOINT a")
	enginetest.SessionSQL(t, owner, "SELECT * FROM t FOR UPDATE")
	enginetest.SessionSQL(t, owner, "ROLLBACK TO a")
	calls := 0
	core.SetEngineRowRecordBeforeReturn(e, func() {
		if calls++; calls == 1 {
			enginetest.SessionSQL(t, owner, "COMMIT")
			requireRowRecords(t, e, "the member has ended, the note is claimed", 3, 0)
		}
	})
	enginetest.SessionSQL(t, writer, "DROP TABLE t")
	if calls != 1 {
		t.Fatalf("the note went back %d times, want once", calls)
	}
	requireRowRecords(t, e, "after DROP", 0, 0)
}
