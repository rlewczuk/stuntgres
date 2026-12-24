package locking_test

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"weak"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/session"
)

// recordProbe watches from outside what ended transactions leave behind. It
// holds no session or ticket, only weak pointers to them.
type recordProbe struct {
	t        *testing.T
	e        *core.Engine
	sessions []weak.Pointer[session.Session]
	tickets  []weak.Pointer[lock.Ticket]
}

// recordSession is one client of a probe. Unlike enginetest sessions it is not
// kept by a test cleanup.
type recordSession struct {
	*session.Session
	probe *recordProbe
}

func newRecordProbe(t *testing.T) *recordProbe { return &recordProbe{t: t, e: engine.New()} }

// use runs body with a new session and ends the session. It is not inlined, so
// that no stack slot of the caller keeps the session.
//
//go:noinline
func (p *recordProbe) use(body func(s recordSession)) {
	p.t.Helper()
	s, err := enginetest.OpenSession(context.Background(), p.e, session.SessionStart{ID: enginetest.NextSessionID()})
	if err != nil {
		p.t.Fatal(err)
	}
	p.sessions = append(p.sessions, weak.Make(s))
	defer func() {
		s.RequestEnd(session.CleanClose)
		if err := s.WaitEnd(context.Background()); err != nil {
			p.t.Error(err)
		}
	}()
	body(recordSession{s, p})
}

// run executes statements one after another, each in its own operation.
func (s recordSession) run(statements ...string) {
	s.probe.t.Helper()
	for _, statement := range statements {
		if err := s.try(statement); err != nil {
			s.probe.t.Fatalf("%s: %v", statement, err)
		}
	}
}

