package reference_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"testing"

	"stuntgres/reference/fixture"
)

// A foreign provider that panics in any callback of a statement or transaction
// is called no second time but for one rollback, and nothing local is stored.
// A panicking Go callback has no PostgreSQL counterpart.
func TestReferenceStatementPanicForeign(t *testing.T) {
	const insert = "WITH i AS (INSERT INTO panic_local VALUES(1) RETURNING a) INSERT INTO fdw_data SELECT a+10,'x',true FROM i"
	const keep = "INSERT INTO panic_local VALUES(5)"
	for _, test := range []struct {
		name, at string
		before   []string
		query    string // Empty: sql.Tx.Commit after insert.
		recover  []string
		kept     string
		remote   int // Rows that the provider committed.
		commits  int
		when     bool // The WHEN of a statement trigger must not run.
	}{
		{name: "scan", at: "IterateForeignScan", query: "INSERT INTO panic_local SELECT id FROM fdw_data"},
		{name: "scan_transaction", at: "IterateForeignScan", before: []string{"BEGIN", keep}, query: "INSERT INTO panic_local SELECT id FROM fdw_data", recover: []string{"COMMIT"}},
		{name: "insert", at: "ExecForeignInsert", query: insert},
		{name: "insert_trigger_when", at: "ExecForeignInsert", query: insert, when: true},
		{name: "insert_end", at: "EndForeignModify", query: insert},
		{name: "insert_savepoint", at: "ExecForeignInsert", before: []string{"BEGIN", keep, "SAVEPOINT s"}, query: insert, recover: []string{"ROLLBACK TO s", "COMMIT"}, kept: "5", commits: 1},
		{name: "statement_end", at: "EndStatement", query: insert},
		{name: "statement_end_transaction", at: "EndStatement", before: []string{"BEGIN", keep}, query: insert, recover: []string{"COMMIT"}},
		{name: "commit_autocommit", at: "AfterCommit", query: insert, remote: 1, commits: 1},
		{name: "commit", at: "AfterCommit", before: []string{"BEGIN", keep, insert}, query: "COMMIT", remote: 1, commits: 1},
		{name: "commit_tx", at: "AfterCommit", remote: 1, commits: 1},
		{name: "rollback", at: "Rollback", before: []string{"BEGIN", keep, insert}, query: "ROLLBACK"},
		{name: "savepoint", at: "Savepoint", before: []string{"BEGIN", keep, insert}, query: "SAVEPOINT s", recover: []string{"COMMIT"}},
		{name: "rollback_to", at: "RollbackTo", before: []string{"BEGIN", keep, "SAVEPOINT s", insert}, query: "ROLLBACK TO s", recover: []string{"ROLLBACK"}},
		{name: "release", at: "Release", before: []string{"BEGIN", keep, "SAVEPOINT s", insert}, query: "RELEASE s", recover: []string{"ROLLBACK"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			fdwWriteScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, observer *sql.Conn, reader *fdwSQLReader, run func(fixture.Step)) {
				if b.PG {
					return
				}
				fdwLive(t, p, b, reader, run)
				run(fixture.Exec("CREATE TABLE panic_local(a integer)", 0))
				c, err := fixture.CopyScenarioPool(t, p, false, "", "").Conn(p.Ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer c.Close()
				exec := func(queries ...string) {
					t.Helper()
					for _, query := range queries {
						if _, err := c.ExecContext(p.Ctx, query); err != nil {
							t.Fatalf("%s: %v", query, err)
						}
					}
				}
				pid := fixture.LockPID(t, p.Ctx, c)
				w := reader.writer
				rollbacks, commits, transactions := w.rollbacks, w.commits, w.transactions
				if test.when {
					exec("CREATE SEQUENCE panic_when", "CREATE FUNCTION panic_none() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NULL; END'",
						"CREATE TRIGGER panic_when AFTER INSERT ON fdw_data FOR EACH STATEMENT WHEN (nextval('panic_when')>0) EXECUTE FUNCTION panic_none()")
				}
				exec(test.before...)
				marker := &struct{ name string }{test.name}
				calls := 0
				hook := func(call string) {
					if call == test.at {
						calls++
						if calls == 1 {
							panic(marker)
						}
					}
				}
				hookContext := func(ctx context.Context, call string) error { hook(call); return ctx.Err() }
				reader.hook, w.writeHook, w.markHook = hookContext, hookContext, hook
				var value any
				func() {
					defer func() { value = recover() }()
					if test.query != "" {
						_, err = c.ExecContext(p.Ctx, test.query)
						return
					}
					// database/sql keeps the connection of a sql.Tx whose Commit panics.
					err = c.Raw(func(raw any) (err error) {
						defer func() { value = recover() }()
						tx, err := raw.(driver.ConnBeginTx).BeginTx(p.Ctx, driver.TxOptions{})
						if err != nil {
							return err
						}
						if _, err = raw.(driver.ExecerContext).ExecContext(p.Ctx, insert, nil); err != nil {
							return err
						}
						return tx.Commit()
					})
					if value != nil {
						panic(value)
					}
				}()
				reader.hook, w.writeHook, w.markHook = nil, nil, nil
				if value != marker || calls != 1 {
					t.Fatalf("panic = %v, error = %v, calls %d", value, err, calls)
				}
				if test.recover != nil {
					_, err := c.ExecContext(p.Ctx, "SELECT 1")
					fixture.State(t, err, "25P02")
					exec(test.recover...)
				}
				if test.when {
					var evaluated bool
					if err := observer.QueryRowContext(p.Ctx, "SELECT is_called FROM panic_when").Scan(&evaluated); err != nil || evaluated {
						t.Fatalf("WHEN evaluated %v, %v", evaluated, err)
					}
				}
				if w.commits-commits != test.commits || w.rollbacks-rollbacks != 1-test.commits || w.transactions != transactions+1 {
					t.Fatalf("commits %d, rollbacks %d, transactions %d", w.commits-commits, w.rollbacks-rollbacks, w.transactions-transactions)
				}
				ctx, cancel := context.WithTimeout(p.Ctx, fixture.Liveness)
				defer cancel()
				var locks int
				if err := observer.QueryRowContext(ctx, "SELECT count(*) FROM pg_locks WHERE pid=$1", pid).Scan(&locks); err != nil || locks != 0 {
					t.Fatalf("locks %d, %v", locks, err)
				}
				for _, session := range []*sql.Conn{c, observer} {
					var got string
					if err := session.QueryRowContext(ctx, "SELECT (SELECT coalesce(string_agg(a::text,',' ORDER BY a),'') FROM panic_local)||'/'||(SELECT count(*) FROM fdw_data WHERE id>3)").Scan(&got); err != nil {
						t.Fatal(err)
					}
					if want := fmt.Sprintf("%s/%d", test.kept, test.remote); got != want {
						t.Fatalf("stored %s, want %s", got, want)
					}
				}
				if _, err := observer.ExecContext(ctx, "ALTER TABLE panic_local ADD b integer"); err != nil {
					t.Fatal(err)
				}
				exec("INSERT INTO panic_local VALUES(2)", "INSERT INTO fdw_data VALUES(9,'nine',true)")
			})
		})
	}
}
