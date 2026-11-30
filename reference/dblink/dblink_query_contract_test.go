package reference_test

import (
	"database/sql"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceDblinkQuerySignatures(t *testing.T) {
	connectionCase(t, false, func(s *connectionScenario) {
		start, opens := len(*s.notices), s.provider.OpenCalls()
		const catalog = `SELECT p.proargtypes::text AS args,p.prorettype::bigint AS result,
			p.proretset AS sets,p.proisstrict AS strict,p.prosecdef AS definer,
			p.provolatile::text AS volatility,p.proparallel::text AS parallel,p.prosrc AS symbol,
			p.proargnames IS NULL AS unnamed,p.pronargdefaults=0 AS no_defaults,
			p.procost::integer AS cost,p.prorows::integer AS estimated_rows
			FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace
			WHERE n.nspname='dbc_ext' AND p.proname='dblink'
			ORDER BY p.pronargs,p.proargtypes::text`
		s.run(fixture.Select(catalog,
			[]string{"args", "result", "sets", "strict", "definer", "volatility", "parallel", "symbol", "unnamed", "no_defaults", "cost", "estimated_rows"},
			[]string{"TEXT", "INT8", "BOOL", "BOOL", "BOOL", "TEXT", "TEXT", "TEXT", "BOOL", "BOOL", "INT4", "INT4"},
			[][]any{
				{"25", int64(2249), true, true, false, "v", "r", "dblink_record", true, true, int64(1), int64(1000)},
				{"25 16", int64(2249), true, true, false, "v", "r", "dblink_record", true, true, int64(1), int64(1000)},
				{"25 25", int64(2249), true, true, false, "v", "r", "dblink_record", true, true, int64(1), int64(1000)},
				{"25 25 16", int64(2249), true, true, false, "v", "r", "dblink_record", true, true, int64(1), int64(1000)},
			}))

		for _, tc := range []struct {
			call string
			args []any
		}{
			{"NULL::text", nil},
			{"$1::text", []any{nil}},
			{"$1::text,$2::boolean", []any{nil, false}},
			{"$1::text,$2::boolean", []any{"SELECT 1", nil}},
			{"$1::text,$2::text", []any{nil, "SELECT 1"}},
			{"$1::text,$2::text", []any{"unusable conninfo", nil}},
			{"$1::text,$2::text,$3::boolean", []any{nil, "SELECT 1", true}},
			{"$1::text,$2::text,$3::boolean", []any{"unusable conninfo", nil, true}},
			{"$1::text,$2::text,$3::boolean", []any{"unusable conninfo", "SELECT 1", nil}},
		} {
			s.run(fixture.Select("SELECT * FROM dbc_ext.dblink("+tc.call+") AS r(n integer)", []string{"n"}, []string{"INT4"}, nil, tc.args...))
		}
		for _, call := range []string{"'SELECT 1'::text", "'SELECT 1'::text,false"} {
			s.run(connectionError("SELECT * FROM dbc_ext.dblink("+call+") AS r(n integer)", "08003", "connection not available"))
		}
		for _, tc := range []struct{ q, code, message, hint string }{
			{`SELECT * FROM dbc_ext.dblink(NULL::text)`, "42601", `a column definition list is required for functions returning "record"`, ""},
			{`SELECT * FROM dbc_ext.dblink() AS r(n integer)`, "42883", "function dbc_ext.dblink() does not exist", dblinkQuerySignatureHint},
			{`SELECT * FROM dbc_ext.dblink(1) AS r(n integer)`, "42883", "function dbc_ext.dblink(integer) does not exist", dblinkQuerySignatureHint},
		} {
			step := fixture.ImplicitError(tc.q, fixture.Diagnostic{Code: tc.code, Message: tc.message, Hint: tc.hint, Position: "15"})
			step.SelectRows = true
			s.run(step)
		}
		const from = "SELECT * FROM dbc_ext.dblink(NULL::text)"
		for _, tc := range []struct {
			suffix string
			want   fixture.Diagnostic
		}{
			{` AS r(v)`, fixture.Diagnostic{
				Code: "42601", Message: `a column definition list is required for functions returning "record"`, Position: "15",
			}},
			{` AS r(v integer,v integer)`, fixture.Diagnostic{
				Code: "42701", Message: `column name "v" specified more than once`,
			}},
			{` AS r(v anyelement)`, fixture.Diagnostic{
				Code: "42P16", Message: `column "v" has pseudo-type anyelement`,
			}},
			{` WITH ORDINALITY AS r(v integer)`, fixture.Diagnostic{
				Code: "42601", Message: "WITH ORDINALITY cannot be used with a column definition list",
				Hint: "Put the column definition list inside ROWS FROM().", Position: "63",
			}},
		} {
			step := fixture.ImplicitError(from+tc.suffix, tc.want)
			step.SelectRows, step.ErrorStage = true, "execute"
			if s.prepared {
				step.ErrorStage = "prepare"
			}
			s.run(step)
		}
		s.exec("CREATE ROLE dbc_reader")
		s.exec("GRANT USAGE ON SCHEMA dbc_ext TO dbc_reader")
		s.exec("REVOKE EXECUTE ON FUNCTION dbc_ext.dblink(text) FROM PUBLIC")
		s.exec("SET SESSION AUTHORIZATION dbc_reader")
		s.run(connectionError("SELECT * FROM dbc_ext.dblink(NULL::text) AS r(n integer)", "42501", "permission denied for function dblink"))
		s.exec("RESET SESSION AUTHORIZATION")
		if s.provider.OpenCalls() != opens || len(*s.notices) != start {
			s.t.Fatal("declarations, STRICT NULL, or local rejections contacted the endpoint or emitted a notice")
		}
	})
}

const dblinkQuerySignatureHint = "No function matches the given name and argument types. You might need to add explicit type casts."

func TestReferenceDblinkQueryControls(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		const remoteSQL = `SELECT remote_item,remote_value,pg_backend_pid() FROM pg_temp.dbq_control`
		const named = "dbq_control_named"
		seed := func(s *connectionScenario, pid int32) {
			s.remote(nil, pid, `CREATE TEMP TABLE dbq_control(remote_item text,remote_value text);
				INSERT INTO dbq_control VALUES ('(41,)','stored endpoint row')`)
		}
		app, pid := s.open(nil)
		namedApp, namedPID := s.open(new(named))
		seed(s, pid)
		s.run(fixture.Select("SELECT to_regclass('dbq_control') IS NULL AS absent", []string{"absent"}, []string{"BOOL"}, [][]any{{true}}))
		s.exec("CREATE ROLE dbc_owner")
		s.exec("CREATE ROLE dbc_reader")
		s.exec("CREATE SCHEMA dbc_moved")
		s.exec("CREATE TABLE dbc_marker(v integer)")
		s.run(fixture.Exec("INSERT INTO dbc_marker VALUES (73)", 1))
		s.exec("CREATE TYPE dbc_ext.dbq_item AS (n integer,note text)")
		s.exec("CREATE VIEW dbc_ext.dbq_saved AS SELECT * FROM dbc_ext.dblink('" + remoteSQL +
			"') AS r(item dbc_ext.dbq_item,value varchar(24),endpoint_pid integer)")
		s.exec("ALTER FUNCTION dbc_ext.dblink(text) RENAME TO dbq_renamed")
		s.exec("ALTER FUNCTION dbc_ext.dbq_renamed(text) SET SCHEMA dbc_moved")
		s.exec("ALTER FUNCTION dbc_moved.dbq_renamed(text) OWNER TO dbc_owner")
		s.exec("REVOKE EXECUTE ON FUNCTION dbc_moved.dbq_renamed(text) FROM PUBLIC")
		s.exec("GRANT EXECUTE ON FUNCTION dbc_moved.dbq_renamed(text) TO dbc_reader")
		s.exec("ALTER FUNCTION dbc_moved.dbq_renamed(text) SET application_name='dbq_saved_config'")
		s.exec("CREATE FUNCTION dbc_ext.dblink(text) RETURNS text LANGUAGE SQL AS $$SELECT 'ordinary shadow'::text$$")

		const saved = `SELECT (item).n AS n,(item).note AS note,value,endpoint_pid,
			pg_typeof(item)::oid='dbc_ext.dbq_item'::regtype::oid AS nominal FROM dbc_ext.dbq_saved`
		savedRow := func(s *connectionScenario, pid int32) fixture.Step {
			step := fixture.Select(saved, []string{"n", "note", "value", "endpoint_pid", "nominal"},
				[]string{"INT4", "TEXT", "VARCHAR", "INT4", "BOOL"},
				[][]any{{int64(41), nil, "stored endpoint row", int64(pid), true}})
			step.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
				t.Helper()
				columns, err := rows.ColumnTypes()
				if err != nil || len(columns) != 5 {
					t.Fatal("saved dblink result metadata", columns, err)
				}
				fixture.ScalarAssertMetadata(t, s.b.PG, columns)
				if n, known := columns[2].Length(); !known || n != 24 {
					t.Fatalf("saved value length=(%d,%t), want (24,true)", n, known)
				}
			}
			return step
		}
		const dependency = `SELECT count(*) AS n FROM pg_depend d JOIN pg_rewrite rw ON rw.oid=d.objid
			JOIN pg_class v ON v.oid=rw.ev_class JOIN pg_proc p ON p.oid=d.refobjid
			JOIN pg_namespace n ON n.oid=p.pronamespace
			WHERE d.classid=2618 AND d.refclassid=1255 AND v.oid='dbc_ext.dbq_saved'::regclass
			AND n.nspname='dbc_moved' AND p.proname='dbq_renamed' AND p.proargtypes::text='25'`
		const member = `SELECT r.rolname::text AS owner,p.prosrc AS symbol,p.proconfig[1] AS setting,
			has_function_privilege('public',p.oid,'EXECUTE') AS public_execute,
			has_function_privilege('dbc_reader',p.oid,'EXECUTE') AS reader_execute
			FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace JOIN pg_roles r ON r.oid=p.proowner
			JOIN pg_depend d ON d.objid=p.oid AND d.classid=1255 AND d.refclassid=3079 AND d.deptype='e'
			JOIN pg_extension e ON e.oid=d.refobjid
			WHERE e.extname='dblink' AND n.nspname='dbc_moved' AND p.proname='dbq_renamed' AND p.proargtypes::text='25'`
		checkCatalog := func(s *connectionScenario) {
			s.run(fixture.Select(dependency, []string{"n"}, []string{"INT8"}, [][]any{{int64(1)}}))
			s.run(fixture.Select(member, []string{"owner", "symbol", "setting", "public_execute", "reader_execute"},
				[]string{"TEXT", "TEXT", "TEXT", "BOOL", "BOOL"},
				[][]any{{"dbc_owner", "dblink_record", "application_name=dbq_saved_config", false, true}}))
			s.run(fixture.Select("SELECT v FROM dbc_marker", []string{"v"}, []string{"INT4"}, [][]any{{int64(73)}}))
			s.run(fixture.Select("SELECT dbc_ext.dblink('unused') AS value", []string{"value"}, []string{"TEXT"}, [][]any{{"ordinary shadow"}}))
		}
		checkCatalog(s)
		s.run(savedRow(s, pid))
		if s.b.PG {
			s.disconnect(nil, pid)
			s.disconnect(new(named), namedPID)
		} else {
			before := s.activity()
			dump := fixture.ExtensionDump(s.t, s.p.Ctx, s.p.Native)
			s.unchangedActivity(before)
			for _, runtimeName := range []string{app, namedApp, named} {
				if strings.Contains(dump, runtimeName) {
					s.t.Fatal("Dump serialized a live connection identifier", runtimeName)
				}
			}

			raw, target, recorder, provider := connectionDestination(s.t, s.p, fixture.ExternalSQLFixtureVersion, true)
			destination := *s
			destination.c, destination.b.Recorder, destination.provider = target, recorder, provider
			destination.exec("CREATE ROLE dbc_owner")
			destination.exec("CREATE ROLE dbc_reader")
			if err := stuntgres.Restore(s.p.Ctx, raw, strings.NewReader(dump)); err != nil {
				s.t.Fatal("restore into fresh configured destination", err)
			}
			checkCatalog(&destination)
			destination.list()
			destination.run(connectionError(saved, "08003", "connection not available"))
			if provider.OpenCalls() != 0 {
				s.t.Fatal("fresh Restore or metadata checks opened a transport")
			}
			_, freshPID := destination.open(nil)
			if freshPID == pid || freshPID == namedPID {
				s.t.Fatal("fresh destination reused a live source backend", freshPID)
			}
			seed(&destination, freshPID)
			destination.run(savedRow(&destination, freshPID))
			destination.disconnect(nil, freshPID)
			s.unchangedActivity(before)
			s.list(named)
			s.run(savedRow(s, pid))

			before = s.activity()
			if err := stuntgres.Restore(s.p.Ctx, s.p.Native, strings.NewReader(dump+"\nINVALID SQL;")); err == nil {
				s.t.Fatal("malformed Restore succeeded")
			}
			s.unchangedActivity(before)
			s.run(savedRow(s, pid))
			if err := stuntgres.Restore(s.p.Ctx, s.p.Native, strings.NewReader(dump)); err != nil {
				s.t.Fatal(err)
			}
			s.assertClosed(pid)
			s.assertClosed(namedPID)
			s.run(connectionError(saved, "08003", "connection not available"))
			_, pid = s.open(nil)
			seed(s, pid)
			checkCatalog(s)
			kept := savedRow(s, pid)
			var held *sql.Rows
			var err error
			if s.prepared {
				stmt, prepareErr := s.c.PrepareContext(s.p.Ctx, saved)
				if prepareErr != nil {
					s.t.Fatal(prepareErr)
				}
				defer stmt.Close()
				held, err = stmt.QueryContext(s.p.Ctx)
			} else {
				held, err = s.c.QueryContext(s.p.Ctx, saved)
			}
			if err != nil {
				s.t.Fatal(err)
			}
			defer held.Close()
			if err := stuntgres.Reset(s.p.Ctx, s.p.Native); err != nil {
				s.t.Fatal(err)
			}
			s.assertClosed(pid)
			// Closing the physical link cannot invalidate an already materialized result.
			kept.CheckMetadata(s.t, held)
			fixture.ScalarRows(s.t, s.b.PG, held, kept.Columns, kept.Types, kept.Rows, kept.Bag)
			if err := stuntgres.Restore(s.p.Ctx, s.p.Native, strings.NewReader(dump)); err != nil {
				s.t.Fatal(err)
			}
		}
		s.run(connectionError(saved, "08003", "connection not available"))
		_, reopened := s.open(nil)
		if reopened == pid {
			s.t.Fatal("re-established handle reused the closed endpoint backend", pid)
		}
		seed(s, reopened)
		checkCatalog(s)
		s.run(savedRow(s, reopened))
		s.disconnect(nil, reopened)
	})
}