func (s recordSession) try(statement string) error {
	op, err := s.Acquire(context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	result, err := s.probe.e.Execute(op, enginetest.LockStatement(statement), 0, nil)
	if err == nil && result.Rows != nil {
		err = result.Rows.Close()
	}
	return err
}

// message executes statements as one simple Query message without BEGIN: they
// share an implicit transaction, and an error rolls all of them back.
func (s recordSession) message(statements ...string) error {
	op, err := s.Acquire(context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	scope, err := s.probe.e.StartStatement(op)
	if err != nil {
		return err
	}
	if err := scope.RetainMessage(); err != nil {
		return errors.Join(err, scope.Finish(err))
	}
	for i, statement := range statements {
		if i != 0 {
			if scope, err = scope.NextStatement(); err != nil {
				break
			}
		}
		_, err = scope.Execute(enginetest.LockStatement(statement), 0, nil)
		if finishErr := scope.Finish(err); err == nil {
			err = finishErr
		}
		if err != nil {
			break
		}
	}
	return scope.FinishMessage(err)
}

// cancelledCommit commits the open transaction natively, not by SQL, with an
// operation whose context has been cancelled. That rolls it back.
func (s recordSession) cancelledCommit() error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	op, err := s.Acquire(ctx)
	if err != nil {
		return err
	}
	defer op.Done()
	cancel()
	_, err = s.probe.e.Commit(op, s.Transactions.Ref)
	return err
}

// sample remembers the ticket of the open transaction.
func (s recordSession) sample() {
	s.probe.t.Helper()
	if s.Transactions.Ticket == nil {
		s.probe.t.Fatal("no open transaction to sample")
	}
	s.probe.tickets = append(s.probe.tickets, weak.Make(s.Transactions.Ticket))
}

// check requires that every row record belongs to a version of an installed
// heap, that no ended transaction is registered anywhere, and that no ended
// ticket or session is reachable.
func (p *recordProbe) check(when string) {
	p.t.Helper()
	records := p.e.Locks.Inspect().MultiRows
	versions, heaps := 0, make(map[ids.ObjectAddress]map[ids.VersionID]bool)
	p.e.Mu.Lock()
	for address, heap := range p.e.Storage.Relations {
		heaps[address] = make(map[ids.VersionID]bool)
		for version := range heap.PhysicalVersions() {
			heaps[address][version] = true
		}
		versions += len(heaps[address])
	}
	p.e.Mu.Unlock()
	stray := 0
	for tuple := range records {
		if !heaps[tuple.Address][tuple.Version] {
			stray++
		}
	}
	if stray != 0 || len(records) > versions {
		p.t.Errorf("%s: %d row records for %d row versions, %d of them without a version", when, len(records), versions, stray)
	}
	// The assignment of an XID moves all ended identities out of the history, so
	// only the assigned one is left, however many transactions were open before.
	p.use(func(s recordSession) { s.run("SELECT pg_current_xact_id()") })
	p.e.Mu.Lock()
	entries, history := len(p.e.Visibility.Entries), len(p.e.Visibility.History)
	p.e.Mu.Unlock()
	if entries != 0 {
		p.t.Errorf("%s: %d ended transactions are registered", when, entries)
	}
	if history != 1 {
		p.t.Errorf("%s: history has %d transactions, want only the last one", when, history)
	}
	// A stopped timer of a lock wait can keep its session until the runtime
	// drops the timer, so give the garbage collector several chances.
	sessions, tickets := 0, 0
	for deadline := time.Now().Add(enginetest.Liveness); ; time.Sleep(time.Millisecond) {
		runtime.GC()
		sessions, tickets = reachable(p.sessions), reachable(p.tickets)
		if sessions == 0 && tickets == 0 {
			return
		}
		if time.Now().After(deadline) {
			break
		}
	}
	p.t.Errorf("%s: %d of %d ended sessions and %d of %d ended tickets are reachable", when, sessions, len(p.sessions), tickets, len(p.tickets))
}

func reachable[T any](pointers []weak.Pointer[T]) int {
	n := 0
	for _, pointer := range pointers {
		if pointer.Value() != nil {
			n++
		}
	}
	return n
}

const recordTable = "CREATE TABLE t(id INT PRIMARY KEY, v INT)"
const recordRows = "INSERT INTO t SELECT i, 0 FROM generate_series(1, 16) i"

func TestEndedTransactionsLeaveNoRecords(t *testing.T) {
	const transactions = 20000
	p := newRecordProbe(t)
	p.use(func(s recordSession) { s.run(recordTable, recordRows) })
	for worker := range 4 {
		p.use(func(s recordSession) {
			for i := range transactions / 4 {
				update := fmt.Sprintf("UPDATE t SET v = v + 1 WHERE id = %d", i%16+1)
				if i%1000 != 0 {
					s.run(update)
					continue
				}
				s.run("BEGIN", update)
				s.sample()
				s.run([]string{"COMMIT", "ROLLBACK"}[worker%2])
			}
		})
	}
	p.use(func(s recordSession) { s.run("VACUUM t") })
	p.check("after VACUUM")
	if records := len(p.e.Locks.Inspect().MultiRows); records > 16 {
		t.Errorf("%d row records for 16 rows", records)
	}
	runtime.KeepAlive(p)
}

// A stable snapshot keeps the heap that TRUNCATE replaced, so it keeps the
// records of its versions too, until it ends.
func TestTransactionRecordsWaitForSnapshots(t *testing.T) {
	p := newRecordProbe(t)
	p.use(func(s recordSession) { s.run(recordTable, recordRows) })
	p.use(func(reader recordSession) {
		p.use(func(writer recordSession) {
			writer.run("UPDATE t SET v = 1")
			reader.run("BEGIN ISOLATION LEVEL REPEATABLE READ", "SELECT 1")
			writer.run("UPDATE t SET v = 2", "TRUNCATE t", "CREATE TABLE other(v INT)")
		})
		if records := len(p.e.Locks.Inspect().MultiRows); records != 32 {
			t.Errorf("%d of 32 row records are left for the open snapshot", records)
		}
		reader.run("COMMIT")
	})
	p.check("after the snapshot")
	if records := len(p.e.Locks.Inspect().MultiRows); records != 0 {
		t.Errorf("%d row records of the replaced heap are left", records)
	}
	runtime.KeepAlive(p)
}

// Other transactions that end first must not use up the note of a rollback to
// a savepoint: its records still have a running member.
func TestTransactionRecordsWaitForNotingTransaction(t *testing.T) {
	p := newRecordProbe(t)
	p.use(func(s recordSession) { s.run(recordTable, recordRows) })
	p.use(func(s recordSession) {
		s.run("BEGIN", "SAVEPOINT a", "CREATE TABLE n(v INT)", "INSERT INTO n VALUES (1)", "UPDATE n SET v = 2", "ROLLBACK TO a")
		p.use(func(other recordSession) { other.run("SELECT 1", "CREATE TABLE other(v INT)") })
		if records := len(p.e.Locks.Inspect().MultiRows); records != 1 {
			t.Errorf("%d row records of the running transaction, want 1", records)
		}
		s.run("COMMIT")
	})
	p.check("after the noting transaction")
	runtime.KeepAlive(p)
}

// endTickets ends lock tickets of other sessions all the time until the returned
// function is called. Each end claims the row record notes that look ready.
func (p *recordProbe) endTickets() (stop func()) {
	var stopped atomic.Bool
	var running sync.WaitGroup
	for range 2 {
		running.Add(1)
		go func() {
			defer running.Done()
			for !stopped.Load() {
				ticket, err := p.e.Locks.RegisterSession(p.e.Catalog.Domain.Session(enginetest.NextSessionID()))
				if err != nil {
					p.t.Error(err)
					return
				}
				p.e.EndLockOwner(ticket)
				runtime.Gosched()
			}
		}()
	}
	return func() {
		stopped.Store(true)
		running.Wait()
	}
}

// besideTicketEnds runs round many times while lock tickets of other sessions
// end, and requires that each round leaves no row record. A round leaves no row
// in a table, and nothing vacuums: a record that is still there would stay.
func (p *recordProbe) besideTicketEnds(round func(s recordSession), setup ...string) {
	p.t.Helper()
	p.use(func(s recordSession) { s.run(setup...) })
	stop := p.endTickets()
	defer func() { stop() }()
	for i := range 100 {
		p.use(round)
		if len(p.e.Locks.Inspect().MultiRows) == 0 {
			continue
		}
		// Another ticket may have claimed the note and still settle it.
		stop()
		if records := len(p.e.Locks.Inspect().MultiRows); records != 0 {
			p.t.Fatalf("round %d leaves %d row records without a version", i, records)
		}
		stop = p.endTickets()
	}
}

// A transaction that throws its private heap away notes the relation before its
// ticket ends. No ticket that ends in between may use up that note: the records
// still have a running member. The heap replaces one of an existing table, so
// that only the rollback itself can note it, not the end of the relation.
func TestRolledBackHeapRecordsBesideOtherTicketEnds(t *testing.T) {
	replace := []string{"BEGIN", "TRUNCATE t", "INSERT INTO t VALUES (1), (2)", "UPDATE t SET v = v + 1"}
	with := func(statements ...string) []string { return append(replace[:4:4], statements...) }
	const duplicate = "UPDATE t SET v = 7"
	// t has pending trigger events after an UPDATE, so another table is dropped.
	drop := []string{"TRUNCATE u", "INSERT INTO u VALUES (1), (2)", "UPDATE u SET v = v + 1", "DROP TABLE u"}
	const block = "TRUNCATE u; INSERT INTO u VALUES (1); UPDATE u SET v = 2;"
	for _, tc := range []struct {
		name       string
		statements []string
		end        string // empty: the session ends with its transaction open; "message": no BEGIN, one message; "cancelled": a native Commit
		fails      bool   // end reports an error and rolls back
	}{
		{"rollback", replace, "ROLLBACK", false},
		{"rollback_and_chain", replace, "ROLLBACK AND CHAIN", false},
		{"rollback_after_drop", append([]string{"BEGIN"}, drop...), "ROLLBACK", false},
		{"session_end", replace, "", false},
		{"cancelled_commit", replace, "cancelled", true},
		{"failed_commit", with(duplicate), "COMMIT", true},
		{"failed_prepare", with(duplicate), "PREPARE TRANSACTION 'g'", true},
		{"failed_prepare_trigger", []string{"BEGIN", "INSERT INTO w VALUES (1)"}, "PREPARE TRANSACTION 'g'", true},
		{"rollback_prepared", with("PREPARE TRANSACTION 'g'"), "ROLLBACK PREPARED 'g'", false},
		{"failed_block", replace, "SELECT 1/0", true},
		{"failed_autocommit", nil, "DO $$ BEGIN " + block + " RAISE 'no'; END $$", true},
		{"failed_message", with("SELECT 1/0")[1:], "message", true},
		{"block_rollback", nil, "DO $$ BEGIN " + block + " ROLLBACK; END $$", false},
		{"block_exception", nil, "DO $$ BEGIN " + block + " RAISE 'no'; EXCEPTION WHEN OTHERS THEN NULL; END $$", false},
		{"block_exception_after_drop", nil, "DO $$ BEGIN " + block + " DROP TABLE u; RAISE 'no'; EXCEPTION WHEN OTHERS THEN NULL; END $$", false},
		{"savepoint", append([]string{"BEGIN", "SAVEPOINT a"}, with("ROLLBACK TO a")[1:]...), "COMMIT", false},
		{"savepoint_after_drop", append(append([]string{"BEGIN", "SAVEPOINT a"}, drop...), "ROLLBACK TO a"), "COMMIT", false},
		{"created_table", []string{"BEGIN", "CREATE TABLE n(v INT)", "INSERT INTO n VALUES (1), (2)", "UPDATE n SET v = v + 1"}, "ROLLBACK", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newRecordProbe(t)
			p.besideTicketEnds(func(s recordSession) {
				end := func() error { return s.try(tc.end) }
				switch tc.end {
				case "message":
					end = func() error { return s.message(tc.statements...) }
				case "cancelled":
					end = s.cancelledCommit
				}
				if tc.end != "message" {
					s.run(tc.statements...)
				}
				if tc.end == "" {
					return
				}
				if err := end(); (err != nil) != tc.fails {
					t.Fatalf("%s: %v", tc.end, err)
				}
			}, "CREATE TABLE t(v INT UNIQUE DEFERRABLE INITIALLY DEFERRED)", "CREATE TABLE u(v INT)", "CREATE TABLE w(v INT)",
				"CREATE FUNCTION f() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN "+block+" RAISE 'no'; END $$",
				"CREATE CONSTRAINT TRIGGER g AFTER INSERT ON w DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION f()")
		})
	}
}

