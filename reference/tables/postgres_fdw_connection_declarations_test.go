package reference_test

import (
	"bytes"
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"stuntgres"
	"stuntgres/reference/fixture"
)

const postgresFDWConnectionInstall = "CREATE EXTENSION postgres_fdw WITH SCHEMA pf_helpers"

func postgresFDWConnectionDeclarationScenario(t *testing.T) *fixture.Pair {
	t.Helper()
	provider := &fixture.ExternalSQLProvider{}
	t.Cleanup(func() {
		if n := provider.OpenCalls(); n != 0 {
			t.Errorf("connection routine declarations, calls and controls opened transport %d times", n)
		}
	})
	return fixture.NewScenarioWithDriverConfig(t, func(d *stuntgres.Driver) error {
		return postgresFDWConfigure(d, provider, fixture.ExternalSQLFixtureVersion, false)
	})
}

func postgresFDWConnectionDeclarationEmpty(q string, args ...any) fixture.Step {
	return fixture.Select(q,
		[]string{"server_name", "user_name", "valid", "used_in_xact", "closed", "remote_backend_pid"},
		[]string{"TEXT", "TEXT", "BOOL", "BOOL", "BOOL", "INT4"}, nil, args...)
}

func postgresFDWConnectionDeclarationBool(q string, value any, args ...any) fixture.Step {
	return fixture.Select(q, []string{"value"}, []string{"BOOL"}, [][]any{{value}}, args...)
}

func postgresFDWConnectionDeclarationQueryError(q, code, message string) fixture.Step {
	s := fixture.ImplicitError(q, fixture.Diagnostic{Code: code, Message: message})
	s.SelectRows, s.ErrorStage = true, "execute"
	return s
}

func postgresFDWConnectionDeclarationLookup(q, signature, at string, prepared bool) fixture.Step {
	s := postgresFDWConnectionDeclarationQueryError(q, "42883", "function "+signature+" does not exist")
	s.Diagnostic.Position = fixture.Position(strings.Index(q, at) + 1)
	s.Diagnostic.Hint = "No function matches the given name and argument types. You might need to add explicit type casts."
	if prepared {
		s.ErrorStage = "prepare"
	}
	return s
}

