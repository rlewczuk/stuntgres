package reference_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceDblinkExecSignatures(t *testing.T) {
	connectionCase(t, false, func(s *connectionScenario) {
		before := s.provider.OpenCalls()
		s.exec("CREATE ROLE dbc_reader")
		const q = `SELECT p.proargtypes::text AS args, p.prorettype::bigint AS result,
			p.prokind::text AS kind, p.proretset AS sets, p.proisstrict AS strict,
			p.provolatile::text AS volatility, p.proparallel::text AS parallel, p.prosecdef AS definer,
			p.proargnames IS NULL AS unnamed, p.pronargdefaults::integer AS defaults,
			p.prosrc AS symbol, p.probin AS library, l.lanname::text AS language,
			has_function_privilege('dbc_reader',p.oid,'EXECUTE') AS allowed,
			d.objid IS NOT NULL AS installed
		FROM pg_extension e JOIN pg_namespace n ON n.oid=e.extnamespace
		JOIN pg_proc p ON p.pronamespace=n.oid JOIN pg_language l ON l.oid=p.prolang
		LEFT JOIN pg_depend d ON d.objid=p.oid AND d.classid=1255 AND d.refobjid=e.oid
			AND d.refclassid=3079 AND d.objsubid=0 AND d.refobjsubid=0 AND d.deptype='e'
		WHERE e.extname='dblink' AND n.nspname='dbc_ext' AND p.proname='dblink_exec'
		ORDER BY p.pronargs,p.proargtypes::text`
		var rows [][]any
		for _, args := range []string{"25", "25 16", "25 25", "25 25 16"} {
			rows = append(rows, []any{args, int64(25), "f", false, true, "v", "r", false, true, int64(0), "dblink_exec", "$libdir/dblink", "c", true, true})
		}
		s.run(fixture.Select(q,
			[]string{"args", "result", "kind", "sets", "strict", "volatility", "parallel", "definer", "unnamed", "defaults", "symbol", "library", "language", "allowed", "installed"},
			[]string{"TEXT", "INT8", "TEXT", "BOOL", "BOOL", "TEXT", "TEXT", "BOOL", "BOOL", "INT4", "TEXT", "TEXT", "TEXT", "BOOL", "BOOL"}, rows))
		if !s.b.PG {
			s.run(fixture.Select("SELECT count(*) AS n FROM pg_depend d JOIN pg_extension e ON e.oid=d.refobjid WHERE d.refclassid=3079 AND d.deptype='e' AND e.extname='dblink'", []string{"n"}, []string{"INT8"}, [][]any{{int64(26)}}))
		}
		s.run(fixture.Select(`SELECT p.prorettype=t.oid AS result, a.typelem=t.oid AS element
			FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace
			JOIN pg_type t ON t.typnamespace=n.oid AND t.typname='dblink_pkey_results'
			JOIN pg_type a ON a.oid=t.typarray
			WHERE n.nspname='dbc_ext' AND p.proname='dblink_get_pkey' AND p.proargtypes::text='25'`,
			[]string{"result", "element"}, []string{"BOOL", "BOOL"}, [][]any{{true, true}}))

		// These nonnull calls would all fail if preparation or view creation
		// evaluated the function. Describe a held call via its real result cursor.
		const heldSQL = "SELECT dbc_ext.dblink_exec($1::text,$2::text,$3::boolean) AS value"
		if s.prepared {
			held, err := s.c.PrepareContext(s.p.Ctx, heldSQL)
			if err != nil {
				s.t.Fatal("prepare installed overload", err)
			}
			defer held.Close()
			x := fixture.HeldStatement{Executor: s.c, Statement: held, SQL: heldSQL}
			fixture.RunStep(s.t, s.p.Ctx, x, s.b.Recorder, connectionText(heldSQL, nil, "not_a_conninfo", nil, false))
		}
		s.exec("CREATE VIEW dbc_ext.dbe_description AS SELECT dbc_ext.dblink_exec('not_a_conninfo'::text,'not SQL'::text,false) AS value")
		s.run(fixture.Select("SELECT attname::text AS name,atttypid::bigint AS type FROM pg_attribute WHERE attrelid='dbc_ext.dbe_description'::regclass AND attnum>0 AND NOT attisdropped ORDER BY attnum", []string{"name", "type"}, []string{"TEXT", "INT8"}, [][]any{{"value", int64(25)}}))
		if s.provider.OpenCalls() != before {
			s.t.Fatal("install, prepare, describe or view creation opened a transport")
		}
	})
}

