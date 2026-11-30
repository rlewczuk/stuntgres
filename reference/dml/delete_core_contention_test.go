//go:build reference

package reference_test

import (
	"context"
	"database/sql"
	"fmt"
	"stuntgres/reference/fixture"
	"testing"
)

func TestReferenceDeleteCoreContention(t *testing.T) {
	for _, commit := range []bool{false, true} {
		for _, prepared := range []bool{false, true} {
			t.Run(fmt.Sprintf("same_row/commit=%t/prepared=%t", commit, prepared), func(t *testing.T) {
				p := fixture.NewPair(t)
				for i, db := range []*sql.DB{p.Memory, p.Postgres} {
					t.Run([]string{"native", "postgres"}[i], func(t *testing.T) {
						r := []*fixture.Recorder{p.MemoryRecord, p.PostgresRecord}[i]
						a, b := fixture.LockConnections(t, p.Ctx, db)
						fixture.LockExec(t, p.Ctx, a, "CREATE TABLE t(id INT)", 0)
						fixture.LockExec(t, p.Ctx, a, "INSERT INTO t VALUES(1),(2)", 2)
						var stmt *sql.Stmt
						if prepared {
							var err error
							stmt, err = b.PrepareContext(p.Ctx, "DELETE FROM t WHERE id=$1")
							if err != nil {
								t.Fatal(err)
							}
							t.Cleanup(func() { stmt.Close() })
						}
						ap, bp := 0, 0
						if i == 1 {
							ap = fixture.LockPID(t, p.Ctx, a)
							bp = fixture.LockPID(t, p.Ctx, b)
						}
						holder, err := a.BeginTx(p.Ctx, nil)
						if err != nil {
							t.Fatal(err)
						}
						t.Cleanup(func() { holder.Rollback() })
						fixture.LockExec(t, p.Ctx, holder, "DELETE FROM t WHERE id=1", 1)
						// These commands synchronously finish before the holder ends: row2
						// and ordinary SELECT are independent of its row1 hold.
						fixture.LockExec(t, p.Ctx, b, "DELETE FROM t WHERE id=2", 1)
						fixture.DeleteReferenceRows(t, p, b, r, 1)
						await := fixture.LockOperation(t, p.Ctx, func(ctx context.Context) fixture.RelationOutcome {
							if stmt != nil {
								result, err := stmt.ExecContext(ctx, 1)
								return fixture.RelationOutcome{Result: result, Err: err}
							}
							result, err := b.ExecContext(ctx, "DELETE FROM t WHERE id=1")
							return fixture.RelationOutcome{Result: result, Err: err}
						})
						if i == 1 {
							deleteReferenceWaitRow(t, p.Ctx, bp, ap)
						}
						// Native public results are not themselves queue proof; exact native
						// queue/candidate capture is independently covered by internal tests.
						if commit {
							err = holder.Commit()
						} else {
							err = holder.Rollback()
						}
						if err != nil {
							t.Fatal(err)
						}
						o := await()
						if o.Err != nil {
							t.Fatal(o.Err)
						}
						want := int64(1)
						if commit {
							want = 0
						}
						fixture.LockAffected(t, o.Result, want)
						fixture.DeleteReferenceRows(t, p, b, r)
					})
				}
			})
		}
	}
	t.Run("postgres_fixed_candidates", func(t *testing.T) {
		p := fixture.NewPair(t)
		a, b := fixture.LockConnections(t, p.Ctx, p.Postgres)
		c, err := p.Postgres.Conn(p.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		fixture.LockExec(t, p.Ctx, a, "CREATE TABLE t(id INT)", 0)
		fixture.LockExec(t, p.Ctx, a, "INSERT INTO t VALUES(1)", 1)
		ap, bp := fixture.LockPID(t, p.Ctx, a), fixture.LockPID(t, p.Ctx, b)
		holder, err := a.BeginTx(p.Ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { holder.Rollback() })
		fixture.LockExec(t, p.Ctx, holder, "DELETE FROM t WHERE id=1", 1)
		stmt, err := b.PrepareContext(p.Ctx, "DELETE FROM t WHERE id>0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { stmt.Close() })
		await := fixture.LockOperation(t, p.Ctx, func(ctx context.Context) fixture.RelationOutcome {
			result, err := stmt.ExecContext(ctx)
			return fixture.RelationOutcome{Result: result, Err: err}
		})
		deleteReferenceWaitRow(t, p.Ctx, bp, ap)
		fixture.LockExec(t, p.Ctx, c, "INSERT INTO t VALUES(2)", 1)
		if err = holder.Rollback(); err != nil {
			t.Fatal(err)
		}
		o := await()
		if o.Err != nil {
			t.Fatal(o.Err)
		}
		fixture.LockAffected(t, o.Result, 1)
		fixture.DeleteReferenceRows(t, p, b, p.PostgresRecord, 2)
		result, err := stmt.ExecContext(p.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		fixture.LockAffected(t, result, 1)
		fixture.DeleteReferenceRows(t, p, b, p.PostgresRecord)
	})
	for _, phase := range []string{"direct", "prepare", "cached"} {
		t.Run("relation/"+phase, func(t *testing.T) {
			p := fixture.NewPair(t)
			for i, db := range []*sql.DB{p.Memory, p.Postgres} {
				t.Run([]string{"native", "postgres"}[i], func(t *testing.T) {
					a, b := fixture.LockConnections(t, p.Ctx, db)
					fixture.LockExec(t, p.Ctx, a, "CREATE TABLE t(id INT)", 0)
					fixture.LockExec(t, p.Ctx, a, "INSERT INTO t VALUES(1)", 1)
					var cached *sql.Stmt
					if phase == "cached" {
						var err error
						cached, err = b.PrepareContext(p.Ctx, "DELETE FROM t")
						if err != nil {
							t.Fatal(err)
						}
						t.Cleanup(func() { cached.Close() })
					}
					ap, bp := 0, 0
					if i == 1 {
						ap = fixture.LockPID(t, p.Ctx, a)
						bp = fixture.LockPID(t, p.Ctx, b)
					}
					holder, err := a.BeginTx(p.Ctx, nil)
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { holder.Rollback() })
					fixture.LockExec(t, p.Ctx, holder, "LOCK TABLE t IN ACCESS EXCLUSIVE MODE", 0)
					await := fixture.LockOperation(t, p.Ctx, func(ctx context.Context) fixture.RelationOutcome {
						if phase == "prepare" {
							stmt, err := b.PrepareContext(ctx, "DELETE FROM t")
							return fixture.RelationOutcome{Stmt: stmt, Err: err}
						}
						if cached != nil {
							result, err := cached.ExecContext(ctx)
							return fixture.RelationOutcome{Result: result, Err: err}
						}
						result, err := b.ExecContext(ctx, "DELETE FROM t")
						return fixture.RelationOutcome{Result: result, Err: err}
					})
					if i == 1 {
						fixture.LockWaitBehind(t, p.Ctx, bp, ap, fixture.LockOID(t, p.Ctx, "public.t"), "RowExclusiveLock")
					}
					if err = holder.Commit(); err != nil {
						t.Fatal(err)
					}
					o := await()
					if o.Err != nil {
						t.Fatal(o.Err)
					}
					if phase == "prepare" {
						if o.Stmt == nil {
							t.Fatal("missing prepared handle")
						}
						defer o.Stmt.Close()
						fixture.DeleteReferenceRows(t, p, b, []*fixture.Recorder{p.MemoryRecord, p.PostgresRecord}[i], 1)
						result, err := o.Stmt.ExecContext(p.Ctx)
						if err != nil {
							t.Fatal(err)
						}
						fixture.LockAffected(t, result, 1)
					} else {
						fixture.LockAffected(t, o.Result, 1)
					}
					fixture.DeleteReferenceRows(t, p, b, []*fixture.Recorder{p.MemoryRecord, p.PostgresRecord}[i])
				})
			}
		})
	}
}

func TestReferenceDeleteCorePrepareLocks(t *testing.T) {
	p := fixture.NewPair(t)
	for i, db := range []*sql.DB{p.Memory, p.Postgres} {
		t.Run([]string{"native", "postgres"}[i], func(t *testing.T) {
			a, b := fixture.LockConnections(t, p.Ctx, db)
			r := []*fixture.Recorder{p.MemoryRecord, p.PostgresRecord}[i]
			fixture.LockExec(t, p.Ctx, a, "CREATE TABLE t(id INT)", 0)
			fixture.LockExec(t, p.Ctx, a, "INSERT INTO t VALUES(1)", 1)
			owner, err := a.BeginTx(p.Ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer owner.Rollback()
			stmt, err := owner.PrepareContext(p.Ctx, "DELETE FROM t WHERE id=$1")
			if err != nil {
				t.Fatal(err)
			}
			// Preparation has RX but neither selects candidates nor locks row1.
			fixture.LockExec(t, p.Ctx, b, "DELETE FROM t WHERE id=1", 1)
			if err = stmt.Close(); err != nil {
				t.Fatal(err)
			}
			fixture.DeleteReferenceRows(t, p, owner, r)
			challenger, err := b.BeginTx(p.Ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer challenger.Rollback()
			_, err = challenger.ExecContext(p.Ctx, "LOCK TABLE t IN ACCESS EXCLUSIVE MODE NOWAIT")
			fixture.WaitsDiagnostic(t, err, "55P03", `could not obtain lock on relation "t"`)
			if err = challenger.Rollback(); err != nil {
				t.Fatal(err)
			}
			if err = owner.Commit(); err != nil {
				t.Fatal(err)
			}
			free, err := b.BeginTx(p.Ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer free.Rollback()
			fixture.LockExec(t, p.Ctx, free, "LOCK TABLE t IN ACCESS EXCLUSIVE MODE NOWAIT", 0)
			if err = free.Commit(); err != nil {
				t.Fatal(err)
			}
			fixture.LockExec(t, p.Ctx, b, "INSERT INTO t VALUES(2)", 1)
			fixture.DeleteReferenceRows(t, p, b, r, 2)
		})
	}
}
