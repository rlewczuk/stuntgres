package reference_test

import (
	"context"
	"database/sql"
	"strconv"
	"stuntgres/reference/fixture"
	"testing"
)

func mergeUpdateOperation(ctx context.Context, worker *sql.Conn, held *sql.Stmt, q string) fixture.RelationOutcome {
	var r sql.Result
	var err error
	if held != nil {
		r, err = held.ExecContext(ctx)
	} else {
		r, err = worker.ExecContext(ctx, q)
	}
	return fixture.RelationOutcome{Result: r, Err: err}
}

// Native has no public pending-queue observer. A real SQL timeout proves
// blocking and atomic failure; the subsequent execution is explicitly a retry.
// RR recovers only the failed subtransaction, keeping its original snapshot.
func mergeUpdateNativeTimeout(t *testing.T, ctx context.Context, worker *sql.Conn, held *sql.Stmt, q string, repeatable bool, verb string, id int64) {
	t.Helper()
	// A plain read while the competing transaction is open still sees the
	// original target, not its uncommitted replacement (even at the same SQL key).
	tuple := fixture.RowLockCTID(t, ctx, worker, "SELECT ctid::text FROM t WHERE id="+strconv.FormatInt(id, 10))
	if repeatable {
		fixture.LockExec(t, ctx, worker, "SAVEPOINT merge_wait", 0)
	}
	fixture.LockExec(t, ctx, worker, "SET lock_timeout='10ms'", 0)
	out := mergeUpdateOperation(ctx, worker, held, q)
	if out.Result != nil {
		t.Fatal("lock timeout returned result")
	}
	d := fixture.ControlsReferenceDiagnostic("55P03", "canceling statement due to lock timeout")
	d.Context = "while " + verb + " tuple " + tuple + ` in relation "t"`
	fixture.AssertDiagnostic(t, out.Err, &d)
	if repeatable {
		fixture.LockExec(t, ctx, worker, "ROLLBACK TO merge_wait", 0)
	}
	fixture.LockExec(t, ctx, worker, "SET lock_timeout=0", 0)
	if repeatable {
		fixture.LockExec(t, ctx, worker, "RELEASE merge_wait", 0)
	}
}
