package reference_test

import (
	"context"
	"database/sql"
	"strings"
	"stuntgres/reference/fixture"
	"testing"
)

// recordState is what other sessions see of a transaction and of its row.
type recordState struct {
	status  string // pg_xact_status
	visible bool   // in pg_current_snapshot
	value   int    // t.v
	holds   bool   // t.xmax is the XID of the transaction, else 0
}

func recordCheck(t *testing.T, p *fixture.Pair, x fixture.Executor, when, id string, row int, want recordState) {
	t.Helper()
	xmax := "0"
	if want.holds {
		xmax = identityLow(t, id)
	}
	rows, err := x.QueryContext(p.Ctx, `SELECT pg_xact_status($1::xid8), pg_visible_in_snapshot($1::xid8, pg_current_snapshot()),
		$1::xid8 IN (SELECT pg_snapshot_xip(pg_current_snapshot())), v, xmax::text FROM t WHERE id = $2`, id, row)
	if err != nil {
		t.Fatal(when, err)
	}
	defer rows.Close()
	if !rows.Next() {
		t.Fatal(when, "no row", rows.Err())
	}
	var got recordState
	var running bool
	var gotXmax string
	if err := rows.Scan(&got.status, &got.visible, &running, &got.value, &gotXmax); err != nil {
		t.Fatal(when, err)
	}
	got.holds = want.holds
	if got != want || running == want.visible || gotXmax != xmax {
		t.Errorf("%s: transaction %s is %q, visible %v, running %v; row %d is %d with xmax %s; want %+v", when, id, got.status, got.visible, running, row, got.value, gotXmax, want)
	}
}

func recordExec(t *testing.T, ctx context.Context, x fixture.Executor, statements string) {
	t.Helper()
	for _, q := range strings.Split(statements, "; ") {
		if _, err := x.ExecContext(ctx, q); err != nil {
			t.Fatal(q, err)
		}
	}
}

// Ending transactions and VACUUM must not change what other sessions see of
// the updaters and lockers of rows.
func TestReferenceTransactionRecords(t *testing.T) {
	const update, lock = "UPDATE t SET v = v + 1 WHERE id = 1", "SELECT 1 FROM t WHERE id = 1 FOR UPDATE"
	running := recordState{status: "in progress", holds: true}
	cases := []struct {
		name, work, end string
		open, ended     recordState
	}{
		{"updater commits", update, "COMMIT", running, recordState{"committed", true, 1, false}},
		{"updater rolls back", update, "ROLLBACK", running, recordState{"aborted", true, 0, true}},
		{"locker commits", lock, "COMMIT", running, recordState{"committed", true, 0, true}},
		{"locker rolls back", lock, "ROLLBACK", running, recordState{"aborted", true, 0, true}},
		{"key share locker commits", "SELECT 1 FROM t WHERE id = 1 FOR KEY SHARE", "COMMIT", running, recordState{"committed", true, 0, true}},
		{"locker updates", lock + "; " + update, "COMMIT", running, recordState{"committed", true, 1, true}},
		{"deleter rolls back", "DELETE FROM t WHERE id = 1", "ROLLBACK", running, recordState{"aborted", true, 0, true}},
	}
	identityScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, a, observer *sql.Conn) {
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				recordExec(t, p.Ctx, observer, "DROP TABLE IF EXISTS t; CREATE TABLE t (id int PRIMARY KEY, v int) WITH (autovacuum_enabled = false); INSERT INTO t VALUES (1, 0), (2, 0)")
				recordExec(t, p.Ctx, a, "BEGIN")
				id := identityID(t, p, a)
				recordExec(t, p.Ctx, a, c.work)
				// The snapshot lists a running XID once a later one has ended.
				identityID(t, p, observer)
				recordCheck(t, p, observer, "running", id, 1, c.open)
				recordExec(t, p.Ctx, observer, "VACUUM t")
				recordCheck(t, p, observer, "running, after VACUUM", id, 1, c.open)
				recordExec(t, p.Ctx, a, c.end)
				recordCheck(t, p, observer, "ended", id, 1, c.ended)
				recordExec(t, p.Ctx, observer, "VACUUM t")
				recordCheck(t, p, observer, "ended, after VACUUM", id, 1, c.ended)
				recordExec(t, p.Ctx, observer, "UPDATE t SET v = v + 1 WHERE id = 2; VACUUM t")
				recordCheck(t, p, observer, "after another update and VACUUM", id, 1, c.ended)
			})
		}
	})
}

// A snapshot from before an update keeps the old version and its xmax through
// the end of the updater and VACUUM.
func TestReferenceTransactionRecordsOldSnapshot(t *testing.T) {
	identityScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, a, observer *sql.Conn) {
		recordExec(t, p.Ctx, a, "CREATE TABLE t (id int PRIMARY KEY, v int) WITH (autovacuum_enabled = false); INSERT INTO t VALUES (1, 0)")
		recordExec(t, p.Ctx, observer, "BEGIN ISOLATION LEVEL REPEATABLE READ; SELECT 1 FROM t")
		recordExec(t, p.Ctx, a, "BEGIN")
		id := identityID(t, p, a)
		recordExec(t, p.Ctx, a, "UPDATE t SET v = v + 1; COMMIT")
		read := func(when string) {
			t.Helper()
			var status, xmax string
			var visible bool
			var value int
			if err := observer.QueryRowContext(p.Ctx, "SELECT pg_xact_status($1::xid8), pg_visible_in_snapshot($1::xid8, pg_current_snapshot()), v, xmax::text FROM t", id).Scan(&status, &visible, &value, &xmax); err != nil {
				t.Fatal(when, err)
			}
			if status != "committed" || visible || value != 0 || xmax != identityLow(t, id) {
				t.Errorf("%s: transaction %s is %q, visible %v; row is %d with xmax %s", when, id, status, visible, value, xmax)
			}
		}
		read("committed")
		recordExec(t, p.Ctx, a, "VACUUM t")
		read("after VACUUM")
		recordExec(t, p.Ctx, a, "UPDATE t SET v = v + 1; VACUUM t")
		read("after another update and VACUUM")
		recordExec(t, p.Ctx, observer, "COMMIT")
		recordExec(t, p.Ctx, a, "VACUUM t")
		recordCheck(t, p, observer, "after the snapshot", id, 1, recordState{"committed", true, 2, false})
	})
}
