package reference_test

import (
	"context"
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceInfoTriggeredUpdateColumnsVisibility(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"tuc_acl_reader", "tuc_acl_owner"})
	fixture.SchemaReferenceCleanup(t, "tuc_acl_scope")
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			tucVisibility(t, p, b)
		})
	}
}

func tucVisibility(t *testing.T, p *fixture.Pair, b fixture.Backend) {
	t.Helper()
	const (
		schema = "tuc_acl_scope"
		table  = "tuc_acl_data"
		temp   = "tuc_acl_temp"
		query  = "SELECT * FROM information_schema.triggered_update_columns WHERE event_object_table=$1"
	)
	admin, err := b.DB.Conn(p.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	reader, err := b.DB.Conn(p.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), fixture.Liveness)
		defer cancel()
		if _, err := reader.ExecContext(ctx, "RESET SESSION AUTHORIZATION"); err != nil {
			t.Errorf("reset reader authorization: %v", err)
		}
	}()

	var database, bootstrap string
	if err := admin.QueryRowContext(p.Ctx, "SELECT current_database(), current_user").Scan(&database, &bootstrap); err != nil {
		t.Fatal(err)
	}
	assertIdentity := func(conn *sql.Conn, wantCurrent, wantSession string) {
		t.Helper()
		var current, session string
		if err := conn.QueryRowContext(p.Ctx, "SELECT current_user, session_user").Scan(&current, &session); err != nil {
			t.Fatal(err)
		}
		if current != wantCurrent || session != wantSession {
			t.Fatalf("current_user/session_user = %q/%q, want %q/%q", current, session, wantCurrent, wantSession)
		}
	}
	run := func(conn fixture.Executor, step fixture.Step) {
		t.Helper()
		fixture.RunStep(t, p.Ctx, conn, b.Recorder, step)
	}
	publish := func(statements ...string) {
		t.Helper()
		for _, statement := range statements {
			run(admin, fixture.Exec(statement, 0))
		}
	}
	publish(
		"CREATE ROLE tuc_acl_owner",
		"CREATE ROLE tuc_acl_reader NOINHERIT",
		"CREATE SCHEMA tuc_acl_scope",
		"REVOKE ALL ON SCHEMA tuc_acl_scope FROM PUBLIC, tuc_acl_reader",
		"CREATE TABLE tuc_acl_scope.tuc_acl_data(a integer, b integer, c integer)",
		"ALTER TABLE tuc_acl_scope.tuc_acl_data OWNER TO tuc_acl_owner",
		"REVOKE ALL ON tuc_acl_scope.tuc_acl_data FROM PUBLIC, tuc_acl_owner",
		"CREATE FUNCTION public.tuc_acl_identity() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RETURN NEW; END$$",
	)

	run(reader, fixture.Exec("SET SESSION AUTHORIZATION tuc_acl_reader", 0))
	assertIdentity(reader, "tuc_acl_reader", "tuc_acl_reader")
	stmt, err := reader.PrepareContext(p.Ctx, query)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close()
	held := fixture.HeldStatement{Executor: reader, Statement: stmt, SQL: query}
	types := []string{"NAME", "NAME", "NAME", "NAME", "NAME", "NAME", "NAME"}
	projection := func(relation string, rows ...[]any) fixture.Step {
		s := fixture.Select(query, tucColumns, types, rows, relation)
		s.Bag = true
		return s
	}
	row := func(namespace, trigger, relation, column string) []any {
		return []any{database, namespace, trigger, database, namespace, relation, column}
	}
	check := func(rows ...[]any) {
		t.Helper()
		run(held, projection(table, rows...))
	}
	a := row(schema, "tuc_acl_selected", table, "a")
	bb := row(schema, "tuc_acl_selected", table, "b")
	const onTable = " ON tuc_acl_scope.tuc_acl_data"
	grant := func(right, role string) { publish("GRANT " + right + onTable + " TO " + role) }
	revoke := func(right, role string) { publish("REVOKE " + right + onTable + " FROM " + role) }
	const actor = "tuc_acl_reader"

	check()
	publish("CREATE TRIGGER tuc_acl_selected BEFORE UPDATE OF a,b" + onTable + " FOR EACH ROW EXECUTE FUNCTION public.tuc_acl_identity()")
	check()
	run(reader, projection(table))
	run(reader, fixture.Prepared(projection(table)))

	for _, right := range []string{"SELECT", "TRIGGER", "DELETE", "TRUNCATE", "MAINTAIN"} {
		grant(right, actor)
		check()
		if right == "TRIGGER" {
			run(reader, fixture.Select(
				"SELECT trigger_schema, trigger_name, event_object_table, event_manipulation, action_timing, action_orientation FROM information_schema.triggers WHERE event_object_table=$1",
				[]string{"trigger_schema", "trigger_name", "event_object_table", "event_manipulation", "action_timing", "action_orientation"},
				[]string{"NAME", "NAME", "NAME", "VARCHAR", "VARCHAR", "VARCHAR"},
				[][]any{{schema, "tuc_acl_selected", table, "UPDATE", "BEFORE", "ROW"}}, table,
			))
		}
		revoke(right, actor)
		check()
	}
	for _, right := range []string{"INSERT", "UPDATE", "REFERENCES"} {
		grant(right, actor)
		check(a, bb)
		revoke(right, actor)
		check()
	}

	grant("UPDATE(c)", actor)
	check() // c is not in the trigger's UPDATE OF list.
	grant("UPDATE(a)", actor)
	check(a)
	run(reader, projection(table, a))
	run(reader, fixture.Prepared(projection(table, a)))
	// Metadata is visible without schema USAGE, but ordinary name binding still fails.
	denied := fixture.ControlsReferenceDiagnostic("42501", "permission denied for schema tuc_acl_scope")
	denied.Position = "15"
	s := fixture.ErrorDiagnostic("SELECT * FROM tuc_acl_scope.tuc_acl_data", denied)
	s.SelectRows, s.ErrorStage = true, "execute"
	run(reader, s)
	s.Prepared, s.ErrorStage = true, "prepare"
	run(reader, s)
	grant("REFERENCES(b)", actor)
	check(a, bb)
	revoke("UPDATE(a)", actor)
	check(bb)
	revoke("REFERENCES(b)", actor)
	check()
	revoke("UPDATE(c)", actor)
	grant("INSERT(b)", actor)
	check(bb)
	revoke("INSERT(b)", actor)
	check()
	grant("UPDATE(a)", "PUBLIC")
	check(a)
	revoke("UPDATE(a)", "PUBLIC")
	check()

	// Only the enabled owner role qualifies; implicit membership alone does not.
	publish("GRANT tuc_acl_owner TO tuc_acl_reader WITH INHERIT FALSE, SET TRUE")
	check()
	run(reader, fixture.Exec("SET ROLE tuc_acl_owner", 0))
	assertIdentity(reader, "tuc_acl_owner", "tuc_acl_reader")
	check(a, bb)
	run(reader, fixture.Exec("RESET ROLE", 0))
	assertIdentity(reader, "tuc_acl_reader", "tuc_acl_reader")
	check()
	publish("REVOKE tuc_acl_owner FROM tuc_acl_reader", "GRANT tuc_acl_owner TO tuc_acl_reader WITH INHERIT TRUE, SET TRUE")
	assertIdentity(reader, "tuc_acl_reader", "tuc_acl_reader")
	check(a, bb)
	publish("REVOKE tuc_acl_owner FROM tuc_acl_reader")
	check()

	// The same owner in both physical sessions can see only its own TEMP tuple.
	run(reader, fixture.Exec("RESET SESSION AUTHORIZATION", 0))
	assertIdentity(reader, bootstrap, bootstrap)
	assertIdentity(admin, bootstrap, bootstrap)
	tempNamespace := func(conn *sql.Conn) string {
		t.Helper()
		var namespace string
		if err := conn.QueryRowContext(p.Ctx, "SELECT nspname FROM pg_catalog.pg_namespace WHERE oid=pg_my_temp_schema()").Scan(&namespace); err != nil {
			t.Fatal(err)
		}
		return namespace
	}
	for _, conn := range []*sql.Conn{reader, admin} {
		run(conn, fixture.Exec("CREATE TEMP TABLE tuc_acl_temp(a integer, b integer)", 0))
		run(conn, fixture.Exec("CREATE TRIGGER tuc_acl_temp_selected BEFORE UPDATE OF b ON tuc_acl_temp FOR EACH ROW EXECUTE FUNCTION public.tuc_acl_identity()", 0))
	}
	readerNS, adminNS := tempNamespace(reader), tempNamespace(admin)
	if readerNS == adminNS {
		t.Fatalf("distinct physical sessions share temporary namespace %q", readerNS)
	}
	run(held, projection(temp, row(readerNS, "tuc_acl_temp_selected", temp, "b")))
	run(admin, projection(temp, row(adminNS, "tuc_acl_temp_selected", temp, "b")))
}
