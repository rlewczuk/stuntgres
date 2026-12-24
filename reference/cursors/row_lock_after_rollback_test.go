package reference_test

import (
	"context"
	"database/sql"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"stuntgres/reference/fixture"
)

// rowLockSession is one session of a two-session row lock scenario.
type rowLockSession struct {
	conn *sql.Conn
	pid  int
}

type rowLockOutcome struct {
	rows string // "id:v ..." by id and value.
	err  error
}

func rowLockSessions(t *testing.T, p *fixture.Pair, b fixture.Backend) (x, y rowLockSession) {
	t.Helper()
	x.conn, x.pid = fixture.RoleTransactionConn(t, p, b)
	y.conn, y.pid = fixture.RoleTransactionConn(t, p, b)
	return x, y
}

func (s rowLockSession) exec(t *testing.T, ctx context.Context, queries ...string) {
	t.Helper()
	for _, query := range queries {
		if _, err := s.conn.ExecContext(ctx, query); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
}

// start runs a query that returns id and v beside the test.
func (s rowLockSession) start(t *testing.T, ctx context.Context, query string, prepared bool) <-chan rowLockOutcome {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 2*fixture.Liveness)
	done, joined := make(chan rowLockOutcome, 1), make(chan struct{})
	go func() {
		defer close(joined)
		outcome := fixture.RowQuery(ctx, s.conn, query, prepared, fixture.RawLegacy)
		done <- rowLockRows(outcome)
	}()
	t.Cleanup(func() {
		cancel()
		<-joined
	})
	return done
}

func rowLockRows(outcome fixture.RelationOutcome) (result rowLockOutcome) {
	if outcome.Stmt != nil {
		defer outcome.Stmt.Close()
	}
	if outcome.Err != nil {
		return rowLockOutcome{err: outcome.Err}
	}
	defer outcome.Rows.Close()
	var rows [][]int64
	for outcome.Rows.Next() {
		row := make([]int64, 2)
		if err := outcome.Rows.Scan(&row[0], &row[1]); err != nil {
			return rowLockOutcome{err: err}
		}
		rows = append(rows, row)
	}
	slices.SortFunc(rows, slices.Compare)
	text := make([]string, len(rows))
	for i, row := range rows {
		text[i] = fmt.Sprint(row[0], ":", row[1])
	}
	return rowLockOutcome{rows: strings.Join(text, " "), err: outcome.Rows.Err()}
}

// rowLockSettle waits until the waiter's statement ends or waits for the holder.
func rowLockSettle(t *testing.T, ctx context.Context, b fixture.Backend, waiter, holder rowLockSession, done <-chan rowLockOutcome) (outcome rowLockOutcome, waits bool) {
	t.Helper()
	deadline := time.Now().Add(fixture.Liveness)
	for time.Now().Before(deadline) {
		select {
		case outcome := <-done:
			return outcome, false
		default:
		}
		if err := b.DB.QueryRowContext(ctx, "SELECT $1=ANY(pg_blocking_pids($2))", holder.pid, waiter.pid).Scan(&waits); err != nil {
			t.Fatal(err)
		}
		if waits {
			return rowLockOutcome{}, true
		}
		runtime.Gosched()
	}
	t.Fatal("the statement neither ended nor waited for the other session")
	return rowLockOutcome{}, false
}

func rowLockFinish(t *testing.T, done <-chan rowLockOutcome) rowLockOutcome {
	t.Helper()
	select {
	case outcome := <-done:
		return outcome
	case <-time.After(fixture.Liveness):
		t.Fatal("the statement did not end after the other session's transaction")
		return rowLockOutcome{}
	}
}

func rowLockTable(t *testing.T, ctx context.Context, s rowLockSession) string {
	t.Helper()
	outcome := rowLockRows(fixture.RowQuery(ctx, s.conn, "SELECT id, v FROM s", false, fixture.RawLegacy))
	if outcome.err != nil {
		t.Fatal(outcome.err)
	}
	return outcome.rows
}

