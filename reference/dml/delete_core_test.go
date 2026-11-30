package reference_test

import (
	"context"
	"errors"
	"runtime"
	"stuntgres"
	"stuntgres/reference/fixture"
	"testing"
	"time"
)

func TestReferenceDeleteCoreSelection(t *testing.T) {
	for _, tc := range []struct {
		name, query string
		prepared    bool
	}{
		{"direct", "DELETE FROM t WHERE v=10", false},
		{"as_alias", "DELETE FROM t AS d WHERE d.v=10", false},
		{"bare_alias", "DELETE FROM t d WHERE d.v=10", false},
		{"prepared", "DELETE FROM t AS d WHERE d.v=$1", true},
		{"qualified_quoted_alias", `/*é*/ DELETE FROM public.t AS "d" WHERE "d"."v"=10`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := fixture.NewScenario(t)
			// Each backend owns its entire scenario. A native Fatal must not
			// prevent the PostgreSQL scenario from executing independently.
			for _, backend := range p.Backends() {
				t.Run(backend.Name, func(t *testing.T) {
					run := func(s fixture.Step) {
						t.Helper()
						fixture.RunStep(t, p.Ctx, backend.DB, backend.Recorder, s)
					}
					run(fixture.Exec("CREATE TABLE t(id INT NOT NULL,v INT,f BOOL)", 0))
					run(fixture.Exec("INSERT INTO t VALUES(1,10,TRUE),(2,NULL,NULL),(3,20,FALSE),(4,10,TRUE),(4,10,TRUE)", 5))
					if tc.prepared {
						// Retain one real statement across executions: parameters
						// and row selection must be fresh, not prepare-time state.
						stmt, err := backend.DB.PrepareContext(p.Ctx, tc.query)
						if err != nil {
							t.Fatal(err)
						}
						defer stmt.Close()
						for _, call := range []struct {
							arg  any
							want int64
						}{{10, 3}, {10, 0}, {nil, 0}} {
							result, err := stmt.ExecContext(p.Ctx, call.arg)
							if err != nil {
								t.Fatal(err)
							}
							if _, err := result.LastInsertId(); err == nil {
								t.Fatal("DELETE invented LastInsertId")
							}
							if got, err := result.RowsAffected(); err != nil || got != call.want {
								t.Fatalf("RowsAffected got %d, %v; want %d", got, err, call.want)
							}
						}
					} else {
						for _, count := range []int64{3, 0} {
							result, err := backend.DB.ExecContext(p.Ctx, tc.query)
							if err != nil {
								t.Fatal(err)
							}
							fixture.LockAffected(t, result, count)
							if _, err := result.LastInsertId(); err == nil {
								t.Fatal("DELETE invented LastInsertId")
							}
						}
					}
					run(fixture.Select("SELECT id,v,f FROM t ORDER BY id", []string{"id", "v", "f"}, []string{"INT4", "INT4", "BOOL"}, [][]any{{int64(2), nil, nil}, {int64(3), int64(20), false}}))
					run(fixture.Exec("DELETE FROM t WHERE FALSE", 0))
					run(fixture.Exec("DELETE FROM t WHERE NULL", 0))
					run(fixture.Select("SELECT id,v,f FROM t ORDER BY id", []string{"id", "v", "f"}, []string{"INT4", "INT4", "BOOL"}, [][]any{{int64(2), nil, nil}, {int64(3), int64(20), false}}))
					run(fixture.Exec("DELETE FROM t", 2))
					run(fixture.Select("SELECT id,v,f FROM t ORDER BY id", []string{"id", "v", "f"}, []string{"INT4", "INT4", "BOOL"}, nil))
					run(fixture.Exec("DELETE FROM t", 0))
				})
			}
		})
	}
}