func TestReferenceDblinkExecNulls(t *testing.T) {
	connectionCase(t, false, func(s *connectionScenario) {
		before, notices := s.provider.OpenCalls(), len(*s.notices)
		for _, form := range []struct {
			casts, literals []string
			values          []any
		}{
			{[]string{"text"}, []string{"'not SQL'"}, []any{"not SQL"}},
			{[]string{"text", "boolean"}, []string{"'not SQL'", "false"}, []any{"not SQL", false}},
			{[]string{"text", "text"}, []string{"'not_a_conninfo'", "'not SQL'"}, []any{"not_a_conninfo", "not SQL"}},
			{[]string{"text", "text", "boolean"}, []string{"'not_a_conninfo'", "'not SQL'", "false"}, []any{"not_a_conninfo", "not SQL", false}},
		} {
			for null := range form.casts {
				literal, bound := make([]string, len(form.casts)), make([]string, len(form.casts))
				values := append([]any(nil), form.values...)
				values[null] = nil
				for i, cast := range form.casts {
					v := form.literals[i]
					if i == null {
						v = "NULL"
					}
					literal[i] = v + "::" + cast
					bound[i] = fmt.Sprintf("$%d::%s", i+1, cast)
				}
				const call = "SELECT dbc_ext.dblink_exec(%s) AS value"
				s.run(connectionText(fmt.Sprintf(call, strings.Join(literal, ",")), nil))
				s.run(connectionText(fmt.Sprintf(call, strings.Join(bound, ",")), nil, values...))
			}
		}
		s.list()
		s.run(connectionError("SELECT dbc_ext.dblink_exec('not SQL'::text) AS value", "08003", "connection not available"))
		if s.provider.OpenCalls() != before || len(*s.notices) != notices {
			s.t.Fatal("STRICT NULL or missing default opened a transport or emitted a notice")
		}
	})
}

func TestReferenceDblinkExecResolution(t *testing.T) {
	connectionCase(t, false, func(s *connectionScenario) {
		for _, test := range []struct{ sql, signature string }{
			{"dbc_ext.dblink_exec()", "dbc_ext.dblink_exec()"},
			{"dbc_ext.dblink_exec('unused'::text,1)", "dbc_ext.dblink_exec(text, integer)"},
			{"dbc_ext.dblink_exec(sql => 'unused')", "dbc_ext.dblink_exec(sql => unknown)"},
			{"dbc_ext.dblink_exec('unused'::text,fail_on_error => false)", "dbc_ext.dblink_exec(text, fail_on_error => boolean)"},
			{"public.dblink_exec('unused'::text)", "public.dblink_exec(text)"},
		} {
			step := execCatalogAnalysisError("SELECT "+test.sql, "42883", "function "+test.signature+" does not exist")
			step.Diagnostic.Hint = "No function matches the given name and argument types. You might need to add explicit type casts."
			s.run(step)
		}
		for _, test := range []struct{ suffix, message string }{
			{" FILTER (WHERE true)", "FILTER specified, but dbc_ext.dblink_exec is not an aggregate function"},
			{" OVER ()", "OVER specified, but dbc_ext.dblink_exec is not a window function nor an aggregate function"},
		} {
			s.run(execCatalogAnalysisError("SELECT dbc_ext.dblink_exec('unused')"+test.suffix, "42809", test.message))
		}
		notices := len(*s.notices)
		for _, sql := range []string{"'not SQL'", "'not SQL',false"} {
			s.run(connectionError("SELECT dbc_ext.dblink_exec("+sql+") AS value", "08003", "connection not available"))
		}
		for _, sql := range []string{"'missing_name','false'", "'missing_name','not SQL',false"} {
			// The unknown second literal 'false' would also coerce to BOOL;
			// falling through to conninfo proves the two-TEXT winner instead.
			step := connectionError("SELECT dbc_ext.dblink_exec("+sql+") AS value", "08001", "could not establish connection")
			step.Diagnostic.Detail = `missing "=" after "missing_name" in connection info string`
			s.run(step)
		}
		if len(*s.notices) != notices {
			s.t.Fatal("local connection errors emitted a notice")
		}

		s.exec("CREATE FUNCTION public.dblink_exec(text) RETURNS text LANGUAGE SQL AS 'SELECT ''ordinary SQL''::text'")
		defer s.exec("DROP FUNCTION public.dblink_exec(text)")
		s.run(connectionText("SELECT public.dblink_exec('unused'::text) AS value", "ordinary SQL"))
		s.exec("CREATE ROLE dbc_reader")
		s.exec("GRANT USAGE ON SCHEMA dbc_ext TO dbc_reader")
		s.exec("CREATE TEMP TABLE dbc_null_input(v text)")
		fixture.RunStep(s.t, s.p.Ctx, s.c, s.b.Recorder, fixture.Exec("INSERT INTO dbc_null_input VALUES(NULL)", 1))
		s.exec("GRANT SELECT ON dbc_null_input TO dbc_reader")
		const call = "SELECT dbc_ext.dblink_exec('unused'::text,false) AS value"
		const fromNull = "SELECT dbc_ext.dblink_exec(v,false) AS value FROM dbc_null_input"
		s.exec("REVOKE EXECUTE ON FUNCTION dbc_ext.dblink_exec(text,boolean) FROM PUBLIC")
		s.exec("SET SESSION AUTHORIZATION dbc_reader")
		defer s.exec("RESET SESSION AUTHORIZATION")
		s.run(connectionText("SELECT dbc_ext.dblink_exec(NULL::text,false) AS value", nil))
		for _, sql := range []string{call, fromNull} {
			s.run(connectionError(sql, "42501", "permission denied for function dblink_exec"))
		}
		s.exec("RESET SESSION AUTHORIZATION")
		s.exec("GRANT EXECUTE ON FUNCTION dbc_ext.dblink_exec(text,boolean) TO dbc_reader")
		s.exec("SET SESSION AUTHORIZATION dbc_reader")
		s.run(connectionText(fromNull, nil))
		s.run(connectionError(call, "08003", "connection not available"))
		s.exec("RESET SESSION AUTHORIZATION")
		s.exec("REVOKE USAGE ON SCHEMA dbc_ext FROM dbc_reader")
		s.exec("SET SESSION AUTHORIZATION dbc_reader")
		s.run(execCatalogAnalysisError(call, "42501", "permission denied for schema dbc_ext"))
		if s.provider.OpenCalls() != 0 || len(*s.notices) != notices {
			s.t.Fatal("resolution/admission reached transport or emitted a notice")
		}
	})
}

