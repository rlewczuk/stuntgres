package reference_test

import (
	"context"
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferencePostgresFDWWriteTransactions(t *testing.T) {
	p, _ := postgresFDWPhysicalScenario(t)
	const source = `"pf source ""quoted".wp_tx`
	const gate = `"pf source ""quoted".wp_tx_gate`
	externalSQLLock(t, p, 719031)
	remote := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, p.Postgres, p.PostgresRecord, s) }
	remote(fixture.Exec("CREATE TABLE "+source+"(id integer PRIMARY KEY)", 0))
	remote(fixture.Exec(`CREATE FUNCTION `+gate+`() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_catalog.pg_advisory_xact_lock(719031);
    RETURN NEW;
END;
$$`, 0))
	remote(fixture.Exec(`CREATE TRIGGER wait_for_gate BEFORE INSERT ON `+source+` FOR EACH ROW WHEN (NEW.id = 90) EXECUTE FUNCTION `+gate+`()`, 0))
	postgresFDWEach(t, p, func(t *testing.T, b fixture.Backend, c *sql.Conn, prepared bool, run func(fixture.Step)) {
		postgresFDWPhysicalInstall(t, b, run)
		defer postgresFDWRemoteCleanup(t, p, c, "DELETE FROM "+source)
		run(fixture.Exec(`CREATE FOREIGN TABLE wp_tx(id integer) SERVER pf_server OPTIONS(schema_name 'pf source "quoted',table_name 'wp_tx')`, 0))
		own := func(rows ...[]any) {
			run(fixture.Select("SELECT id FROM wp_tx ORDER BY id", []string{"id"}, []string{"INT4"}, rows))
		}
		outside := func(rows ...[]any) {
			fixture.RunStep(t, p.Ctx, p.Postgres, p.PostgresRecord,
				fixture.Select("SELECT id FROM "+source+" ORDER BY id", []string{"id"}, []string{"INT4"}, rows))
		}
		r10, r30 := []any{int64(10)}, []any{int64(30)}
		run(fixture.Exec("BEGIN", 0))
		pid := postgresFDWPID(t, p, c)
		run(fixture.Exec("INSERT INTO wp_tx VALUES($1)", 1, 10))
		own(r10)
		if next := postgresFDWPID(t, p, c); next != pid {
			t.Fatalf("same transaction read and write changed the remote owner: %d to %d", pid, next)
		}
		outside()
		run(fixture.Exec("SAVEPOINT write_mark", 0))
		run(fixture.Exec("UPDATE wp_tx SET id=20 WHERE id=10", 1))
		own([]any{int64(20)})
		outside()
		run(fixture.Exec("ROLLBACK TO SAVEPOINT write_mark", 0))
		own(r10)
		run(fixture.Exec("COMMIT", 0))
		outside(r10)
		run(fixture.Exec("BEGIN", 0))
		run(fixture.Exec("DELETE FROM wp_tx WHERE id=10", 1))
		own()
		outside(r10)
		run(fixture.Exec("ROLLBACK", 0))
		own(r10)

		postgresFDWCancelWrite(t, p, c, prepared, postgresFDWPID(t, p, c))
		outside(r10)
		run(fixture.Exec("INSERT INTO wp_tx VALUES(30)", 1))
		outside(r10, r30)

		for _, tc := range []struct{ verb, query string }{
			{"INSERT", "INSERT INTO wp_tx VALUES(50)"},
			{"UPDATE", "UPDATE wp_tx SET id=50 WHERE id=30"},
			{"DELETE", "DELETE FROM wp_tx WHERE id=30"},
		} {
			run(fixture.Exec("BEGIN READ ONLY", 0))
			run(postgresFDWError(tc.query, "25006", "cannot execute "+tc.verb+" in a read-only transaction"))
			run(fixture.Exec("ROLLBACK", 0))
			outside(r10, r30)
		}

		run(fixture.Exec("ALTER SERVER pf_server OPTIONS(ADD keep_connections 'false')", 0))
		run(fixture.Exec("BEGIN", 0))
		pid = postgresFDWPID(t, p, c)
		run(fixture.Exec("UPDATE wp_tx SET id=40 WHERE id=30", 1))
		run(fixture.Exec("ROLLBACK", 0))
		postgresFDWObserveGone(t, p, pid)
		outside(r10, r30)
	})
}

func postgresFDWCancelWrite(t *testing.T, p *fixture.Pair, c *sql.Conn, prepared bool, pid int32) {
	t.Helper()
	const query = "INSERT INTO wp_tx VALUES(80),(90)"
	var held *sql.Stmt
	if prepared {
		var err error
		held, err = c.PrepareContext(p.Ctx, query)
		if err != nil {
			t.Fatal(err)
		}
		defer held.Close()
	}
	ctx, cancel := context.WithCancel(p.Ctx)
	defer cancel()
	var result sql.Result
	var failure error
	done := make(chan struct{})
	go func() {
		defer close(done)
		if held != nil {
			result, failure = held.ExecContext(ctx)
		} else {
			result, failure = c.ExecContext(ctx, query)
		}
	}()
	defer func() {
		cancel()
		cleanup, end := context.WithTimeout(context.Background(), fixture.Liveness)
		defer end()
		select {
		case <-done:
			return
		default:
		}
		_, _ = fixture.Admin.ExecContext(cleanup, "SELECT pg_cancel_backend($1)", pid)
		select {
		case <-done:
		case <-cleanup.Done():
			t.Error("postgres_fdw canceled write failed to join")
		}
	}()
	externalSQLWaitBlocked(t, p.Ctx, pid)
	var canceled bool
	if err := fixture.Admin.QueryRowContext(p.Ctx, "SELECT pg_cancel_backend($1)", pid).Scan(&canceled); err != nil || !canceled {
		t.Fatalf("actual endpoint cancellation: %v, %v", canceled, err)
	}
	select {
	case <-done:
	case <-p.Ctx.Done():
		t.Fatal(p.Ctx.Err())
	}
	if result != nil {
		t.Fatal("canceled foreign insert returned a result")
	}
	want := fdwDiagnostic("57014", "canceling statement due to user request")
	want.Context = `SQL statement "SELECT pg_catalog.pg_advisory_xact_lock(719031)"
PL/pgSQL function "pf source ""quoted".wp_tx_gate() line 3 at PERFORM
remote SQL command: INSERT INTO "pf source ""quoted".wp_tx(id) VALUES ($1)`
	fixture.AssertDiagnostic(t, failure, &want)
}