func TestReferencePostgresFDWConnectionDeclarations(t *testing.T) {
	p := postgresFDWConnectionDeclarationScenario(t)
	postgresFDWEach(t, p, func(t *testing.T, _ fixture.Backend, _ *sql.Conn, prepared bool, run func(fixture.Step)) {
		run(fixture.Exec("CREATE SCHEMA pf_helpers", 0))
		run(fixture.Exec("SET search_path=pf_helpers,public", 0))
		missing := func() {
			for _, schema := range []string{"", "pf_helpers."} {
				for _, tc := range []struct{ call, signature string }{
					{"postgres_fdw_get_connections()", "postgres_fdw_get_connections()"},
					{"postgres_fdw_disconnect('absent')", "postgres_fdw_disconnect(unknown)"},
					{"postgres_fdw_disconnect_all()", "postgres_fdw_disconnect_all()"},
				} {
					run(postgresFDWConnectionDeclarationLookup("SELECT "+schema+tc.call, schema+tc.signature, schema+tc.call, prepared))
				}
			}
		}
		missing()
		run(fixture.Exec(postgresFDWConnectionInstall, 0))
		postgresFDWConnectionDeclarationCatalog(run)

		run(fixture.Exec("CREATE SERVER pf_server FOREIGN DATA WRAPPER postgres_fdw", 0))
		run(fixture.Exec("CREATE USER MAPPING FOR CURRENT_USER SERVER pf_server", 0))
		run(fixture.Exec("CREATE FOREIGN DATA WRAPPER pf_alias NO HANDLER NO VALIDATOR", 0))
		run(fixture.Exec("CREATE SERVER pf_rejected FOREIGN DATA WRAPPER pf_alias", 0))
		for _, q := range []string{
			"SELECT * FROM pf_helpers.postgres_fdw_get_connections()",
			"SELECT * FROM postgres_fdw_get_connections()",
			"SELECT * FROM postgres_fdw_get_connections(false)",
			"SELECT * FROM postgres_fdw_get_connections(true)",
			"SELECT * FROM postgres_fdw_get_connections(check_conn => true)",
			`SELECT * FROM postgres_fdw_get_connections("check_conn" => false)`,
			"SELECT * FROM postgres_fdw_get_connections('true')",
			"SELECT * FROM postgres_fdw_get_connections(check_conn => 'false')",
			"SELECT * FROM postgres_fdw_get_connections(NULL::boolean)",
		} {
			run(postgresFDWConnectionDeclarationEmpty(q))
		}
		for _, arg := range []any{false, true, nil} {
			run(postgresFDWConnectionDeclarationEmpty("SELECT * FROM postgres_fdw_get_connections(check_conn => $1::boolean)", arg))
		}
		run(fixture.Select("SELECT postgres_fdw_get_connections(NULL::boolean)", []string{"postgres_fdw_get_connections"}, []string{"RECORD"}, nil))
		run(fixture.Select("SELECT c.remote_backend_pid AS pid,c.server_name AS server,c.closed FROM postgres_fdw_get_connections() AS c",
			[]string{"pid", "server", "closed"}, []string{"INT4", "TEXT", "BOOL"}, nil))
		run(fixture.Select("SELECT * FROM ROWS FROM (postgres_fdw_get_connections(true)) AS c(srv,actor,ok,busy,dead,pid)",
			[]string{"srv", "actor", "ok", "busy", "dead", "pid"}, []string{"TEXT", "TEXT", "BOOL", "BOOL", "BOOL", "INT4"}, nil))
		run(postgresFDWConnectionDeclarationBool("SELECT postgres_fdw_disconnect(NULL::text) AS value", nil))
		run(postgresFDWConnectionDeclarationBool("SELECT postgres_fdw_disconnect($1::text) AS value", nil, nil))
		run(postgresFDWConnectionDeclarationBool("SELECT postgres_fdw_disconnect($1::text) AS value", false, "pf_server"))
		run(postgresFDWConnectionDeclarationBool("SELECT postgres_fdw_disconnect('pf_rejected') AS value", false))
		run(postgresFDWConnectionDeclarationBool("SELECT value FROM postgres_fdw_disconnect('pf_server') AS c(value)", false))
		run(postgresFDWConnectionDeclarationBool("SELECT postgres_fdw_disconnect_all() AS value", false))
		run(postgresFDWConnectionDeclarationBool("SELECT value FROM postgres_fdw_disconnect_all() AS c(value)", false))

		run(postgresFDWConnectionDeclarationQueryError("SELECT postgres_fdw_disconnect('absent')", "42704", `server "absent" does not exist`))
		for _, tc := range []struct{ call, signature string }{
			{"postgres_fdw_get_connections(1)", "postgres_fdw_get_connections(integer)"},
			{"postgres_fdw_get_connections(true,false)", "postgres_fdw_get_connections(boolean, boolean)"},
			{`pf_helpers."postgres_fdw_get_connections"("Unknown Input" => true)`, `pf_helpers.postgres_fdw_get_connections(Unknown Input => boolean)`},
			{"postgres_fdw_disconnect(server_name => 'pf_server')", "postgres_fdw_disconnect(server_name => unknown)"},
		} {
			run(postgresFDWConnectionDeclarationLookup("SELECT "+tc.call, tc.signature, tc.call, prepared))
		}
		q := "SELECT * FROM postgres_fdw_get_connections() AS c(x text)"
		s := postgresFDWConnectionDeclarationQueryError(q, "42601", "a column definition list is redundant for a function with OUT parameters")
		s.Diagnostic.Position = fixture.Position(strings.Index(q, "x text") + 1)
		if prepared {
			s.ErrorStage = "prepare"
		}
		run(s)

		run(fixture.Exec("PREPARE pf_conn_execute(boolean) AS SELECT $1 AS value", 0))
		defer run(fixture.Exec("DEALLOCATE pf_conn_execute", 0))
		q = "EXECUTE pf_conn_execute(pf_helpers.postgres_fdw_get_connections())"
		s = fixture.ImplicitError(q, fixture.Diagnostic{
			Code:     "0A000",
			Message:  "set-returning functions are not allowed in EXECUTE parameters",
			Position: fixture.Position(strings.Index(q, "pf_helpers.") + 1),
		})
		s.ErrorStage = "execute"
		run(s)

		run(fixture.Exec("DROP EXTENSION postgres_fdw CASCADE", 0))
		missing()
	})

	for _, tc := range []struct {
		name, input, call, script, line, statement string
	}{
		{"postgres_fdw_disconnect", "text", "'pf_server'::text", "1.0--1.1", "12", `CREATE FUNCTION postgres_fdw_disconnect (text)
RETURNS bool
AS '$libdir/postgres_fdw'
LANGUAGE C STRICT PARALLEL RESTRICTED`},
		{"postgres_fdw_disconnect_all", "", "", "1.0--1.1", "17", `CREATE FUNCTION postgres_fdw_disconnect_all ()
RETURNS bool
AS '$libdir/postgres_fdw'
LANGUAGE C STRICT PARALLEL RESTRICTED`},
		{"postgres_fdw_get_connections", "boolean", "false", "1.1--1.2", "12", `CREATE FUNCTION postgres_fdw_get_connections (
    IN check_conn boolean DEFAULT false, OUT server_name text,
    OUT user_name text, OUT valid boolean, OUT used_in_xact boolean,
    OUT closed boolean, OUT remote_backend_pid int4)
RETURNS SETOF record
AS '$libdir/postgres_fdw', 'postgres_fdw_get_connections_1_2'
LANGUAGE C STRICT PARALLEL RESTRICTED`},
	} {
		t.Run("collision_"+tc.name, func(t *testing.T) {
			postgresFDWEach(t, p, func(t *testing.T, _ fixture.Backend, c *sql.Conn, _ bool, run func(fixture.Step)) {
				run(fixture.Exec("CREATE SCHEMA pf_helpers", 0))
				name := "pf_helpers." + tc.name
				signature := name + "(" + tc.input + ")"
				run(fixture.Exec("CREATE FUNCTION "+signature+" RETURNS integer LANGUAGE SQL AS 'SELECT 73'", 0))
				var original int64
				if err := c.QueryRowContext(p.Ctx, "SELECT $1::regprocedure::oid::bigint", signature).Scan(&original); err != nil || original <= 0 {
					t.Fatal("preexisting routine identity", original, err)
				}
				s := postgresFDWError(postgresFDWConnectionInstall, "42723", `function "`+tc.name+`" already exists with same argument types`)
				s.Diagnostic.Context = "SQL statement \"" + tc.statement + "\"\nextension script file \"postgres_fdw--" + tc.script + ".sql\", near line " + tc.line
				run(s)
				run(fixture.Select(`SELECT
	(SELECT count(*) FROM pg_extension WHERE extname='postgres_fdw') AS extensions,
	(SELECT count(*) FROM pg_foreign_data_wrapper WHERE fdwname='postgres_fdw') AS wrappers,
	(SELECT count(*) FROM pg_proc WHERE pronamespace='pf_helpers'::regnamespace) AS routines,
	(SELECT count(*) FROM pg_depend WHERE classid=1255 AND refclassid=3079 AND deptype='e' AND objid=$1::oid) AS memberships`,
					[]string{"extensions", "wrappers", "routines", "memberships"}, []string{"INT8", "INT8", "INT8", "INT8"},
					[][]any{{int64(0), int64(0), int64(1), int64(0)}}, original))
				run(fixture.Select("SELECT $1::regprocedure::oid::bigint AS oid,"+name+"("+tc.call+") AS value",
					[]string{"oid", "value"}, []string{"INT8", "INT4"}, [][]any{{original, int64(73)}}, signature))
			})
		})
	}
}

