package reference_test

import (
	"context"
	"errors"
	"stuntgres/reference/fixture"
	"testing"
)

func TestReferenceDeleteReturningCancellation(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, backend := range p.Backends() {
		t.Run(backend.Name, func(t *testing.T) {
			fixture.LockExec(t, p.Ctx, backend.DB, "CREATE TABLE t(id INT)", 0)
			fixture.LockExec(t, p.Ctx, backend.DB, "INSERT INTO t VALUES(1),(2)", 2)
			ctx, cancel := context.WithCancel(p.Ctx)
			cancel()
			rows, err := backend.DB.QueryContext(ctx, "DELETE FROM t RETURNING *")
			if rows != nil {
				rows.Close()
				t.Fatal("canceled query exposed cursor")
			}
			if !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			var state interface{ SQLState() string }
			if errors.As(err, &state) {
				t.Fatal("ordinary cancellation fabricated SQLSTATE", err)
			}
			fixture.DeleteReferenceRows(t, p, backend.DB, backend.Recorder, 1, 2)
		})
	}
}

func TestReferenceDeleteReturningServerCancellation(t *testing.T) {
	for _, tc := range []struct{ setting, timer, code, message string }{
		{"admin", "", "57014", "canceling statement due to user request"},
		{"lock_timeout", "10ms", "55P03", "canceling statement due to lock timeout"},
		{"statement_timeout", "100ms", "57014", "canceling statement due to statement timeout"},
	} {
		t.Run(tc.setting, func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, backend := range p.Backends() {
				if tc.timer == "" && !backend.PG {
					continue // An independently inspected and canceled PostgreSQL backend.
				}
				t.Run(backend.Name, func(t *testing.T) {
					a, b := fixture.LockConnections(t, p.Ctx, backend.DB)
					fixture.LockExec(t, p.Ctx, a, "CREATE TABLE t(id INT)", 0)
					fixture.LockExec(t, p.Ctx, a, "INSERT INTO t VALUES(1),(2)", 2)
					tuple := fixture.RowLockCTID(t, p.Ctx, a, "SELECT ctid::text FROM t WHERE id=2")
					var ap, bp int
					if backend.PG {
						ap, bp = fixture.LockPID(t, p.Ctx, a), fixture.LockPID(t, p.Ctx, b)
					}
					holder, err := a.BeginTx(p.Ctx, nil)
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { holder.Rollback() })
					fixture.LockExec(t, p.Ctx, holder, "DELETE FROM t WHERE id=2", 1)
					if tc.timer != "" {
						timer := tc.timer
						if backend.PG {
							timer = "500ms" // Leave room to inspect the wait and the deleted prefix.
						}
						backend.DB.SetMaxIdleConns(0)
						fixture.LockExec(t, p.Ctx, b, "SET "+tc.setting+"='"+timer+"'", 0)
					}
					query := func(ctx context.Context) fixture.RelationOutcome {
						rows, err := b.QueryContext(ctx, "DELETE FROM t RETURNING id")
						return fixture.RelationOutcome{Rows: rows, Err: err}
					}
					var o fixture.RelationOutcome
					if backend.PG {
						await := fixture.LockOperation(t, p.Ctx, query)
						deleteReferenceWaitRow(t, p.Ctx, bp, ap)
						var earlierDeletion bool
						if err = fixture.Admin.QueryRowContext(p.Ctx, "SELECT EXISTS(SELECT 1 FROM pg_locks WHERE pid=$1 AND locktype='transactionid' AND granted AND transactionid=(SELECT xmax FROM t WHERE id=1))", bp).Scan(&earlierDeletion); err != nil || !earlierDeletion {
							t.Fatal("wait lacked independently observed earlier tuple deletion", earlierDeletion, err)
						}
						if tc.timer == "" {
							var canceled bool
							if err = fixture.Admin.QueryRowContext(p.Ctx, "SELECT pg_cancel_backend($1)", bp).Scan(&canceled); err != nil || !canceled {
								t.Fatal(canceled, err)
							}
						}
						o = await()
					} else {
						o = query(p.Ctx)
					}
					if o.Rows != nil {
						o.Rows.Close()
						t.Fatal("failed RETURNING exposed cursor")
					}
					want := fixture.ControlsReferenceDiagnostic(tc.code, tc.message)
					want.Context = "while deleting tuple " + tuple + ` in relation "t"`
					fixture.AssertDiagnostic(t, o.Err, &want)
					survivor := b
					if tc.timer != "" {
						if err = b.Close(); err != nil {
							t.Fatal(err)
						}
						survivor = a
					}
					if err = holder.Rollback(); err != nil {
						t.Fatal(err)
					}
					fixture.DeleteReferenceRows(t, p, survivor, backend.Recorder, 1, 2)
				})
			}
		})
	}
}
