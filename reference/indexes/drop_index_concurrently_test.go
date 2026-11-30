package reference_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"stuntgres/reference/fixture"
)

type concurrentDropStop uint8

const (
	concurrentDropCompletes concurrentDropStop = iota
	concurrentDropInitialLock
	concurrentDropFirstDrain
	concurrentDropSecondDrain
)

func TestReferenceDropIndexConcurrentlyPhases(t *testing.T) {
	fixture.ConcurrentIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		concurrentDropPhases(t, p, b, concurrentDropCompletes)
	})
}

func TestReferenceDropIndexConcurrentlyCancellation(t *testing.T) {
	for _, c := range []struct {
		name string
		stop concurrentDropStop
	}{
		{"initial-lock", concurrentDropInitialLock},
		{"first-drain", concurrentDropFirstDrain},
		{"second-drain", concurrentDropSecondDrain},
	} {
		t.Run(c.name, func(t *testing.T) {
			fixture.ConcurrentIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
				concurrentDropPhases(t, p, b, c.stop)
			})
		})
	}
}

type concurrentDropFlags struct {
	valid, ready, live, clustered, replicaIdentity bool
}

func concurrentDropPhases(t *testing.T, p *fixture.Pair, b fixture.Backend, stop concurrentDropStop) {
	t.Helper()
	ctx, cancel := context.WithTimeout(p.Ctx, fixture.Liveness)
	defer cancel()
	a, dropper := fixture.LockConnections(t, ctx, b.DB)
	observer := fixture.ConcurrentIndexConn(t, p, b)
	observerExec := func(query string, count int64) {
		t.Helper()
		fixture.RunStep(t, ctx, observer, b.Recorder, fixture.Exec(query, count))
	}
	rows := func(x fixture.Executor, values ...int64) {
		t.Helper()
		want := make([][]any, len(values))
		for i, v := range values {
			want[i] = []any{v}
		}
		fixture.RunStep(t, ctx, x, b.Recorder, fixture.Select("SELECT n FROM t ORDER BY n", []string{"n"}, []string{"INT4"}, want))
	}
	observerExec("CREATE TABLE t(n INT NOT NULL)", 0)
	observerExec("INSERT INTO t VALUES(1)", 1)
	observerExec("CREATE UNIQUE INDEX ix ON t(n)", 0)
	observerExec("ALTER TABLE t CLUSTER ON ix", 0)
	observerExec("ALTER TABLE t REPLICA IDENTITY USING INDEX ix", 0)
	var heap, index int64
	if err := observer.QueryRowContext(ctx, `SELECT 'public.t'::regclass::oid::bigint, 'public.ix'::regclass::oid::bigint`).Scan(&heap, &index); err != nil || heap <= 0 || index <= 0 || heap == index {
		t.Fatal("original heap and index OIDs", heap, index, err)
	}
	count := func(query string, args ...any) int64 {
		t.Helper()
		var n int64
		if err := observer.QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return n
	}
	const depend = `SELECT count(*) FROM pg_depend WHERE classid='pg_class'::regclass AND objid=$1::oid`
	const attribute = `SELECT count(*) FROM pg_attribute WHERE attrelid=$1::oid`
	dependencies := count(depend, index)
	if dependencies == 0 || count(attribute+` AND attnum=1 AND attname='n'`, index) != 1 {
		t.Fatal("original index is missing its column or outgoing dependencies")
	}
	flags := func() concurrentDropFlags {
		t.Helper()
		var f concurrentDropFlags
		err := observer.QueryRowContext(ctx, `SELECT i.indisvalid,i.indisready,i.indislive,i.indisclustered,i.indisreplident
			FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid
			WHERE i.indexrelid=$1::oid AND i.indrelid=$2::oid AND c.relname='ix' AND c.relnamespace='public'::regnamespace`, index, heap).
			Scan(&f.valid, &f.ready, &f.live, &f.clustered, &f.replicaIdentity)
		if err != nil {
			t.Fatal("retained index identity", index, heap, err)
		}
		return f
	}
	checkState := func(want concurrentDropFlags) {
		t.Helper()
		if got := flags(); got != want {
			t.Fatalf("index %d flags: got %+v, want %+v", index, got, want)
		}
		if got := count(depend, index); got != dependencies {
			t.Fatalf("index %d dependency count: got %d, want %d", index, got, dependencies)
		}
	}
	healthy := concurrentDropFlags{valid: true, ready: true, live: true, clustered: true, replicaIdentity: true}
	invalid := concurrentDropFlags{ready: true, live: true}
	dead := concurrentDropFlags{}
	checkState(healthy)
	if b.PG {
		observerExec("SET enable_seqscan=off", 0)
		concurrentDropPlanIndex(t, ctx, observer, "ix")
	}

	ap, dp := fixture.LockPID(t, ctx, a), fixture.LockPID(t, ctx, dropper)
	const query = "DROP INDEX CONCURRENTLY ix"
	execute := func(ctx context.Context) (sql.Result, error) { return dropper.ExecContext(ctx, query) }
	if stop == concurrentDropCompletes {
		// The full successful schedule uses a retained statement; the cancellation
		// schedules exercise the direct executor.
		stmt, err := dropper.PrepareContext(ctx, query)
		if err != nil {
			t.Fatal("prepare concurrent drop", err)
		}
		t.Cleanup(func() { _ = stmt.Close() })
		execute = func(ctx context.Context) (sql.Result, error) { return stmt.ExecContext(ctx) }
	}
	fixture.LockExec(t, ctx, a, "BEGIN", 0)
	if stop == concurrentDropInitialLock {
		fixture.LockExec(t, ctx, a, "LOCK TABLE t IN SHARE MODE", 0)
	} else {
		rows(a, 1)
	}
	workerCtx, cancelWorker := context.WithCancel(ctx)
	t.Cleanup(cancelWorker)
	finished := make(chan struct{})
	join := fixture.LockOperation(t, workerCtx, func(ctx context.Context) fixture.RelationOutcome {
		defer close(finished)
		result, err := execute(ctx)
		return fixture.RelationOutcome{Result: result, Err: err}
	})
	stillWaiting := func() {
		t.Helper()
		select {
		case <-finished:
			t.Fatalf("DROP finished while its holder was still open: %+v", join())
		default:
		}
	}
	const workerLocks = `SELECT count(*) FROM pg_locks WHERE pid=$1 AND locktype='relation' AND relation IN ($2::oid,$3::oid)`
	observeDrain := func(holder int, want concurrentDropFlags) {
		t.Helper()
		fixture.VirtualCompletionPending(t, p, b, dp, holder, finished)
		checkState(want)
		if got := count(workerLocks+` AND mode='ShareUpdateExclusiveLock' AND granted`, dp, heap, index); got != 2 {
			t.Fatalf("DROP must retain SUE on exactly the heap and index; got %d grants", got)
		}
		if got := count(`SELECT count(*) FROM pg_locks WHERE pid=$1 AND locktype='relation' AND relation=$2::oid AND mode='AccessExclusiveLock'`, dp, heap); got != 0 {
			t.Fatalf("DROP requested heap AX during a drain: %d locks", got)
		}
		if b.PG {
			concurrentDropPlanIndex(t, ctx, observer, "")
		}
	}
	duplicate := func() {
		t.Helper()
		got, err := observer.ExecContext(ctx, "INSERT INTO t VALUES(1)")
		want := fixture.ConcurrentIndexUnique("t", "ix", "Key (n)=(1) already exists.", false)
		fixture.AssertDiagnostic(t, err, &want)
		if got != nil {
			t.Fatal("duplicate INSERT exposed a result", got)
		}
	}

	holder := a
	want := healthy
	data := []int64{1}
	if stop == concurrentDropInitialLock {
		fixture.RelationLockPending(t, p, b, dp, ap, heap, "ShareUpdateExclusiveLock", finished)
		checkState(healthy)
	} else {
		observeDrain(ap, invalid)
		// B acquires its read lock only after the first cohort is frozen.
		late := fixture.ConcurrentIndexConn(t, p, b)
		bp := fixture.LockPID(t, ctx, late)
		fixture.LockExec(t, ctx, late, "BEGIN", 0)
		rows(late, 1)
		observerExec("INSERT INTO t VALUES(2)", 1)
		rows(observer, 1, 2)
		duplicate()
		want, data = invalid, []int64{1, 2}
		if stop == concurrentDropFirstDrain {
			fixture.LockExec(t, ctx, late, "COMMIT", 0)
		} else {
			fixture.LockExec(t, ctx, a, "COMMIT", 0)
			// The native wait observer recognizes the wait site, not the holder.
			// Wait for phase two's commit before accepting another stack there.
			tick := time.NewTicker(time.Millisecond)
			defer tick.Stop()
			for flags().live {
				select {
				case <-finished:
					t.Fatalf("DROP skipped its second drain: %+v", join())
				case <-ctx.Done():
					t.Fatal("marking the index dead", ctx.Err())
				case <-tick.C:
				}
			}
			observeDrain(bp, dead)
			rows(observer, 1, 2)
			observerExec("INSERT INTO t VALUES(1)", 1) // The dead index no longer enforces uniqueness.
			holder, want, data = late, dead, []int64{1, 1, 2}
		}
	}
	stillWaiting()
	if stop == concurrentDropCompletes {
		fixture.LockExec(t, ctx, holder, "COMMIT", 0)
		out := join()
		if out.Err != nil {
			t.Fatal("completing concurrent drop", out.Err)
		}
		fixture.LockAffected(t, out.Result, 0)
	} else {
		// Cancel and join with the blocking transaction still open.
		if b.PG {
			var canceled bool
			if err := observer.QueryRowContext(ctx, "SELECT pg_cancel_backend($1)", dp).Scan(&canceled); err != nil || !canceled {
				t.Fatal("cancel admitted DROP", canceled, err)
			}
		} else {
			cancelWorker()
		}
		out := join()
		if out.Result != nil {
			t.Fatal("canceled DROP returned a result", out.Result)
		}
		if b.PG {
			want := fixture.ControlsReferenceDiagnostic("57014", "canceling statement due to user request")
			fixture.AssertDiagnostic(t, out.Err, &want)
		} else {
			var diagnostic interface{ SQLState() string }
			if !errors.Is(out.Err, context.Canceled) || errors.As(out.Err, &diagnostic) {
				t.Fatal("native cancellation must remain an ordinary context error", out.Err)
			}
		}
		checkState(want)
		if got := count(workerLocks, dp, heap, index); got != 0 {
			t.Fatalf("canceled DROP leaked %d heap/index locks", got)
		}
		if pid := fixture.LockPID(t, ctx, dropper); pid != dp {
			t.Fatalf("cancel replaced the dropper session: got pid %d, want %d", pid, dp)
		}
		fixture.LockExec(t, ctx, holder, "COMMIT", 0)
		rows(observer, data...)
		if stop == concurrentDropInitialLock {
			duplicate() // The index still enforces uniqueness after initial-lock cancellation.
		}
		// An independent owner must be able to lock the heap and then drop the
		// same index, not merely reuse any grants still owned by the dropper.
		observerExec("BEGIN", 0)
		observerExec("LOCK TABLE t IN ACCESS EXCLUSIVE MODE NOWAIT", 0)
		observerExec("ROLLBACK", 0)
		observerExec(query, 0)
	}

	for _, q := range []string{
		`SELECT count(*) FROM pg_class WHERE oid=$1::oid`,
		`SELECT count(*) FROM pg_index WHERE indexrelid=$1::oid`,
		attribute,
		depend,
	} {
		if got := count(q, index); got != 0 {
			t.Fatalf("DROP left %d rows for index %d: %s", got, index, q)
		}
	}
	if got := count(`SELECT count(*) FROM pg_class WHERE oid=$1::oid AND relname='t' AND relnamespace='public'::regnamespace`, heap); got != 1 {
		t.Fatalf("the original heap %d did not survive DROP", heap)
	}
	rows(observer, data...)
}

func concurrentDropPlanIndex(t *testing.T, ctx context.Context, observer *sql.Conn, want string) {
	t.Helper()
	var raw []byte
	if err := observer.QueryRowContext(ctx, "EXPLAIN (FORMAT JSON) SELECT n FROM t WHERE n=1").Scan(&raw); err != nil {
		t.Fatal("plan index eligibility", err)
	}
	var plans []struct {
		Plan struct {
			Index string `json:"Index Name"`
		}
	}
	if err := json.Unmarshal(raw, &plans); err != nil || len(plans) != 1 || plans[0].Plan.Index != want {
		t.Fatalf("expected plan index %q; got %s (%v)", want, raw, err)
	}
}
