package reference_test

import (
	"context"
	"fmt"
	"runtime"
	"testing"
	"time"

	"stuntgres/reference/fixture"
)

func TestReferenceTemporalForeignKeyConcurrency(t *testing.T) {
	type opMode struct {
		name  string
		query string
	}
	parentOps := []opMode{
		{name: "delete", query: "DELETE FROM p WHERE id=1 AND valid_at='[1,3)'"},
		{name: "shrink", query: "UPDATE p SET valid_at='[1,2)' WHERE id=1 AND valid_at='[1,3)'"},
	}

	for _, childFirst := range []bool{false, true} {
		for _, op := range parentOps {
			for _, commit := range []bool{false, true} {
				name := fmt.Sprintf("child-first=%t/%s/commit=%t", childFirst, op.name, commit)
				t.Run(name, func(t *testing.T) {
					temporalFKScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
						run(fixture.Exec("CREATE TABLE p(id INT, valid_at int4range, note TEXT, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))
						run(fixture.Exec("CREATE TABLE c(id INT, valid_at int4range, CONSTRAINT c_fk FOREIGN KEY(id, PERIOD valid_at) REFERENCES p(id, PERIOD valid_at))", 0))
						run(fixture.Exec("INSERT INTO p VALUES(1,'[1,3)','a'),(1,'[3,5)','b'),(1,'[5,7)','c'),(2,'[1,3)','d')", 4))

						a, z := fixture.LockConnections(t, p.Ctx, b.DB)
						holderPID, waiterPID := 0, 0
						if b.PG {
							holderPID = fixture.LockPID(t, p.Ctx, a)
							waiterPID = fixture.LockPID(t, p.Ctx, z)
						}
						holder, err := a.BeginTx(p.Ctx, nil)
						if err != nil {
							t.Fatal(err)
						}
						defer holder.Rollback()
						waiter, err := z.BeginTx(p.Ctx, nil)
						if err != nil {
							t.Fatal(err)
						}
						defer waiter.Rollback()

						childQ := "INSERT INTO c VALUES(1,'[2,4)')"
						holdQ, waitQ := op.query, childQ
						if childFirst {
							holdQ, waitQ = childQ, op.query
						}
						fixture.RowAffected(t, p.Ctx, holder, holdQ, false, 1)
						if childFirst {
							// Non-key UPDATE on the key-share locked parent row does not block.
							run(fixture.Exec("UPDATE p SET note='compatible' WHERE id=1 AND valid_at='[1,3)'", 1))
						}

						started := make(chan struct{})
						join := fixture.LockOperation(t, p.Ctx, func(ctx context.Context) fixture.RelationOutcome {
							close(started)
							err := fixture.TransactionConstraintExec(t, ctx, waiter, waitQ, false)
							return fixture.RelationOutcome{Err: err}
						})
						<-started
						if b.PG {
							ctx, cancel := context.WithTimeout(p.Ctx, fixture.Liveness)
							for {
								var blocked bool
								err := fixture.Admin.QueryRowContext(ctx, "SELECT $2 = ANY(pg_blocking_pids($1))", waiterPID, holderPID).Scan(&blocked)
								if err != nil {
									cancel()
									t.Fatal(err)
								}
								if blocked {
									break
								}
								runtime.Gosched()
							}
							cancel()
						}

						// Non-blocking unrelated mutations succeed while holder holds locks.
						run(fixture.Exec("DELETE FROM p WHERE id=1 AND valid_at='[5,7)'", 1))
						run(fixture.Exec("DELETE FROM p WHERE id=2 AND valid_at='[1,3)'", 1))

						if commit {
							err = holder.Commit()
						} else {
							err = holder.Rollback()
						}
						if err != nil {
							t.Fatal(err)
						}
						o := join()
						if commit {
							want := fixture.ForeignKeyChild("c", "c_fk", `Key (id, valid_at)=(1, [2,4)) is not present in table "p".`)
							if childFirst {
								want = fixture.ForeignKeyParent("p", "c", "c_fk", `Key (id, valid_at)=(1, [1,3)) is still referenced from table "c".`)
							}
							fixture.AssertDiagnostic(t, o.Err, &want)
							_, err = waiter.ExecContext(p.Ctx, "SELECT 1")
							aborted := fixture.TransactionAborted()
							fixture.AssertDiagnostic(t, err, &aborted)
							if err = waiter.Rollback(); err != nil {
								t.Fatal(err)
							}
						} else {
							if o.Err != nil {
								t.Fatal(o.Err)
							}
							if err = waiter.Commit(); err != nil {
								t.Fatal(err)
							}
						}

						if childFirst == commit {
							// Child survived; parent [1,3) and [3,5) remain intact.
							run(fixture.Select("SELECT id, valid_at FROM c", []string{"id", "valid_at"}, []string{"INT4", "INT4RANGE"},
								[][]any{{int64(1), "[2,4)"}}))
							run(fixture.Select("SELECT id, valid_at FROM p ORDER BY lower(valid_at), upper(valid_at)", []string{"id", "valid_at"}, []string{"INT4", "INT4RANGE"},
								[][]any{{int64(1), "[1,3)"}, {int64(1), "[3,5)"}}))
						} else {
							// Parent delete/shrink won; child absent.
							run(fixture.Select("SELECT id, valid_at FROM c", []string{"id", "valid_at"}, []string{"INT4", "INT4RANGE"}, nil))
							wantParent := [][]any{{int64(1), "[3,5)"}}
							if op.name == "shrink" {
								wantParent = [][]any{{int64(1), "[1,2)"}, {int64(1), "[3,5)"}}
							}
							run(fixture.Select("SELECT id, valid_at FROM p ORDER BY lower(valid_at), upper(valid_at)", []string{"id", "valid_at"}, []string{"INT4", "INT4RANGE"}, wantParent))
						}
					})
				})
			}
		}
	}

	t.Run("cancellation", func(t *testing.T) {
		temporalFKScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
			run(fixture.Exec("CREATE TABLE p(id INT, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))
			run(fixture.Exec("CREATE TABLE c(id INT, valid_at int4range, CONSTRAINT c_fk FOREIGN KEY(id, PERIOD valid_at) REFERENCES p(id, PERIOD valid_at))", 0))
			run(fixture.Exec("INSERT INTO p VALUES(1,'[1,3)'),(1,'[3,5)')", 2))

			a, z := fixture.LockConnections(t, p.Ctx, b.DB)
			holder, err := a.BeginTx(p.Ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer holder.Rollback()
			fixture.RowAffected(t, p.Ctx, holder, "DELETE FROM p WHERE id=1 AND valid_at='[1,3)'", false, 1)

			ctx, cancel := context.WithTimeout(p.Ctx, 100*time.Millisecond)
			defer cancel()
			_, err = z.ExecContext(ctx, "INSERT INTO c VALUES(1,'[2,4)')")
			if err == nil {
				t.Fatal("blocked temporal FK insert survived its cancellation")
			}
			if ctx.Err() != context.DeadlineExceeded {
				t.Fatal("operation failed before cancellation", err, ctx.Err())
			}
			if err := holder.Rollback(); err != nil {
				t.Fatal(err)
			}
			run(fixture.Select("SELECT id, valid_at FROM c", []string{"id", "valid_at"}, []string{"INT4", "INT4RANGE"}, nil))
			run(fixture.Exec("INSERT INTO c VALUES(1,'[2,4)')", 1))
			run(fixture.Select("SELECT id, valid_at FROM c", []string{"id", "valid_at"}, []string{"INT4", "INT4RANGE"},
				[][]any{{int64(1), "[2,4)"}}))
		})
	})
}