// The holder's change of row 3 while the waiter's statement reaches the row.
const (
	holderRollsBack = iota
	holderDeletes
	holderReinserts // Deletes and inserts the same key.
	holderUpdates
	holderOutcomes
)

// rowLockResult is what the waiter's statement returns and what the table holds
// once both sessions have ended. A statement without rows fails with 23505.
type rowLockResult struct{ rows, table string }

type rowLockWaiter struct {
	name, query string
	prepared    bool // Run it prepared too.
	want        [holderOutcomes]rowLockResult
}

const rowLockUndone = "UPDATE s SET v=7 WHERE id=3"
const rowLockCaught = "DO $$ BEGIN " + rowLockUndone + "; RAISE EXCEPTION 'x'; EXCEPTION WHEN raise_exception THEN NULL; END $$"

// rowLockUndo leaves the dead successor of an undone UPDATE behind row 3: in
// transactions of its own, or inside the waiter's or the holder's transaction.
type rowLockUndo struct {
	name                   string
	before, waiter, holder []string
}

var rowLockUndos = []rowLockUndo{
	{name: "rollback", before: []string{"BEGIN", rowLockUndone, "ROLLBACK"}},
	{name: "rollback_to", before: []string{"BEGIN", "SAVEPOINT u", rowLockUndone, "ROLLBACK TO u", "COMMIT"}},
	{name: "caught_error", before: []string{rowLockCaught}},
	{name: "rollback_vacuum", before: []string{"BEGIN", rowLockUndone, "ROLLBACK", "VACUUM s"}},
	{name: "waiter_rollback_to", waiter: []string{"SAVEPOINT u", rowLockUndone, "ROLLBACK TO u"}},
	{name: "waiter_caught_error", waiter: []string{rowLockCaught}},
	{name: "holder_rollback_to", holder: []string{"SAVEPOINT u", rowLockUndone, "ROLLBACK TO u"}},
	{name: "holder_caught_error", holder: []string{rowLockCaught}},
}

var rowLockHolders = []struct {
	name    string
	change  []string
	outcome int // After COMMIT.
}{
	{"delete", []string{"DELETE FROM s WHERE id=3"}, holderDeletes},
	{"update", []string{"UPDATE s SET v=50 WHERE id=3"}, holderUpdates},
	{"delete_insert", []string{"DELETE FROM s WHERE id=3", "INSERT INTO s VALUES (3,60)"}, holderReinserts},
}

