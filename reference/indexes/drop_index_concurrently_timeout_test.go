package reference_test

import (
	"context"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceDropIndexConcurrentlyTimeouts(t *testing.T) {
	for _, tc := range []struct{ name, interval, code, message string }{
		{"lock_timeout", "10ms", "55P03", "canceling statement due to lock timeout"},
		{"statement_timeout", "100ms", "57014", "canceling statement due to statement timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := fixture.ControlsReferenceDiagnostic(tc.code, tc.message)
			fixture.ConcurrentIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
				concurrentDropTimeout(t, p, b, tc.name, tc.interval, want)
			})
		})
	}
}

func concurrentDropTimeout(t *testing.T, p *fixture.Pair, b fixture.Backend, setting, interval string, diagnostic fixture.Diagnostic) {
	t.Helper()
	ctx, cancel := context.WithTimeout(p.Ctx, fixture.Liveness)
	defer cancel()
	observer, reader := fixture.LockConnections(t, ctx, b.DB)
	run := func(step fixture.Step) {
		t.Helper()
		fixture.RunStep(t, ctx, observer, b.Recorder, step)
	}
	run(fixture.Exec("CREATE TABLE t(n integer)", 0))
	run(fixture.Exec("INSERT INTO t VALUES(1)", 1))
	run(fixture.Exec("CREATE UNIQUE INDEX ix ON t(n)", 0))
	var heapOID, indexOID int64
	if err := observer.QueryRowContext(ctx, `SELECT 'public.t'::regclass::oid::bigint, 'public.ix'::regclass::oid::bigint`).Scan(&heapOID, &indexOID); err != nil || heapOID <= 0 || indexOID <= 0 || heapOID == indexOID {
		t.Fatal("original heap and index OIDs", heapOID, indexOID, err)
	}
	flags := func(valid bool) {
		t.Helper()
		run(fixture.Select(`SELECT i.indisvalid,i.indisready,i.indislive FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid
			WHERE i.indexrelid=$1::oid AND i.indrelid=$2::oid AND c.relname='ix' AND c.relnamespace='public'::regnamespace`,
			[]string{"indisvalid", "indisready", "indislive"}, []string{"BOOL", "BOOL", "BOOL"}, [][]any{{valid, true, true}}, indexOID, heapOID))
	}
	dependencies := func() []map[string]any {
		t.Helper()
		return fixture.DefinitionIdentityRows(t, ctx, observer, `SELECT classid,objid,objsubid,refclassid,refobjid,refobjsubid,deptype
			FROM pg_depend WHERE classid='pg_class'::regclass AND objid=$1::oid
			ORDER BY objsubid,refclassid,refobjid,refobjsubid,deptype`, indexOID)
	}
	flags(true)
	originalDeps := dependencies()
	if len(originalDeps) == 0 {
		t.Fatalf("index %d has no outgoing dependencies", indexOID)
	}

	worker, err := b.DB.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Close()
	workerPID := fixture.LockPID(t, ctx, worker)
	const drop = "DROP INDEX CONCURRENTLY public.ix"
	stmt, err := worker.PrepareContext(ctx, drop)
	if err != nil {
		t.Fatal("prepare concurrent drop before arming timeout", err)
	}
	defer stmt.Close()
	resetSQL := "SET " + setting + "=0"
	reset, err := worker.PrepareContext(ctx, resetSQL)
	if err != nil {
		t.Fatal("prepare timeout reset before arming timeout", err)
	}
	defer reset.Close()
	readerPID := fixture.LockPID(t, ctx, reader)
	holder, err := reader.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Rollback()
	data := fixture.Select("SELECT n FROM t ORDER BY n", []string{"n"}, []string{"INT4"}, [][]any{{int64(1)}})
	fixture.RunStep(t, ctx, holder, b.Recorder, data)
	fixture.LockExec(t, ctx, worker, "SET "+setting+"='"+interval+"'", 0)

	// The timeout, committed first-phase flags and retained heap reader identify
	// the timed drain. Phases and Cancellation observe the actual virtual wait
	// without racing the short SQL timer.
	held := fixture.HeldStatement{Executor: worker, Statement: stmt, SQL: drop}
	failure := fixture.ErrorDiagnostic(drop, diagnostic)
	failure.ErrorStage = "execute"
	fixture.RunStep(t, ctx, held, b.Recorder, failure)
	flags(false)
	fixture.DefinitionIdentityEqual(t, dependencies(), originalDeps)
	run(fixture.Select(`SELECT count(*) FROM pg_locks WHERE pid=$1 AND locktype='relation' AND relation=$2::oid AND mode='AccessShareLock' AND granted`,
		[]string{"count"}, []string{"INT8"}, [][]any{{int64(1)}}, readerPID, heapOID))
	run(fixture.Select(`SELECT count(*) FROM pg_locks WHERE pid=$1 AND locktype='relation' AND relation IN ($2::oid,$3::oid)`,
		[]string{"count"}, []string{"INT8"}, [][]any{{int64(0)}}, workerPID, indexOID, heapOID))

	if err := holder.Rollback(); err != nil {
		t.Fatal("release reader before retry", err)
	}
	fixture.RunStep(t, ctx, fixture.HeldStatement{Executor: worker, Statement: reset, SQL: resetSQL}, b.Recorder, fixture.Exec(resetSQL, 0))
	fixture.RunStep(t, ctx, worker, b.Recorder, fixture.Exec(drop, 0))
	if got := fixture.LockPID(t, ctx, worker); got != workerPID {
		t.Fatalf("DROP retry changed backend PID: got %d, want %d", got, workerPID)
	}
	for _, query := range []string{
		`SELECT count(*) FROM pg_class WHERE oid=$1::oid OR (relname='ix' AND relnamespace='public'::regnamespace)`,
		`SELECT count(*) FROM pg_index WHERE indexrelid=$1::oid`,
		`SELECT count(*) FROM pg_attribute WHERE attrelid=$1::oid`,
	} {
		run(fixture.Select(query, []string{"count"}, []string{"INT8"}, [][]any{{int64(0)}}, indexOID))
	}
	fixture.DefinitionIdentityEqual(t, dependencies(), []map[string]any{})
	run(data)
}