func postgresFDWConnectionDeclarationCatalog(run func(fixture.Step)) {
	q := `SELECT p.proname,n.nspname,p.pronargs,p.proargtypes::text,p.proallargtypes::text,
	p.proargmodes::text,p.proargnames::text,p.pronargdefaults,pg_get_expr(p.proargdefaults,0) AS defaults,
	p.prorettype::int4,p.proretset,p.prorows::int4,p.prokind,p.proisstrict,p.prosecdef,
	p.provolatile,p.proparallel,l.lanname,p.prosrc,p.probin
FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace JOIN pg_language l ON l.oid=p.prolang
JOIN pg_depend d ON d.classid=1255 AND d.objid=p.oid AND d.refclassid=3079 AND d.deptype='e'
JOIN pg_extension e ON e.oid=d.refobjid AND e.extname='postgres_fdw'
WHERE p.proname IN ('postgres_fdw_disconnect','postgres_fdw_disconnect_all','postgres_fdw_get_connections')
ORDER BY p.proname`
	run(fixture.Select(q,
		[]string{"proname", "nspname", "pronargs", "proargtypes", "proallargtypes", "proargmodes", "proargnames", "pronargdefaults", "defaults", "prorettype", "proretset", "prorows", "prokind", "proisstrict", "prosecdef", "provolatile", "proparallel", "lanname", "prosrc", "probin"},
		[]string{"NAME", "NAME", "INT2", "TEXT", "TEXT", "TEXT", "TEXT", "INT2", "TEXT", "INT4", "BOOL", "INT4", "CHAR", "BOOL", "BOOL", "CHAR", "CHAR", "NAME", "TEXT", "TEXT"},
		[][]any{
			{"postgres_fdw_disconnect", "pf_helpers", int64(1), "25", nil, nil, nil, int64(0), nil, int64(16), false, int64(0), "f", true, false, "v", "r", "c", "postgres_fdw_disconnect", "$libdir/postgres_fdw"},
			{"postgres_fdw_disconnect_all", "pf_helpers", int64(0), "", nil, nil, nil, int64(0), nil, int64(16), false, int64(0), "f", true, false, "v", "r", "c", "postgres_fdw_disconnect_all", "$libdir/postgres_fdw"},
			{"postgres_fdw_get_connections", "pf_helpers", int64(1), "16", "{16,25,25,16,16,16,23}", "{i,o,o,o,o,o,o}", "{check_conn,server_name,user_name,valid,used_in_xact,closed,remote_backend_pid}", int64(1), "false", int64(2249), true, int64(1000), "f", true, false, "v", "r", "c", "postgres_fdw_get_connections_1_2", "$libdir/postgres_fdw"},
		}))
	run(fixture.Select(`SELECT p.oid='pf_helpers.postgres_fdw_get_connections(boolean)'::regprocedure AS exact,
	to_regprocedure('pf_helpers.postgres_fdw_get_connections()') IS NULL AS no_zero_input
FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace
WHERE n.nspname='pf_helpers' AND p.proname='postgres_fdw_get_connections'`,
		[]string{"exact", "no_zero_input"}, []string{"BOOL", "BOOL"}, [][]any{{true, true}}))
}