func TestReferenceDblinkExecDefaultACL(t *testing.T) {
	connectionCase(t, false, func(s *connectionScenario) {
		s.exec("CREATE ROLE dbc_reader")
		s.exec("GRANT USAGE ON SCHEMA dbc_ext TO dbc_reader")
		s.run(fixture.Select("SELECT has_function_privilege('dbc_reader','dbc_ext.dblink_exec(text)','EXECUTE') AS allowed",
			[]string{"allowed"}, []string{"BOOL"}, [][]any{{true}}))

		s.exec("DROP EXTENSION dblink")
		// Restore the fixture installer's defaults independently of the caller's
		// session authorization, even if an assertion aborts this leaf.
		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), fixture.Liveness)
			defer cancel()
			if _, err := s.b.DB.ExecContext(ctx, "ALTER DEFAULT PRIVILEGES GRANT EXECUTE ON FUNCTIONS TO PUBLIC"); err != nil {
				s.t.Errorf("restore installer default privileges: %v", err)
			}
		}()
		s.exec("ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON FUNCTIONS FROM PUBLIC")
		s.exec("CREATE EXTENSION dblink SCHEMA dbc_ext")
		s.exec("SET SESSION AUTHORIZATION dbc_reader")
		s.run(fixture.Select("SELECT current_user::text AS caller, has_schema_privilege('dbc_ext','USAGE') AS schema_usage",
			[]string{"caller", "schema_usage"}, []string{"TEXT", "BOOL"}, [][]any{{"dbc_reader", true}}))

		beforeOpen, beforeNotices := s.provider.OpenCalls(), len(*s.notices)
		defer func() {
			if s.provider.OpenCalls() != beforeOpen || len(*s.notices) != beforeNotices {
				s.t.Error("dblink_exec ACL or missing-default lookup reached transport or emitted a notice")
			}
		}()
		const defaultCall = "SELECT dbc_ext.dblink_exec('unused'::text) AS value"
		for _, form := range []struct{ signature, call string }{
			{"text", defaultCall},
			{"text,boolean", "SELECT dbc_ext.dblink_exec('unused'::text,false) AS value"},
			{"text,text", "SELECT dbc_ext.dblink_exec('missing_name'::text,'unused'::text) AS value"},
			{"text,text,boolean", "SELECT dbc_ext.dblink_exec('missing_name'::text,'unused'::text,false) AS value"},
		} {
			s.t.Run(form.signature, func(t *testing.T) {
				leaf := *s
				leaf.t = t
				leaf.run(connectionError(form.call, "42501", "permission denied for function dblink_exec"))
			})
		}
		s.exec("RESET SESSION AUTHORIZATION")
		s.exec("GRANT EXECUTE ON FUNCTION dbc_ext.dblink_exec(text) TO dbc_reader")
		s.exec("SET SESSION AUTHORIZATION dbc_reader")
		s.run(connectionError(defaultCall, "08003", "connection not available"))
	})
}

func execCatalogAnalysisError(q, code, message string) fixture.Step {
	step := connectionError(q, code, message)
	step.Diagnostic.Position, step.ErrorStage = "8", ""
	return step
}
