package reference_test

import (
	"fmt"
	"stuntgres/reference/fixture"
	"testing"
)

func TestReferenceRowLockWaitContext(t *testing.T) {
	const (
		selectRow   = "SELECT i FROM public.lw AS target WHERE i=2 FOR UPDATE"
		lockTimer   = "SET lock_timeout='10ms'"
		lockMessage = "canceling statement due to lock timeout"
	)
	p := fixture.NewScenario(t)
	for _, backend := range p.Backends() {
		t.Run(backend.Name, func(t *testing.T) {
			fixture.LockExec(t, p.Ctx, backend.DB, "CREATE TABLE lw(i int PRIMARY KEY, v int)", 0)
			fixture.LockExec(t, p.Ctx, backend.DB, "INSERT INTO lw VALUES (1,10),(2,20)", 2)
			ctid := func(i int) string {
				var tid string
				if err := backend.DB.QueryRowContext(p.Ctx, "SELECT ctid::text FROM lw WHERE i=$1", i).Scan(&tid); err != nil || tid == "" {
					t.Fatalf("row %d ctid %q: %v", i, tid, err)
				}
				return tid
			}
			old := ctid(2)
			fixture.LockExec(t, p.Ctx, backend.DB, "UPDATE lw SET v=21 WHERE i=2", 1)
			neighbor, target := ctid(1), ctid(2)
			if target == old || target == neighbor {
				t.Fatalf("current target ctid %q is not distinct from old %q and neighbor %q", target, old, neighbor)
			}
			// Returning a timed waiter must retire its physical session, not
			// put its armed setting back in the pool for the recovery check.
			backend.DB.SetMaxIdleConns(0)
			for _, route := range []struct {
				name     string
				prepared bool
			}{{"direct", false}, {"prepared", true}} {
				t.Run(route.name, func(t *testing.T) {
					for _, op := range []struct{ name, query, column, verb string }{
						{"select", selectRow, "i", "locking"},
						{"update", "UPDATE public.lw AS target SET v=22 WHERE i=2", "", "updating"},
						{"delete", "DELETE FROM public.lw AS target WHERE i=2", "", "deleting"},
					} {
						for _, timer := range []struct{ name, set, state, message string }{
							{"lock_timeout", lockTimer, "55P03", lockMessage},
							{"statement_timeout", "SET statement_timeout='100ms'", "57014", "canceling statement due to statement timeout"},
						} {
							t.Run(op.name+"/"+timer.name, func(t *testing.T) {
								want := fixture.ControlsReferenceDiagnostic(timer.state, timer.message)
								want.Context = fmt.Sprintf(`while %s tuple %s in relation "lw"`, op.verb, target)
								rowLockWaitConflict(t, p, backend, op.query, op.column, route.prepared, false, timer.set, &want)
								rowLockWaitRetry(t, p, backend, op.query, op.column, route.prepared)
							})
						}
					}
					t.Run("relation", func(t *testing.T) {
						want := fixture.ControlsReferenceDiagnostic("55P03", lockMessage)
						if !route.prepared {
							want.Position = "15"
						}
						rowLockWaitConflict(t, p, backend, "SELECT v FROM lw", "v", route.prepared, true, lockTimer, &want)
					})
					t.Run("nowait", func(t *testing.T) {
						want := fixture.ControlsReferenceDiagnostic("55P03", `could not obtain lock on row in relation "lw"`)
						rowLockWaitConflict(t, p, backend, selectRow+" NOWAIT", "i", route.prepared, false, "", &want)
					})
					t.Run("skip-locked", func(t *testing.T) {
						rowLockWaitConflict(t, p, backend, selectRow+" SKIP LOCKED", "i", route.prepared, false, "", nil)
					})
				})
			}
		})
	}
}

func rowLockWaitConflict(t *testing.T, p *fixture.Pair, backend fixture.Backend, query, column string, prepared, relation bool, timer string, want *fixture.Diagnostic) {
	t.Helper()
	a, b := fixture.LockConnections(t, p.Ctx, backend.DB)
	defer a.Close()
	defer b.Close()
	holder, err := a.BeginTx(p.Ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := holder.Rollback(); err != nil {
			t.Errorf("holder rollback: %v", err)
		}
	}()
	var waiter fixture.Executor = b
	if prepared {
		stmt, err := b.PrepareContext(p.Ctx, query)
		if err != nil {
			t.Fatalf("prepare before taking the lock: %v", err)
		}
		defer stmt.Close()
		waiter = fixture.HeldStatement{Executor: b, Statement: stmt, SQL: query}
	}
	if relation {
		fixture.LockExec(t, p.Ctx, holder, "LOCK TABLE lw IN ACCESS EXCLUSIVE MODE", 0)
	} else {
		fixture.QueryLockRows(t, p, backend, holder, "SELECT i FROM lw WHERE i=2 FOR UPDATE", false, "i", 2)
	}
	if timer != "" {
		fixture.LockExec(t, p.Ctx, b, timer, 0)
	}
	if want == nil {
		fixture.QueryLockRows(t, p, backend, waiter, query, false, column)
		return
	}
	if column != "" {
		out := fixture.RowQuery(p.Ctx, waiter, query, false)
		err = fixture.QueryLockErrorOutcome(t, out, backend.PG, column, nil)
	} else {
		out := fixture.RowExecute(p.Ctx, waiter, query, false)
		if out.Result != nil {
			t.Fatal("timed-out write returned a result")
		}
		err = out.Err
	}
	fixture.AssertDiagnostic(t, err, want)
}

func rowLockWaitRetry(t *testing.T, p *fixture.Pair, backend fixture.Backend, query, column string, prepared bool) {
	t.Helper()
	clean, err := backend.DB.Conn(p.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer clean.Close()
	fixture.RunStep(t, p.Ctx, clean, backend.Recorder, fixture.Select("SELECT i,v FROM lw ORDER BY i", []string{"i", "v"}, []string{"INT4", "INT4"}, [][]any{{int64(1), int64(10)}, {int64(2), int64(21)}}))
	tx, err := clean.BeginTx(p.Ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := tx.Rollback(); err != nil {
			t.Errorf("retry rollback: %v", err)
		}
	}()
	if column != "" {
		fixture.QueryLockRows(t, p, backend, tx, query, prepared, column, 2)
		return
	}
	out := fixture.RowExecute(p.Ctx, tx, query, prepared)
	if out.Err != nil {
		t.Fatal(out.Err)
	}
	fixture.LockAffected(t, out.Result, 1)
}