func TestReferencePostgresFDWConnectionIdentity(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"pf_conn_reader"})
	p := postgresFDWConnectionDeclarationScenario(t)
	postgresFDWEach(t, p, func(t *testing.T, b fixture.Backend, c *sql.Conn, prepared bool, run func(fixture.Step)) {
		exec := func(q string) { run(fixture.Exec(q, 0)) }
		exec("CREATE ROLE pf_conn_reader")
		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			for _, q := range []string{"RESET ROLE", "DROP OWNED BY pf_conn_reader CASCADE", "DROP ROLE pf_conn_reader"} {
				if _, err := c.ExecContext(ctx, q); err != nil {
					t.Error(q, err)
				}
			}
		}()
		for _, q := range []string{
			"CREATE SCHEMA pf_helpers",
			"CREATE SCHEMA pf_moved",
			"GRANT USAGE ON SCHEMA pf_helpers,pf_moved,public TO pf_conn_reader",
			postgresFDWConnectionInstall,
			"CREATE SERVER pf_server FOREIGN DATA WRAPPER postgres_fdw",
			"SET search_path=pf_helpers",
			"CREATE VIEW pf_helpers.pf_saved_list AS SELECT * FROM pf_helpers.postgres_fdw_get_connections()",
			"CREATE VIEW pf_helpers.pf_saved_disconnect AS SELECT pf_helpers.postgres_fdw_disconnect('pf_server'::text) AS value",
		} {
			exec(q)
		}

		type routine struct {
			name, input, call, symbol string
			result                    int64
		}
		routines := [3]routine{
			{"pf_helpers.postgres_fdw_get_connections", "boolean", "()", "postgres_fdw_get_connections_1_2", 2249},
			{"pf_helpers.postgres_fdw_disconnect", "text", "('pf_server'::text)", "postgres_fdw_disconnect", 16},
			{"pf_helpers.postgres_fdw_disconnect_all", "", "()", "postgres_fdw_disconnect_all", 16},
		}
		signature := func(r routine) string { return r.name + "(" + r.input + ")" }
		type identity struct {
			oid, owner, extension, result int64
			args, symbol, library         string
			set, ownerIsExtensionOwner    bool
		}
		identities := func() [3]identity {
			t.Helper()
			var found [3]identity
			for i, r := range routines {
				id := &found[i]
				q := `SELECT p.oid::bigint,p.proowner::bigint,e.oid::bigint,p.prorettype::bigint,
	p.proargtypes::text,p.prosrc,p.probin,p.proretset,p.proowner=e.extowner
FROM pg_proc p JOIN pg_depend d ON d.classid=1255 AND d.objid=p.oid AND d.refclassid=3079 AND d.deptype='e'
JOIN pg_extension e ON e.oid=d.refobjid AND e.extname='postgres_fdw'
WHERE p.oid=$1::regprocedure`
				if err := c.QueryRowContext(p.Ctx, q, signature(r)).Scan(&id.oid, &id.owner, &id.extension, &id.result,
					&id.args, &id.symbol, &id.library, &id.set, &id.ownerIsExtensionOwner); err != nil {
					t.Fatal(signature(r), err)
				}
				if id.oid <= 0 || id.owner <= 0 || id.extension <= 0 || id.result != r.result || id.set != (i == 0) ||
					id.args != [3]string{"16", "25", ""}[i] || id.symbol != r.symbol || id.library != "$libdir/postgres_fdw" || !id.ownerIsExtensionOwner {
					t.Fatalf("authentic routine %s has unexpected identity: %+v", signature(r), *id)
				}
			}
			return found
		}
		original := identities()
		checkReader := func(allowed bool) {
			t.Helper()
			exec("SET ROLE pf_conn_reader")
			for i, r := range routines {
				q := "SELECT " + r.name + r.call + " AS value"
				if i == 0 {
					q = "SELECT * FROM " + r.name + r.call
				}
				if !allowed {
					_, label, _ := strings.Cut(r.name, ".")
					run(postgresFDWConnectionDeclarationQueryError(q, "42501", "permission denied for function "+label))
				} else if i == 0 {
					run(postgresFDWConnectionDeclarationEmpty(q))
				} else {
					run(postgresFDWConnectionDeclarationBool(q, false))
				}
			}
			exec("RESET ROLE")
		}
		changeExecute := func(prefix, suffix string) {
			for _, r := range routines {
				exec(prefix + " EXECUTE ON FUNCTION " + signature(r) + suffix)
			}
		}
		checkReader(true)
		changeExecute("REVOKE", " FROM PUBLIC")
		checkReader(false)
		changeExecute("GRANT", " TO pf_conn_reader")
		checkReader(true)
		if got := identities(); got != original {
			t.Fatal("EXECUTE ACL changed authentic routine identity", got, original)
		}

		views := []fixture.Step{
			postgresFDWConnectionDeclarationEmpty("SELECT * FROM pf_helpers.pf_saved_list"),
			postgresFDWConnectionDeclarationBool("SELECT value FROM pf_helpers.pf_saved_disconnect", false),
		}
		var heldViews []fixture.HeldStatement
		for _, s := range views {
			stmt, err := c.PrepareContext(p.Ctx, s.Query)
			if err != nil {
				t.Fatal(err)
			}
			defer stmt.Close()
			heldViews = append(heldViews, fixture.HeldStatement{Executor: c, Statement: stmt, SQL: s.Query})
		}
		checkViews := func() {
			t.Helper()
			for i, s := range views {
				run(s)
				fixture.RunStep(t, p.Ctx, heldViews[i], b.Recorder, s)
			}
		}
		checkViews()
		exec("GRANT SELECT ON pf_helpers.pf_saved_list,pf_helpers.pf_saved_disconnect TO pf_conn_reader")
		exec("REVOKE USAGE ON SCHEMA pf_moved FROM pf_conn_reader")
		exec("ALTER EXTENSION postgres_fdw SET SCHEMA pf_moved")
		exec("SET ROLE pf_conn_reader")
		q := "SELECT * FROM pf_moved.postgres_fdw_get_connections()"
		denied := postgresFDWConnectionDeclarationQueryError(q, "42501", "permission denied for schema pf_moved")
		denied.Diagnostic.Position = fixture.Position(strings.Index(q, "pf_moved.") + 1)
		if prepared {
			denied.ErrorStage = "prepare"
		}
		run(denied)
		checkViews()
		exec("RESET ROLE")
		exec("GRANT USAGE ON SCHEMA pf_moved TO pf_conn_reader")
		checkViews()
		for _, q := range []string{
			"ALTER FUNCTION pf_moved.postgres_fdw_get_connections(boolean) RENAME TO list_connection_state",
			"ALTER FUNCTION pf_moved.postgres_fdw_disconnect(text) RENAME TO close_server_connections",
			"ALTER FUNCTION pf_moved.postgres_fdw_disconnect_all() RENAME TO close_all_connections",
			"ALTER FUNCTION pf_moved.list_connection_state(boolean) SET SCHEMA public",
			"CREATE FUNCTION pf_helpers.postgres_fdw_get_connections(boolean DEFAULT false) RETURNS text LANGUAGE SQL AS 'SELECT ''ordinary shadow''::text'",
			"CREATE FUNCTION pf_helpers.postgres_fdw_disconnect(text) RETURNS boolean LANGUAGE SQL AS 'SELECT true'",
			"CREATE FUNCTION pf_helpers.postgres_fdw_disconnect_all() RETURNS boolean LANGUAGE SQL AS 'SELECT true'",
		} {
			exec(q)
		}
		routines[0].name = "public.list_connection_state"
		routines[1].name = "pf_moved.close_server_connections"
		routines[2].name = "pf_moved.close_all_connections"
		if got := identities(); got != original {
			t.Fatal("relabel substituted authentic routine identity", got, original)
		}
		checkReader(true)
		changeExecute("REVOKE", " FROM pf_conn_reader")
		checkReader(false)
		changeExecute("GRANT", " TO pf_conn_reader")

		checkRelabel := func() {
			t.Helper()
			checkViews()
			checkReader(true)
			run(fixture.Select("SELECT * FROM postgres_fdw_get_connections() AS c(value)", []string{"value"}, []string{"TEXT"}, [][]any{{"ordinary shadow"}}))
			run(postgresFDWConnectionDeclarationBool("SELECT postgres_fdw_disconnect('pf_server') AS value", true))
			run(postgresFDWConnectionDeclarationBool("SELECT postgres_fdw_disconnect_all() AS value", true))
			run(fixture.Select(`SELECT
	pg_get_viewdef('pf_helpers.pf_saved_list'::regclass) LIKE '%public.list_connection_state(%' AS list,
	pg_get_viewdef('pf_helpers.pf_saved_disconnect'::regclass) LIKE '%pf_moved.close_server_connections(%' AS disconnect`,
				[]string{"list", "disconnect"}, []string{"BOOL", "BOOL"}, [][]any{{true, true}}))
			for _, r := range routines {
				run(fixture.Select(`SELECT has_function_privilege('pf_conn_reader',p.oid,'EXECUTE') AS reader_exec,
	EXISTS (SELECT 1 FROM aclexplode(p.proacl) a WHERE a.grantee=0 AND a.privilege_type='EXECUTE') AS public_exec
FROM pg_proc p WHERE p.oid=$1::regprocedure`, []string{"reader_exec", "public_exec"}, []string{"BOOL", "BOOL"}, [][]any{{true, false}}, signature(r)))
			}
		}
		checkRelabel()
		if got := identities(); got != original {
			t.Fatal("relabelled EXECUTE ACL changed authentic routine identity", got, original)
		}
		if b.PG {
			return
		}

		var dump bytes.Buffer
		if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
			t.Fatal(err)
		}
		if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
			t.Fatal(err)
		}
		run(fixture.Select(`SELECT to_regclass('pf_helpers.pf_saved_list') IS NULL AS no_list_view,
	to_regclass('pf_helpers.pf_saved_disconnect') IS NULL AS no_scalar_view,
	to_regprocedure('public.list_connection_state(boolean)') IS NULL AS no_provider_routine`,
			[]string{"no_list_view", "no_scalar_view", "no_provider_routine"}, []string{"BOOL", "BOOL", "BOOL"}, [][]any{{true, true, true}}))
		if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(dump.Bytes())); err != nil {
			t.Fatal(err)
		}
		identities()
		checkRelabel()
	})

	t.Run("ambiguous_replay", func(t *testing.T) {
		postgresFDWEach(t, p, func(t *testing.T, b fixture.Backend, _ *sql.Conn, prepared bool, run func(fixture.Step)) {
			// The ordinary overload predates both views but becomes a lookup
			// candidate only after they capture the installed declaration.
			for _, q := range []string{
				"CREATE SCHEMA pf_helpers",
				postgresFDWConnectionInstall,
				"CREATE FUNCTION pf_helpers.pending_list_overload(check_conn boolean, extra integer DEFAULT 0) RETURNS integer LANGUAGE SQL AS 'SELECT $2'",
				"CREATE VIEW pf_helpers.pf_saved_list AS SELECT * FROM pf_helpers.postgres_fdw_get_connections()",
				"CREATE VIEW pf_helpers.pf_saved_list_explicit AS SELECT * FROM pf_helpers.postgres_fdw_get_connections(true)",
				"CREATE VIEW pf_helpers.pf_saved_list_ordinary AS SELECT pf_helpers.pending_list_overload(true) AS value",
				"ALTER FUNCTION pf_helpers.postgres_fdw_get_connections(boolean) RENAME TO list_connection_state",
				"ALTER FUNCTION pf_helpers.pending_list_overload(boolean, integer) RENAME TO list_connection_state",
			} {
				run(fixture.Exec(q, 0))
			}
			checkStored := func() {
				t.Helper()
				run(postgresFDWConnectionDeclarationEmpty("SELECT * FROM pf_helpers.pf_saved_list"))
				run(postgresFDWConnectionDeclarationEmpty("SELECT * FROM pf_helpers.pf_saved_list_explicit"))
				run(fixture.Select("SELECT * FROM pf_helpers.pf_saved_list_ordinary",
					[]string{"value"}, []string{"INT4"}, [][]any{{int64(0)}}))
				run(fixture.Select("SELECT pf_helpers.list_connection_state(true, 73) AS value",
					[]string{"value"}, []string{"INT4"}, [][]any{{int64(73)}}))
			}
			checkStored()
			if b.PG {
				run(postgresFDWConnectionDeclarationEmpty("SELECT * FROM pf_helpers.list_connection_state()"))
				for _, tc := range []struct{ args, inputs string }{
					{"true", "boolean"},
					{"check_conn => true", "check_conn => boolean"},
				} {
					const name = "pf_helpers.list_connection_state"
					q := "SELECT * FROM " + name + "(" + tc.args + ")"
					s := postgresFDWConnectionDeclarationQueryError(q, "42725", "function "+name+"("+tc.inputs+") is not unique")
					s.Diagnostic.Position = fixture.Position(strings.Index(q, name) + 1)
					s.Diagnostic.Hint = "Could not choose a best candidate function. You might need to add explicit type casts."
					if prepared {
						s.ErrorStage = "prepare"
					}
					run(s)
				}
				return
			}

			var dump bytes.Buffer
			if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
				t.Fatal(err)
			}
			if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
				t.Fatal(err)
			}
			run(fixture.Select(`SELECT to_regclass('pf_helpers.pf_saved_list') IS NULL AS no_default_view,
	to_regclass('pf_helpers.pf_saved_list_explicit') IS NULL AS no_explicit_view,
	to_regprocedure('pf_helpers.list_connection_state(boolean,integer)') IS NULL AS no_overload`,
				[]string{"no_default_view", "no_explicit_view", "no_overload"}, []string{"BOOL", "BOOL", "BOOL"}, [][]any{{true, true, true}}))
			if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(dump.Bytes())); err != nil {
				t.Fatal(err)
			}
			checkStored()
		})
	})
}
