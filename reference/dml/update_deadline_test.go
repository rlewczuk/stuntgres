package reference_test

import (
	"context"
	"database/sql"
	"stuntgres/reference/fixture"
	"testing"
	"testing/synctest"
)

func TestReferenceUpdateCoreRowSQLDeadlines(t *testing.T) {
	for _, setting := range []struct{ name, timer, code, message string }{
		{"lock_timeout", "10ms", "55P03", "canceling statement due to lock timeout"},
		{"statement_timeout", "100ms", "57014", "canceling statement due to statement timeout"},
	} {
		for _, prepared := range []bool{false, true} {
			t.Run(setting.name+map[bool]string{false: "/direct", true: "/prepared"}[prepared], func(t *testing.T) {
				run := func(t *testing.T, baseCtx context.Context, backend fixture.Backend) {
					ctx, cancel := context.WithTimeout(baseCtx, fixture.Liveness)
					defer cancel()
					a, b := fixture.LockConnections(t, ctx, backend.DB)
					fixture.LockExec(t, ctx, a, "CREATE TABLE t(v INT)", 0)
					fixture.LockExec(t, ctx, a, "INSERT INTO t VALUES(1)", 1)
					tuple := fixture.RowLockCTID(t, ctx, a, "SELECT ctid::text FROM t")
					timer := setting.timer
					var ap, bp int
					if backend.PG {
						ap, bp = fixture.LockPID(t, ctx, a), fixture.LockPID(t, ctx, b)
						timer = "750ms" // Leave room to inspect the live PostgreSQL wait.
					}
					q := "UPDATE t SET v=3"
					var stmt *sql.Stmt
					var err error
					if prepared {
						stmt, err = b.PrepareContext(ctx, q)
						if err != nil {
							t.Fatal(err)
						}
						t.Cleanup(func() { stmt.Close() })
					}
					tx, err := a.BeginTx(ctx, nil)
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { tx.Rollback() })
					fixture.LockExec(t, ctx, tx, "UPDATE t SET v=2", 1)
					fixture.LockExec(t, ctx, b, "BEGIN", 0)
					fixture.LockExec(t, ctx, b, "SET LOCAL "+setting.name+"='"+timer+"'", 0)
					execute := func(ctx context.Context) fixture.RelationOutcome {
						var o fixture.RelationOutcome
						if stmt != nil {
							o.Result, o.Err = stmt.ExecContext(ctx)
						} else {
							o.Result, o.Err = b.ExecContext(ctx, q)
						}
						return o
					}
					var o fixture.RelationOutcome
					if backend.PG {
						await := fixture.LockOperation(t, ctx, execute)
						deleteReferenceWaitRow(t, ctx, bp, ap)
						o = await()
					} else {
						o = execute(ctx)
					}
					if o.Result != nil {
						t.Fatal("timeout exposed a successful result")
					}
					want := fixture.ControlsReferenceDiagnostic(setting.code, setting.message)
					want.Context = "while updating tuple " + tuple + ` in relation "t"`
					fixture.AssertDiagnostic(t, o.Err, &want)
					// The failed-block probe tests the same transaction; no unrelated
					// work is run on the timer owner.
					_, err = b.ExecContext(ctx, "UPDATE t SET v=4")
					aborted := fixture.TransactionAborted()
					fixture.AssertDiagnostic(t, err, &aborted)
					fixture.LockExec(t, ctx, b, "ROLLBACK", 0)
					if err = tx.Rollback(); err != nil {
						t.Fatal(err)
					}
					var old int64
					if err = b.QueryRowContext(ctx, "SELECT v FROM t").Scan(&old); err != nil || old != 1 {
						t.Fatal("timeout partial effects", old, err)
					}
					fixture.LockExec(t, ctx, b, "UPDATE t SET v=5", 1)
					var current int64
					if err = b.QueryRowContext(ctx, "SELECT v FROM t").Scan(&current); err != nil || current != 5 {
						t.Fatal("row not reacquired", current, err)
					}
				}
				t.Run("memory", func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						p := fixture.NewFixture(t, false, true)
						run(t, p.Ctx, fixture.Backend{Name: "memory", DB: p.Memory, Recorder: p.MemoryRecord, PG: false})
					})
				})
				if *fixture.Mode {
					t.Run("postgres", func(t *testing.T) {
						p := fixture.NewScenario(t)
						run(t, p.Ctx, fixture.Backend{Name: "postgres", DB: p.Postgres, Recorder: p.PostgresRecord, PG: true})
					})
				}
			})
		}
	}
}