func TestReferenceDeleteCoreCancellation(t *testing.T) {
	t.Run("native_context_boundary", func(t *testing.T) {
		p := fixture.NewScenario(t)
		a, b := fixture.LockConnections(t, p.Ctx, p.Memory)
		fixture.LockExec(t, p.Ctx, a, "CREATE TABLE t(id INT)", 0)
		fixture.LockExec(t, p.Ctx, a, "INSERT INTO t VALUES(1),(2)", 2)
		ctx, cancel := context.WithCancel(p.Ctx)
		cancel()
		result, err := b.ExecContext(ctx, "DELETE FROM t")
		if result != nil || !errors.Is(err, context.Canceled) {
			t.Fatal(result, err)
		}
		fixture.DeleteReferenceRows(t, p, b, p.MemoryRecord, 1, 2)
		holder, err := a.BeginTx(p.Ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { holder.Rollback() })
		fixture.LockExec(t, p.Ctx, holder, "DELETE FROM t WHERE id=2", 1)
		waiter, err := b.BeginTx(p.Ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { waiter.Rollback() })
		fixture.LockExec(t, p.Ctx, waiter, "INSERT INTO t VALUES(7)", 1)
		// id1 is encountered before held id2. A deadline terminates the real
		// operation, without sleep or an unobservable queue-state claim.
		ctx, cancel = context.WithTimeout(p.Ctx, 150*time.Millisecond)
		defer cancel()
		result, err = waiter.ExecContext(ctx, "DELETE FROM t")
		if result != nil || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(result, err)
		}
		var native *stuntgres.Error
		if errors.As(err, &native) {
			t.Fatal("context acquired SQLSTATE", err)
		}
		_, err = waiter.ExecContext(p.Ctx, "SELECT id FROM t")
		fixture.WaitsDiagnostic(t, err, "25P02", "current transaction is aborted, commands ignored until end of transaction block")
		if err = waiter.Rollback(); err != nil {
			t.Fatal(err)
		}
		if err = holder.Rollback(); err != nil {
			t.Fatal(err)
		}
		fixture.DeleteReferenceRows(t, p, b, p.MemoryRecord, 1, 2)
		fixture.LockExec(t, p.Ctx, b, "DELETE FROM t WHERE id=1", 1)
		fixture.DeleteReferenceRows(t, p, b, p.MemoryRecord, 2)
	})
	if *fixture.Mode {
		t.Run("postgres_cancel_backend", func(t *testing.T) {
			p := fixture.NewScenario(t)
			a, b := fixture.LockConnections(t, p.Ctx, p.Postgres)
			fixture.LockExec(t, p.Ctx, a, "CREATE TABLE t(id INT)", 0)
			fixture.LockExec(t, p.Ctx, a, "INSERT INTO t VALUES(1),(2)", 2)
			ap, bp := fixture.LockPID(t, p.Ctx, a), fixture.LockPID(t, p.Ctx, b)
			tuple := fixture.RowLockCTID(t, p.Ctx, a, "SELECT ctid::text FROM t WHERE id=2")
			holder, err := a.BeginTx(p.Ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { holder.Rollback() })
			fixture.LockExec(t, p.Ctx, holder, "DELETE FROM t WHERE id=2", 1)
			waiter, err := b.BeginTx(p.Ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { waiter.Rollback() })
			fixture.LockExec(t, p.Ctx, waiter, "INSERT INTO t VALUES(7)", 1)
			await := fixture.LockOperation(t, p.Ctx, func(ctx context.Context) fixture.RelationOutcome {
				result, err := waiter.ExecContext(ctx, "DELETE FROM t")
				return fixture.RelationOutcome{Result: result, Err: err}
			})
			deleteReferenceWaitRow(t, p.Ctx, bp, ap)
			var canceled bool
			if err = fixture.Admin.QueryRowContext(p.Ctx, "SELECT pg_cancel_backend($1)", bp).Scan(&canceled); err != nil || !canceled {
				t.Fatal(canceled, err)
			}
			o := await()
			if o.Result != nil {
				t.Fatal("canceled DELETE returned result")
			}
			fixture.AssertDiagnostic(t, o.Err, &fixture.Diagnostic{
				Severity: "ERROR", SeverityUnlocalized: "ERROR",
				Code: "57014", Message: "canceling statement due to user request",
				Context: "while deleting tuple " + tuple + ` in relation "t"`,
			})
			_, err = waiter.ExecContext(p.Ctx, "SELECT id FROM t")
			fixture.WaitsDiagnostic(t, err, "25P02", "current transaction is aborted, commands ignored until end of transaction block")
			if err = waiter.Rollback(); err != nil {
				t.Fatal(err)
			}
			if err = holder.Rollback(); err != nil {
				t.Fatal(err)
			}
			fixture.DeleteReferenceRows(t, p, b, p.PostgresRecord, 1, 2)
			fixture.LockExec(t, p.Ctx, b, "DELETE FROM t WHERE id=1", 1)
			fixture.DeleteReferenceRows(t, p, b, p.PostgresRecord, 2)
		})
	}
	for _, tc := range []struct{ setting, timer, code, message string }{
		{"lock_timeout", "10ms", "55P03", "canceling statement due to lock timeout"},
		{"statement_timeout", "100ms", "57014", "canceling statement due to statement timeout"},
	} {
		t.Run(tc.setting, func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, backend := range p.Backends() {
				t.Run(backend.Name, func(t *testing.T) {
					a, b := fixture.LockConnections(t, p.Ctx, backend.DB)
					fixture.LockExec(t, p.Ctx, a, "CREATE TABLE t(id INT)", 0)
					fixture.LockExec(t, p.Ctx, a, "INSERT INTO t VALUES(1),(2)", 2)
					tuple := fixture.RowLockCTID(t, p.Ctx, a, "SELECT ctid::text FROM t WHERE id=2")
					timer := tc.timer
					var ap, bp int
					if backend.PG {
						ap, bp = fixture.LockPID(t, p.Ctx, a), fixture.LockPID(t, p.Ctx, b)
						timer = "300ms" // Leave room to inspect the live PostgreSQL wait.
					}
					stmt, err := b.PrepareContext(p.Ctx, "DELETE FROM t")
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { stmt.Close() })
					holder, err := a.BeginTx(p.Ctx, nil)
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { holder.Rollback() })
					fixture.LockExec(t, p.Ctx, holder, "DELETE FROM t WHERE id=2", 1)
					backend.DB.SetMaxIdleConns(0)
					fixture.LockExec(t, p.Ctx, b, "SET "+tc.setting+"='"+timer+"'", 0)
					execute := func(ctx context.Context) fixture.RelationOutcome {
						result, err := stmt.ExecContext(ctx)
						return fixture.RelationOutcome{Result: result, Err: err}
					}
					var o fixture.RelationOutcome
					if backend.PG {
						await := fixture.LockOperation(t, p.Ctx, execute)
						deleteReferenceWaitRow(t, p.Ctx, bp, ap)
						o = await()
					} else {
						o = execute(p.Ctx)
					}
					if o.Result != nil {
						t.Fatal("timeout returned result")
					}
					want := fixture.ControlsReferenceDiagnostic(tc.code, tc.message)
					want.Context = "while deleting tuple " + tuple + ` in relation "t"`
					fixture.AssertDiagnostic(t, o.Err, &want)
					if err = stmt.Close(); err != nil {
						t.Fatal(err)
					}
					if err = b.Close(); err != nil {
						t.Fatal(err)
					}
					if err = holder.Rollback(); err != nil {
						t.Fatal(err)
					}
					fixture.DeleteReferenceRows(t, p, a, backend.Recorder, 1, 2)
					fixture.LockExec(t, p.Ctx, a, "DELETE FROM t", 2)
				})
			}
		})
	}
}

// Row mutations wait on the holder transaction ID (not a relation AX lock).
// Both the ungranted lock and exact blocker are independently observed.
func deleteReferenceWaitRow(t *testing.T, ctx context.Context, waiter, holder int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, fixture.Liveness)
	defer cancel()
	for {
		var waiting bool
		err := fixture.Admin.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pg_locks WHERE pid=$1 AND locktype='transactionid' AND NOT granted) AND $2=ANY(pg_blocking_pids($1))`, waiter, holder).Scan(&waiting)
		if err != nil {
			t.Fatal(err)
		}
		if waiting {
			return
		}
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		runtime.Gosched()
	}
}