func rowLockWaiters() []rowLockWaiter {
	unchanged := rowLockResult{"1:0 2:0 3:0", "1:0 2:0 3:0"}
	locks := [holderOutcomes]rowLockResult{unchanged, {"1:0 2:0", "1:0 2:0"}, {"1:0 2:0", "1:0 2:0 3:60"}, {"1:0 2:0 3:50", "1:0 2:0 3:50"}}
	// FOR KEY SHARE does not wait for an UPDATE of a column outside the key.
	keyShare := locks
	keyShare[holderUpdates].rows = "1:0 2:0 3:0"
	updated := [holderOutcomes]rowLockResult{{"1:1 2:1 3:1", "1:1 2:1 3:1"}, {"1:1 2:1", "1:1 2:1"}, {"1:1 2:1", "1:1 2:1 3:60"}, {"1:1 2:1 3:51", "1:1 2:1 3:51"}}
	deleted := [holderOutcomes]rowLockResult{{"1:0 2:0 3:0", ""}, {"1:0 2:0", ""}, {"1:0 2:0", "3:60"}, {"1:0 2:0 3:50", ""}}
	upserted := updated
	upserted[holderDeletes] = rowLockResult{"1:1 2:1 3:5", "1:1 2:1 3:5"}
	upserted[holderReinserts] = rowLockResult{"", "1:0 2:0 3:60"} // 23505
	return []rowLockWaiter{
		{"for_update", "SELECT id, v FROM s ORDER BY id FOR UPDATE", true, locks},
		{"for_no_key_update", "SELECT id, v FROM s ORDER BY id FOR NO KEY UPDATE", false, locks},
		{"for_share", "SELECT id, v FROM s ORDER BY id FOR SHARE", false, locks},
		{"for_key_share", "SELECT id, v FROM s ORDER BY id FOR KEY SHARE", false, keyShare},
		{"update", "UPDATE s SET v=v+1 RETURNING id, v", true, updated},
		{"update_from", "UPDATE s SET v=s.v+1 FROM r WHERE r.id=s.id RETURNING s.id, s.v", false, updated},
		{"delete", "DELETE FROM s RETURNING id, v", true, deleted},
		{"delete_using", "DELETE FROM s USING r WHERE r.id=s.id RETURNING s.id, s.v", false, deleted},
		{"merge_update", "MERGE INTO s USING r ON r.id=s.id WHEN MATCHED THEN UPDATE SET v=s.v+1 RETURNING s.id, s.v", false, updated},
		{"merge_delete", "MERGE INTO s USING r ON r.id=s.id WHEN MATCHED THEN DELETE RETURNING s.id, s.v", false, deleted},
		{"merge_insert", "MERGE INTO s USING r ON r.id=s.id WHEN MATCHED THEN UPDATE SET v=s.v+1 WHEN NOT MATCHED THEN INSERT VALUES (r.id,r.v) RETURNING s.id, s.v", false, upserted},
		{"on_conflict", "INSERT INTO s VALUES (3,90) ON CONFLICT (id) DO UPDATE SET v=s.v+1 RETURNING id, v", false, [holderOutcomes]rowLockResult{
			{"3:1", "1:0 2:0 3:1"}, {"3:90", "1:0 2:0 3:90"}, {"3:61", "1:0 2:0 3:61"}, {"3:51", "1:0 2:0 3:51"}}},
	}
}

var rowLockTables = []string{
	"CREATE TABLE s(id int PRIMARY KEY, v int)",
	"CREATE TABLE r(id int, v int)",
	"INSERT INTO r VALUES (1,5),(2,5),(3,5)",
}

// rowLockRun is one backend's two sessions over the tables of a scenario.
type rowLockRun struct {
	ctx            context.Context
	b              fixture.Backend
	waiter, holder rowLockSession
}

func rowLockScenario(t *testing.T, tables []string, body func(*testing.T, rowLockRun)) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			waiter, holder := rowLockSessions(t, p, b)
			waiter.exec(t, p.Ctx, tables...)
			body(t, rowLockRun{p.Ctx, b, waiter, holder})
		})
	}
}

type rowLockCase struct {
	undo     rowLockUndo
	begin    []string // Starts the waiter's transaction.
	change   []string
	end      string // Of the holder's transaction.
	query    string
	prepared bool
	passes   bool // The statement does not wait.
	want     rowLockResult
	failure  *fixture.Diagnostic // Instead of rows.
}

// check runs the waiter's statement against the holder's uncommitted change of
// a fresh table, ends the holder, then the waiter.
func (r rowLockRun) check(t *testing.T, c rowLockCase) {
	t.Helper()
	defer func() {
		r.waiter.conn.ExecContext(r.ctx, "ROLLBACK")
		r.holder.conn.ExecContext(r.ctx, "ROLLBACK")
	}()
	r.waiter.exec(t, r.ctx, "TRUNCATE s", "INSERT INTO s VALUES (1,0),(2,0),(3,0)")
	r.waiter.exec(t, r.ctx, c.undo.before...)
	r.waiter.exec(t, r.ctx, c.begin...)
	r.waiter.exec(t, r.ctx, c.undo.waiter...)
	r.holder.exec(t, r.ctx, "BEGIN")
	r.holder.exec(t, r.ctx, c.undo.holder...)
	r.holder.exec(t, r.ctx, c.change...)
	done := r.waiter.start(t, r.ctx, c.query, c.prepared)
	got, waits := rowLockSettle(t, r.ctx, r.b, r.waiter, r.holder, done)
	if waits == c.passes {
		t.Fatalf("waits=%v: rows %q, error %v", waits, got.rows, got.err)
	}
	r.holder.exec(t, r.ctx, c.end)
	if waits {
		got = rowLockFinish(t, done)
	}
	if c.failure != nil {
		if got.err == nil {
			t.Fatalf("rows %q, want error %s", got.rows, c.failure.Code)
		}
		fixture.AssertDiagnostic(t, got.err, c.failure)
		r.waiter.exec(t, r.ctx, "ROLLBACK")
	} else {
		if got.err != nil || got.rows != c.want.rows {
			t.Fatalf("rows %q, error %v, want %q", got.rows, got.err, c.want.rows)
		}
		r.waiter.exec(t, r.ctx, "COMMIT")
	}
	if table := rowLockTable(t, r.ctx, r.waiter); table != c.want.table {
		t.Errorf("table %q, want %q", table, c.want.table)
	}
}

