package reference_test

import (
	"context"
	"runtime"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceDropIndexConcurrentlyAdmissionAttachedChild(t *testing.T) {
	fixture.ConcurrentIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		ctx, cancel := context.WithTimeout(p.Ctx, fixture.Liveness)
		defer cancel()
		holder, contender := fixture.LockConnections(t, ctx, b.DB)
		observer := fixture.ConcurrentIndexConn(t, p, b)
		for _, q := range []string{
			"CREATE TABLE parent(n integer) PARTITION BY RANGE (n)",
			"CREATE TABLE child PARTITION OF parent FOR VALUES FROM (0) TO (10)",
			"CREATE UNIQUE INDEX parent_ix ON ONLY parent(n)",
			"CREATE UNIQUE INDEX child_ix ON child(n)",
			"ALTER INDEX parent_ix ATTACH PARTITION child_ix",
		} {
			fixture.LockExec(t, ctx, observer, q, 0)
		}
		fixture.LockExec(t, ctx, observer, "INSERT INTO parent VALUES (1)", 1)
		type identities struct {
			parentIndex, childIndex, parentHeap, childHeap int64
		}
		attachment := func() identities {
			t.Helper()
			var ids identities
			var parentHealthy, childHealthy bool
			err := observer.QueryRowContext(ctx, `SELECT p.oid::bigint,c.oid::bigint,pi.indrelid::bigint,ci.indrelid::bigint,
				pi.indisvalid AND pi.indisready AND pi.indislive,ci.indisvalid AND ci.indisready AND ci.indislive
				FROM pg_inherits h JOIN pg_class p ON p.oid=h.inhparent JOIN pg_class c ON c.oid=h.inhrelid
				JOIN pg_index pi ON pi.indexrelid=p.oid JOIN pg_index ci ON ci.indexrelid=c.oid
				WHERE p.relnamespace='public'::regnamespace AND c.relnamespace=p.relnamespace
				AND p.relname='parent_ix' AND c.relname='child_ix'`).
				Scan(&ids.parentIndex, &ids.childIndex, &ids.parentHeap, &ids.childHeap, &parentHealthy, &childHealthy)
			if err != nil || ids.parentIndex <= 0 || ids.childIndex <= 0 || ids.parentIndex == ids.childIndex ||
				ids.parentHeap <= 0 || ids.childHeap <= 0 || ids.parentHeap == ids.childHeap || !parentHealthy || !childHealthy {
				t.Fatal("original healthy index attachment", ids, parentHealthy, childHealthy, err)
			}
			return ids
		}
		original := attachment()
		checkAttachment := func() {
			t.Helper()
			if got := attachment(); got != original {
				t.Fatalf("attached index OIDs: got %v, want %v", got, original)
			}
		}
		const query = "DROP INDEX CONCURRENTLY child_ix"
		const resetSQL = "SET lock_timeout=0"
		stmt, err := contender.PrepareContext(ctx, query)
		if err != nil {
			t.Fatal("prepare attached child DROP", err)
		}
		t.Cleanup(func() { _ = stmt.Close() })
		reset, err := contender.PrepareContext(ctx, resetSQL)
		if err != nil {
			t.Fatal("prepare lock timeout reset", err)
		}
		t.Cleanup(func() { _ = reset.Close() })

		holderPID, contenderPID := fixture.LockPID(t, ctx, holder), fixture.LockPID(t, ctx, contender)
		noContenderLocks := func() {
			t.Helper()
			var n int
			err := observer.QueryRowContext(ctx, `SELECT count(*) FROM pg_locks WHERE pid=$1 AND locktype='relation'
				AND relation IN ($2::oid,$3::oid,$4::oid,$5::oid)`, contenderPID,
				original.parentIndex, original.childIndex, original.parentHeap, original.childHeap).Scan(&n)
			if err != nil || n != 0 {
				t.Fatalf("contender has %d index/heap locks after DROP refusal: %v", n, err)
			}
		}
		tx, err := holder.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal("begin parent rename", err)
		}
		defer tx.Rollback()
		fixture.LockExec(t, ctx, tx, "ALTER INDEX parent_ix RENAME TO renamed_parent_ix", 0)

		fixture.LockExec(t, ctx, contender, "SET lock_timeout='10ms'", 0)
		result, err := stmt.ExecContext(ctx)
		if result != nil {
			t.Fatal("timed-out DROP returned a result", result)
		}
		timeout := fixture.ControlsReferenceDiagnostic("55P03", "canceling statement due to lock timeout")
		fixture.AssertDiagnostic(t, err, &timeout)
		checkAttachment()
		noContenderLocks()
		fixture.RunStep(t, ctx, fixture.HeldStatement{Executor: contender, Statement: reset, SQL: resetSQL}, b.Recorder, fixture.Exec(resetSQL, 0))

		// With the timer off, observe the exact request before letting it proceed.
		finished := make(chan struct{})
		join := fixture.LockOperation(t, ctx, func(ctx context.Context) fixture.RelationOutcome {
			defer close(finished)
			result, err := stmt.ExecContext(ctx)
			return fixture.RelationOutcome{Result: result, Err: err}
		})
		for {
			select {
			case <-finished:
				t.Fatalf("child DROP finished before the parent index AX wait: %+v", join())
			default:
			}
			var waiting, heapAX bool
			err := observer.QueryRowContext(ctx, `SELECT
				EXISTS (SELECT 1 FROM pg_locks WHERE pid=$1 AND locktype='relation'
					AND relation=$3::oid AND mode='AccessExclusiveLock' AND NOT granted) AND $2=ANY(pg_blocking_pids($1)),
				EXISTS (SELECT 1 FROM pg_locks WHERE pid=$1 AND locktype='relation'
					AND relation IN ($4::oid,$5::oid) AND mode='AccessExclusiveLock')`,
				contenderPID, holderPID, original.parentIndex, original.parentHeap, original.childHeap).Scan(&waiting, &heapAX)
			if err != nil {
				t.Fatal("observe child DROP parent index AX wait", err)
			}
			if heapAX {
				t.Fatal("child DROP requested AX on a heap during admission")
			}
			if waiting {
				break
			}
			runtime.Gosched()
		}
		checkAttachment()
		if err := tx.Rollback(); err != nil {
			t.Fatal("roll back parent rename", err)
		}

		want := fixture.ControlsReferenceDiagnostic("2BP01", "cannot drop index child_ix because index parent_ix requires it")
		want.Hint = "You can drop index parent_ix instead."
		out := join()
		if out.Result != nil {
			t.Fatal("dependency refusal returned a result", out.Result)
		}
		fixture.AssertDiagnostic(t, out.Err, &want)
		checkAttachment()
		noContenderLocks()
		if got := fixture.LockPID(t, ctx, contender); got != contenderPID {
			t.Fatalf("contender PID after timeout and dependency refusal: got %d, want %d", got, contenderPID)
		}
		fixture.RunStep(t, ctx, contender, b.Recorder, fixture.Select("SELECT n FROM parent", []string{"n"}, []string{"INT4"}, [][]any{{int64(1)}}))
	})
}
