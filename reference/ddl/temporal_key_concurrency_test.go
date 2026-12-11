package reference_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"testing"
	"time"

	"stuntgres/reference/fixture"
)

func TestReferenceTemporalKeyConcurrency(t *testing.T) {
	for _, commit := range []bool{true, false} {
		t.Run(fmt.Sprintf("overlap/commit=%t", commit), func(t *testing.T) {
			fixture.ExclusionReferenceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
				a, peer := fixture.LockConnections(t, p.Ctx, b.DB)
				run := func(x fixture.Executor, s fixture.Step) { fixture.ExclusionReferenceRun(t, p, b, x, s) }
				run(a, fixture.Exec("CREATE EXTENSION btree_gist", 0))
				run(a, fixture.Exec("CREATE TABLE t(id int4, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))
				run(a, fixture.Exec("BEGIN", 0))
				run(a, fixture.Exec("INSERT INTO t VALUES (1, '[1,4)')", 1))

				// Non-overlapping and different-key inserts from peer succeed without blocking.
				run(peer, fixture.Exec("INSERT INTO t VALUES (1, '[5,7)'), (2, '[2,5)')", 2))

				var ap, bp int
				if b.PG {
					if err := a.QueryRowContext(p.Ctx, "SELECT pg_backend_pid()").Scan(&ap); err != nil {
						t.Fatal(err)
					}
					if err := peer.QueryRowContext(p.Ctx, "SELECT pg_backend_pid()").Scan(&bp); err != nil {
						t.Fatal(err)
					}
				} else {
					run(peer, fixture.Exec("SET lock_timeout='10ms'", 0))
					run(peer, fixture.ErrorDiagnostic("INSERT INTO t VALUES (1, '[2,5)')",
						fixture.ControlsReferenceDiagnostic("55P03", "canceling statement due to lock timeout")))
					run(peer, fixture.Exec("SET lock_timeout=0", 0))
				}

				done := fixture.RowAsync(t, p.Ctx, peer, "INSERT INTO t VALUES (1, '[2,5)')", true, false)
				if b.PG {
					fixture.RowWait(t, p.Ctx, bp, ap)
				}
				if commit {
					run(a, fixture.Exec("COMMIT", 0))
				} else {
					run(a, fixture.Exec("ROLLBACK", 0))
				}

				out := fixture.LockResult(t, done)
				if commit {
					want := fixture.ExclusionReferenceConflict("t", "t_pkey", "id, valid_at", "1, [2,5)", "1, [1,4)")
					fixture.AssertDiagnostic(t, out.Err, &want)
					run(a, fixture.Select(
						"SELECT id, valid_at FROM t ORDER BY id, lower(valid_at)",
						[]string{"id", "valid_at"},
						[]string{"INT4", "INT4RANGE"},
						[][]any{
							{int64(1), "[1,4)"},
							{int64(1), "[5,7)"},
							{int64(2), "[2,5)"},
						},
					))
				} else {
					fixture.State(t, out.Err, "")
					fixture.LockAffected(t, out.Result, 1)
					run(a, fixture.Select(
						"SELECT id, valid_at FROM t ORDER BY id, lower(valid_at)",
						[]string{"id", "valid_at"},
						[]string{"INT4", "INT4RANGE"},
						[][]any{
							{int64(1), "[2,5)"},
							{int64(1), "[5,7)"},
							{int64(2), "[2,5)"},
						},
					))
				}
			})
		})
	}

	t.Run("cancellation", func(t *testing.T) {
		fixture.ExclusionReferenceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			a, peer := fixture.LockConnections(t, p.Ctx, b.DB)
			run := func(x fixture.Executor, s fixture.Step) { fixture.ExclusionReferenceRun(t, p, b, x, s) }
			run(a, fixture.Exec("CREATE EXTENSION btree_gist", 0))
			run(a, fixture.Exec("CREATE TABLE t(id int4, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))
			run(a, fixture.Exec("BEGIN", 0))
			run(a, fixture.Exec("INSERT INTO t VALUES (1, '[1,4)')", 1))

			ctx, cancel := context.WithTimeout(p.Ctx, 100*time.Millisecond)
			defer cancel()
			_, err := peer.ExecContext(ctx, "INSERT INTO t VALUES (1, '[2,5)')")
			if err == nil {
				t.Fatal("overlapping waiter ignored cancellation")
			}
			if b.PG {
				fixture.ExclusionReferenceWaitDiagnostic(t, err, "57014", "canceling statement due to user request", "t", true)
				_, reuseErr := peer.ExecContext(p.Ctx, "SELECT 1")
				if !errors.Is(reuseErr, driver.ErrBadConn) {
					t.Fatalf("canceled PostgreSQL peer got %v want driver.ErrBadConn", reuseErr)
				}
				if err := peer.Close(); err != nil && !errors.Is(err, sql.ErrConnDone) {
					t.Fatal(err)
				}
				fresh, err := b.DB.Conn(p.Ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer fresh.Close()
				peer = fresh
			} else if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("native canceled waiter got %v want context.DeadlineExceeded", err)
			}

			run(a, fixture.Exec("COMMIT", 0))
			run(peer, fixture.Select(
				"SELECT id, valid_at FROM t",
				[]string{"id", "valid_at"},
				[]string{"INT4", "INT4RANGE"},
				[][]any{{int64(1), "[1,4)"}},
			))
		})
	})
}