// An undone UPDATE leaves a successor behind the row that never committed.
// Another session changes the row while a statement waits for it.
func TestReferenceRowLockAfterRollback(t *testing.T) {
	begin, deletes := []string{"BEGIN"}, rowLockHolders[0].change
	for _, undo := range rowLockUndos {
		t.Run(undo.name, func(t *testing.T) {
			rowLockScenario(t, rowLockTables, func(t *testing.T, r rowLockRun) {
				for _, change := range rowLockHolders {
					for _, end := range []string{"COMMIT", "ROLLBACK"} {
						for _, w := range rowLockWaiters() {
							c := rowLockCase{undo: undo, begin: begin, change: change.change, end: end, query: w.query, want: w.want[holderRollsBack]}
							c.passes = w.name == "for_key_share" && change.outcome == holderUpdates
							if end == "COMMIT" {
								c.want = w.want[change.outcome]
							}
							if c.want.rows == "" {
								c.failure = rowLockDuplicate()
							}
							name := strings.ToLower(change.name+"_"+end) + "/" + w.name
							t.Run(name, func(t *testing.T) { r.check(t, c) })
							if w.prepared {
								c.prepared = true
								t.Run(name+"_prepared", func(t *testing.T) { r.check(t, c) })
							}
						}
					}
				}
			})
		})
	}

	// The waiter's snapshot is older than the committed DELETE.
	t.Run("repeatable_read", func(t *testing.T) {
		rowLockScenario(t, rowLockTables, func(t *testing.T, r rowLockRun) {
			for _, undo := range rowLockUndos {
				for _, w := range rowLockWaiters() {
					if w.name == "on_conflict" {
						continue
					}
					cause := "delete"
					if strings.HasPrefix(w.name, "for_") {
						cause = "update"
					}
					failure := fixture.ControlsReferenceDiagnostic("40001", "could not serialize access due to concurrent "+cause)
					c := rowLockCase{undo: undo, begin: []string{"BEGIN ISOLATION LEVEL REPEATABLE READ"}, change: deletes, end: "COMMIT",
						query: w.query, failure: &failure, want: rowLockResult{table: "1:0 2:0"}}
					t.Run(undo.name+"/"+w.name, func(t *testing.T) { r.check(t, c) })
				}
			}
		})
	})

	partitions := []string{
		"CREATE TABLE s(id int, v int) PARTITION BY RANGE(id)",
		"CREATE TABLE s1 PARTITION OF s FOR VALUES FROM (0) TO (3)",
		"CREATE TABLE s2 PARTITION OF s FOR VALUES FROM (3) TO (100)",
	}
	const lock = "SELECT id, v FROM s ORDER BY id FOR UPDATE"
	const update = "UPDATE s SET v=v+1 RETURNING id, v"
	for _, c := range []struct {
		name   string
		tables []string
		rowLockCase
	}{
		{"cursor", rowLockTables, rowLockCase{begin: []string{"BEGIN", "DECLARE c CURSOR FOR " + lock}, query: "FETCH ALL FROM c", want: rowLockResult{"1:0 2:0", "1:0 2:0"}}},
		{"partitioned/for_update", partitions, rowLockCase{begin: begin, query: lock, want: rowLockResult{"1:0 2:0", "1:0 2:0"}}},
		{"partitioned/update", partitions, rowLockCase{begin: begin, query: update, want: rowLockResult{"1:1 2:1", "1:1 2:1"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			rowLockScenario(t, c.tables, func(t *testing.T, r rowLockRun) {
				for _, undo := range rowLockUndos {
					c := c.rowLockCase
					c.undo, c.change, c.end = undo, deletes, "COMMIT"
					t.Run(undo.name, func(t *testing.T) { r.check(t, c) })
				}
			})
		})
	}

	// The foreign key action finds the child row that the holder deletes.
	for _, action := range []string{"CASCADE", "SET NULL"} {
		for _, c := range []rowLockCase{
			{query: "DELETE FROM p WHERE id=3 RETURNING id, 0", want: rowLockResult{"3:0", "1:0 2:0"}},
			{query: "UPDATE p SET id=9 WHERE id=3 RETURNING id, 0", want: rowLockResult{"9:0", "1:0 2:0"}},
		} {
			t.Run(strings.ToLower("foreign_key/"+action+"/"+c.query[:6]), func(t *testing.T) {
				rowLockScenario(t, []string{
					"CREATE TABLE p(id int PRIMARY KEY)",
					"INSERT INTO p VALUES (1),(2),(3)",
					"CREATE TABLE s(id int REFERENCES p ON DELETE " + action + " ON UPDATE " + action + ", v int)",
				}, func(t *testing.T, r rowLockRun) {
					c.undo = rowLockUndo{before: []string{"BEGIN", rowLockUndone, "ROLLBACK", "VACUUM s"}}
					c.begin, c.change, c.end = begin, deletes, "COMMIT"
					r.check(t, c)
				})
			})
		}
	}

	// heap_force_freeze makes the undone version a row of its own, and a version
	// that the holder replaces again: neither is the replacement of row 3.
	t.Run("frozen", func(t *testing.T) {
		rowLockScenario(t, []string{"CREATE EXTENSION IF NOT EXISTS pg_surgery", "CREATE TABLE s(id int, v int)"}, func(t *testing.T, r rowLockRun) {
			undone := rowLockUndo{before: []string{
				"DO $$ DECLARE c tid; BEGIN BEGIN UPDATE s SET v=7 WHERE id=3 RETURNING ctid INTO c; RAISE EXCEPTION 'x'; EXCEPTION WHEN raise_exception THEN NULL; END; PERFORM set_config('s.undone', c::text, false); END $$",
				"SELECT heap_force_freeze('s', ARRAY[current_setting('s.undone')::tid])",
			}}
			deletes := []string{"DELETE FROM s WHERE id=3 AND v=0"}
			replaces := []string{"UPDATE s SET v=50 WHERE id=3", "SELECT heap_force_freeze('s', ARRAY(SELECT ctid FROM s WHERE v=50))", "UPDATE s SET v=60 WHERE v=50"}
			for name, c := range map[string]rowLockCase{
				"undone/for_update":   {undo: undone, change: deletes, query: lock, want: rowLockResult{"1:0 2:0 3:7", "1:0 2:0 3:7"}},
				"undone/update":       {undo: undone, change: deletes, query: update, want: rowLockResult{"1:1 2:1 3:8", "1:1 2:1 3:8"}},
				"replaced/for_update": {change: replaces, query: lock, want: rowLockResult{"1:0 2:0 3:60", "1:0 2:0 3:60"}},
				"replaced/update":     {change: replaces, query: update, want: rowLockResult{"1:1 2:1 3:61", "1:1 2:1 3:61"}},
			} {
				c.begin, c.end = begin, "COMMIT"
				t.Run(name, func(t *testing.T) { r.check(t, c) })
			}
		})
	})
}

func rowLockDuplicate() *fixture.Diagnostic {
	d := fixture.ControlsReferenceDiagnostic("23505", "duplicate key value violates unique constraint \"s_pkey\"")
	d.Detail = "Key (id)=(3) already exists."
	d.Schema, d.Table, d.Constraint = "public", "s", "s_pkey"
	return &d
}