// The records of a heap go with a committed DROP or TRUNCATE, although the
// transaction itself made some of them. A relation that the same transaction
// created never was in the catalog, so no later VACUUM could remove its records.
func TestDroppedHeapRecordsBesideOtherTicketEnds(t *testing.T) {
	create := []string{"BEGIN", "CREATE TABLE n(v INT)", "INSERT INTO n VALUES (1), (2)", "UPDATE n SET v = v + 1"}
	with := func(statements ...string) []string { return append(create[:4:4], statements...) }
	inSavepoint := func(statements ...string) []string {
		return append([]string{"BEGIN", "SAVEPOINT a"}, with(statements...)[1:]...)
	}
	const rewrite = "ALTER TABLE t ALTER v TYPE INT USING v + 0"
	const block = "CREATE TEMP TABLE n(v INT); INSERT INTO n VALUES (1); UPDATE n SET v = 2; DROP TABLE n;"
	for _, tc := range []struct {
		name       string
		statements []string
	}{
		{"truncate", []string{"BEGIN", "INSERT INTO t VALUES (1), (2)", "UPDATE t SET v = v + 1", "TRUNCATE t", "COMMIT"}},
		// The table is empty before and after: only the transaction itself saw the rows.
		{"truncate_locked", []string{"BEGIN", "INSERT INTO t VALUES (1), (2)", "SELECT * FROM t FOR UPDATE", "TRUNCATE t", "COMMIT"}},
		{"truncate_twice", []string{"BEGIN", "TRUNCATE t", "INSERT INTO t VALUES (1), (2)", "UPDATE t SET v = v + 1", "TRUNCATE t", "COMMIT"}},
		{"truncate_after_rewrite", []string{"BEGIN", rewrite, "INSERT INTO t VALUES (1), (2)", "SELECT * FROM t FOR UPDATE", "TRUNCATE t", "COMMIT"}},
		{"rewrite_after_savepoint", []string{"BEGIN", rewrite, "SAVEPOINT a", "INSERT INTO t VALUES (1), (2)", "SELECT * FROM t FOR UPDATE", "ROLLBACK TO a", rewrite, "COMMIT"}},
		{"rewrite_after_truncate", []string{"BEGIN", "INSERT INTO t VALUES (1), (2)", "SELECT * FROM t FOR UPDATE", "TRUNCATE t", rewrite, "COMMIT"}},
		{"drop", []string{"CREATE TABLE n(v INT)", "INSERT INTO n VALUES (1), (2)", "BEGIN", "UPDATE n SET v = v + 1", "DROP TABLE n", "COMMIT"}},
		{"drop_prepared", []string{"CREATE TABLE n(v INT)", "INSERT INTO n VALUES (1), (2)", "BEGIN", "UPDATE n SET v = v + 1", "DROP TABLE n", "PREPARE TRANSACTION 'g'", "COMMIT PREPARED 'g'"}},
		{"created", with("DROP TABLE n", "COMMIT")},
		{"created_rollback", with("DROP TABLE n", "ROLLBACK")},
		{"created_two", []string{"BEGIN", "CREATE TABLE n(v INT)", "CREATE TABLE m(v INT)", "INSERT INTO n VALUES (1)", "INSERT INTO m VALUES (1)",
			"UPDATE n SET v = 2", "UPDATE m SET v = 2", "DROP TABLE n", "DROP TABLE m", "COMMIT"}},
		{"created_prepared", with("DROP TABLE n", "PREPARE TRANSACTION 'g'", "COMMIT PREPARED 'g'")},
		{"created_rewritten", with("ALTER TABLE n ALTER v TYPE BIGINT", "DROP TABLE n", "COMMIT")},
		{"created_in_savepoint", inSavepoint("DROP TABLE n", "ROLLBACK TO a", "COMMIT")},
		{"created_in_released_savepoint", inSavepoint("RELEASE a", "DROP TABLE n", "COMMIT")},
		{"on_commit_drop", []string{"BEGIN", "CREATE TEMP TABLE n(v INT) ON COMMIT DROP", "INSERT INTO n VALUES (1), (2)", "UPDATE n SET v = v + 1", "COMMIT"}},
		{"block", []string{"DO $$ BEGIN " + block + " END $$"}},
		{"block_exception", []string{"DO $$ BEGIN " + block + " RAISE 'no'; EXCEPTION WHEN OTHERS THEN NULL; END $$"}},
		{"block_commit", []string{"DO $$ BEGIN " + block + " COMMIT; END $$"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			newRecordProbe(t).besideTicketEnds(func(s recordSession) { s.run(tc.statements...) }, "CREATE TABLE t(v INT)")
		})
	}
}

// ON COMMIT DELETE ROWS replaces one empty heap by another. The session stays
// open: its end would drop the table, and the records with it.
func TestDeletedRowsRecordsOfOpenSession(t *testing.T) {
	for _, tc := range []struct {
		name       string
		statements []string
	}{
		{"update", []string{"UPDATE n SET v = v + 1"}},
		{"lock", []string{"SELECT * FROM n FOR UPDATE"}},
		{"lock_in_savepoint", []string{"SAVEPOINT a", "SELECT * FROM n FOR UPDATE", "ROLLBACK TO a"}},
		{"truncate_and_update", []string{"TRUNCATE n", "INSERT INTO n VALUES (1), (2)", "UPDATE n SET v = v + 1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newRecordProbe(t)
			p.use(func(s recordSession) {
				s.run("CREATE TEMP TABLE n(v INT) ON COMMIT DELETE ROWS")
				for range 3 {
					s.run("BEGIN", "INSERT INTO n VALUES (1), (2)")
					s.run(tc.statements...)
					s.run("COMMIT")
				}
				if records := len(p.e.Locks.Inspect().MultiRows); records != 0 {
					t.Errorf("%d row records are left in the open session", records)
				}
			})
		})
	}
}

// ROLLBACK TO SAVEPOINT releases the lock on the table but keeps the row records
// of the running transaction. Another session can then drop the table. The end of
// the running transaction must still remove those records: it did not make the
// first record of the table, and no later VACUUM could remove them.
func TestDroppedHeapRecordsOfRunningTransaction(t *testing.T) {
	const update, lockRows = "UPDATE t SET v = v + 1", "SELECT * FROM t FOR UPDATE"
	inSavepoint := func(statement string) []string {
		return []string{"BEGIN", "SAVEPOINT a", statement, "ROLLBACK TO a"}
	}
	for _, tc := range []struct {
		name       string
		first      string // makes the first row records and commits
		locker     string // holds until the savepoint is rolled back
		statements []string
		ends       []string
	}{
		{"lock", update, "", inSavepoint(lockRows), []string{"COMMIT", "ROLLBACK"}},
		// The running transaction takes over all records, none has ended.
		{"lock_again", lockRows, "", inSavepoint(lockRows), []string{"COMMIT", "ROLLBACK"}},
		{"update", update, "", inSavepoint(update), []string{"COMMIT", "ROLLBACK"}},
		{"delete", update, "", inSavepoint("DELETE FROM t"), []string{"COMMIT", "ROLLBACK"}},
		// The successors inherit the locker. It ends first, their creator runs.
		{"creator", update, "SELECT * FROM t FOR KEY SHARE", inSavepoint(update), []string{"COMMIT", "ROLLBACK"}},
		{"block_exception", update, "", []string{"BEGIN", "DO $$ BEGIN " + update + "; RAISE 'no'; EXCEPTION WHEN OTHERS THEN NULL; END $$"}, []string{"COMMIT", "ROLLBACK"}},
		{"prepared", update, "", append(inSavepoint(update), "PREPARE TRANSACTION 'g'"), []string{"COMMIT PREPARED 'g'", "ROLLBACK PREPARED 'g'"}},
	} {
		for _, end := range tc.ends {
			t.Run(tc.name+"/"+strings.ToLower(strings.Fields(end)[0]), func(t *testing.T) {
				p := newRecordProbe(t)
				p.besideTicketEnds(func(s recordSession) {
					p.use(func(other recordSession) {
						other.run("CREATE TABLE t(v INT)", "INSERT INTO t VALUES (1), (2)", tc.first)
						if tc.locker != "" {
							other.run("BEGIN", tc.locker)
						}
						s.run(tc.statements...)
						if tc.locker != "" {
							other.run("COMMIT")
						}
						other.run("DROP TABLE t")
					})
					s.run(end)
				})
			})
		}
	}
}

func TestEndedTransactionRecordsByKind(t *testing.T) {
	const update = "UPDATE t SET v = v + 1"
	explicit := func(end string, statements ...string) func(*recordProbe) {
		return func(p *recordProbe) {
			p.use(func(s recordSession) {
				s.run("BEGIN")
				s.run(statements...)
				s.sample()
				s.run(end)
			})
		}
	}
	for _, tc := range []struct {
		name   string
		vacuum bool // the records go with VACUUM, not already at the end
		run    func(*recordProbe)
	}{
		{"commit", true, explicit("COMMIT", update, update)},
		{"rollback", true, explicit("ROLLBACK", update, update)},
		{"savepoint_released", true, explicit("COMMIT", "SAVEPOINT a", update, "RELEASE a", update)},
		{"savepoint_rolled_back", true, explicit("COMMIT", update, "SAVEPOINT a", update, "DELETE FROM t WHERE id > 8", "ROLLBACK TO a", update)},
		{"for_update", true, explicit("COMMIT", "SELECT * FROM t FOR UPDATE")},
		{"insert_update_delete", true, explicit("COMMIT", "INSERT INTO t VALUES (20, 0), (21, 0)", update, "DELETE FROM t WHERE id = 20")},
		{"insert_update_rollback", true, explicit("ROLLBACK", "INSERT INTO t VALUES (20, 0), (21, 0)", update, update)},
		{"truncate", false, explicit("COMMIT", update, "TRUNCATE t")},
		{"truncate_rolled_back", true, explicit("ROLLBACK", update, "TRUNCATE t", "INSERT INTO t VALUES (1, 0)", update, update)},
		{"truncate_to_savepoint", true, explicit("COMMIT", update, "SAVEPOINT a", "TRUNCATE t", "INSERT INTO t VALUES (1, 0)", update, update, "ROLLBACK TO a")},
		{"truncate_after_updates", false, func(p *recordProbe) {
			p.use(func(s recordSession) { s.run(update, update, "TRUNCATE t") })
		}},
		{"drop", false, explicit("COMMIT", update, "DROP TABLE t")},
		{"drop_after_updates", false, func(p *recordProbe) {
			p.use(func(s recordSession) { s.run(update, update, "DROP TABLE t") })
		}},
		{"drop_rolled_back", true, explicit("ROLLBACK", update, "DROP TABLE t")},
		{"drop_to_savepoint", true, explicit("COMMIT", update, "SAVEPOINT a", "DROP TABLE t", "ROLLBACK TO a")},
		{"create_rolled_back", false, explicit("ROLLBACK", "CREATE TABLE n(v INT)", "INSERT INTO n VALUES (1)", "UPDATE n SET v = 2", "UPDATE n SET v = 3")},
		{"create_to_savepoint", false, explicit("COMMIT", "SAVEPOINT a", "CREATE TABLE n(v INT)", "INSERT INTO n VALUES (1)", "UPDATE n SET v = 2", "ROLLBACK TO a")},
		{"create_committed", false, explicit("COMMIT", "CREATE TABLE n(v INT)", "INSERT INTO n VALUES (1)", "UPDATE n SET v = 2", "UPDATE n SET v = 3")},
		{"create_truncate_committed", false, explicit("COMMIT", "CREATE TABLE n(v INT)", "INSERT INTO n VALUES (1)", "UPDATE n SET v = 2", "TRUNCATE n")},
		{"temporary_table", false, func(p *recordProbe) {
			p.use(func(s recordSession) {
				s.run("CREATE TEMPORARY TABLE n(v INT)", "INSERT INTO n VALUES (1)", "UPDATE n SET v = 2", "UPDATE n SET v = 3")
			})
		}},
		{"alter_rewrite", false, func(p *recordProbe) {
			p.use(func(s recordSession) { s.run(update, update, "ALTER TABLE t ALTER v TYPE BIGINT") })
		}},
		{"vacuum_full", false, func(p *recordProbe) {
			p.use(func(s recordSession) { s.run(update, update, "VACUUM FULL t") })
		}},
		{"multixact", true, func(p *recordProbe) {
			p.use(func(a recordSession) {
				p.use(func(b recordSession) {
					a.run("BEGIN", "SELECT * FROM t FOR KEY SHARE")
					b.run("BEGIN", "SELECT * FROM t FOR KEY SHARE", "UPDATE t SET v = 9")
					a.sample()
					b.sample()
					a.run("COMMIT")
					b.run("COMMIT")
				})
			})
		}},
		{"prepared", true, func(p *recordProbe) {
			for _, end := range []string{"COMMIT", "ROLLBACK"} {
				p.use(func(s recordSession) {
					s.run("BEGIN", update)
					s.sample()
					s.run("PREPARE TRANSACTION 'g'")
				})
				p.use(func(s recordSession) { s.run(end + " PREPARED 'g'") })
			}
		}},
		// All of them stay in the history until an XID is assigned after they end.
		{"writers_open_together", true, func(p *recordProbe) {
			var open func(id int)
			open = func(id int) {
				p.use(func(s recordSession) {
					s.run("BEGIN", fmt.Sprintf("UPDATE t SET v = 1 WHERE id = %d", id))
					if id > 1 {
						open(id - 1)
					}
					s.run("COMMIT")
				})
			}
			open(6)
		}},
		{"one_write_per_session", true, func(p *recordProbe) {
			for range 50 {
				p.use(func(s recordSession) { s.run(update) })
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newRecordProbe(t)
			p.use(func(s recordSession) { s.run(recordTable, recordRows) })
			tc.run(p)
			if tc.vacuum {
				p.use(func(s recordSession) { s.run("VACUUM") })
			}
			p.check(tc.name)
			runtime.KeepAlive(p)
		})
	}
}
