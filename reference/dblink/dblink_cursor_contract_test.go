package reference_test

import (
	"fmt"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceDblinkCursorSignatures(t *testing.T) {
	connectionCase(t, false, func(s *connectionScenario) {
		before, notices := s.provider.OpenCalls(), len(*s.notices)
		s.exec("CREATE ROLE dbc_reader")

		const catalog = `SELECT p.proname::text AS name, p.proargtypes::text AS args,
			p.prorettype::bigint AS result, p.prokind::text AS kind, p.proretset AS sets,
			p.proisstrict AS strict, p.provolatile::text AS volatility, p.proparallel::text AS parallel,
			p.prosecdef AS definer, p.proargnames IS NULL AS unnamed, p.pronargdefaults::integer AS defaults,
			p.prosrc AS symbol, p.probin AS library, l.lanname::text AS language,
			p.procost::integer AS cost, p.prorows::integer AS estimated_rows,
			has_function_privilege('dbc_reader',p.oid,'EXECUTE') AS allowed,
			d.objid IS NOT NULL AS installed
		FROM pg_extension e JOIN pg_namespace n ON n.oid=e.extnamespace
		JOIN pg_proc p ON p.pronamespace=n.oid JOIN pg_language l ON l.oid=p.prolang
		LEFT JOIN pg_depend d ON d.objid=p.oid AND d.classid=1255 AND d.refobjid=e.oid
			AND d.refclassid=3079 AND d.objsubid=0 AND d.refobjsubid=0 AND d.deptype='e'
		WHERE e.extname='dblink' AND n.nspname='dbc_ext'
			AND p.proname IN ('dblink_open','dblink_fetch','dblink_close')
		ORDER BY p.proname, p.pronargs, p.proargtypes::text`

		rows := [][]any{
			{"dblink_close", "25", int64(25), "f", false, true, "v", "r", false, true, int64(0), "dblink_close", "$libdir/dblink", "c", int64(1), int64(0), true, true},
			{"dblink_close", "25 16", int64(25), "f", false, true, "v", "r", false, true, int64(0), "dblink_close", "$libdir/dblink", "c", int64(1), int64(0), true, true},
			{"dblink_close", "25 25", int64(25), "f", false, true, "v", "r", false, true, int64(0), "dblink_close", "$libdir/dblink", "c", int64(1), int64(0), true, true},
			{"dblink_close", "25 25 16", int64(25), "f", false, true, "v", "r", false, true, int64(0), "dblink_close", "$libdir/dblink", "c", int64(1), int64(0), true, true},
			{"dblink_fetch", "25 23", int64(2249), "f", true, true, "v", "r", false, true, int64(0), "dblink_fetch", "$libdir/dblink", "c", int64(1), int64(1000), true, true},
			{"dblink_fetch", "25 23 16", int64(2249), "f", true, true, "v", "r", false, true, int64(0), "dblink_fetch", "$libdir/dblink", "c", int64(1), int64(1000), true, true},
			{"dblink_fetch", "25 25 23", int64(2249), "f", true, true, "v", "r", false, true, int64(0), "dblink_fetch", "$libdir/dblink", "c", int64(1), int64(1000), true, true},
			{"dblink_fetch", "25 25 23 16", int64(2249), "f", true, true, "v", "r", false, true, int64(0), "dblink_fetch", "$libdir/dblink", "c", int64(1), int64(1000), true, true},
			{"dblink_open", "25 25", int64(25), "f", false, true, "v", "r", false, true, int64(0), "dblink_open", "$libdir/dblink", "c", int64(1), int64(0), true, true},
			{"dblink_open", "25 25 16", int64(25), "f", false, true, "v", "r", false, true, int64(0), "dblink_open", "$libdir/dblink", "c", int64(1), int64(0), true, true},
			{"dblink_open", "25 25 25", int64(25), "f", false, true, "v", "r", false, true, int64(0), "dblink_open", "$libdir/dblink", "c", int64(1), int64(0), true, true},
			{"dblink_open", "25 25 25 16", int64(25), "f", false, true, "v", "r", false, true, int64(0), "dblink_open", "$libdir/dblink", "c", int64(1), int64(0), true, true},
		}
		s.run(fixture.Select(catalog,
			[]string{"name", "args", "result", "kind", "sets", "strict", "volatility", "parallel", "definer", "unnamed", "defaults", "symbol", "library", "language", "cost", "estimated_rows", "allowed", "installed"},
			[]string{"TEXT", "TEXT", "INT8", "TEXT", "BOOL", "BOOL", "TEXT", "TEXT", "BOOL", "BOOL", "INT4", "TEXT", "TEXT", "TEXT", "INT4", "INT4", "BOOL", "BOOL"},
			rows))

		if !s.b.PG {
			s.run(fixture.Select(
				"SELECT count(*) AS n FROM pg_depend d JOIN pg_extension e ON e.oid=d.refobjid WHERE d.refclassid=3079 AND d.deptype='e' AND e.extname='dblink'",
				[]string{"n"}, []string{"INT8"}, [][]any{{int64(41)}}))
		}

		// Invalid overload arity, types, named arguments and wrong schema.
		for _, tc := range []struct{ call, sig string }{
			{"dbc_ext.dblink_open()", "dbc_ext.dblink_open()"},
			{"dbc_ext.dblink_open('c'::text)", "dbc_ext.dblink_open(text)"},
			{"dbc_ext.dblink_open('c'::text,'SELECT 1'::text,1)", "dbc_ext.dblink_open(text, text, integer)"},
			{"dbc_ext.dblink_open(cursor => 'c', sql => 'SELECT 1')", "dbc_ext.dblink_open(cursor => unknown, sql => unknown)"},
			{"dbc_ext.dblink_close()", "dbc_ext.dblink_close()"},
			{"dbc_ext.dblink_close(1)", "dbc_ext.dblink_close(integer)"},
			{"public.dblink_close('c'::text)", "public.dblink_close(text)"},
		} {
			step := execCatalogAnalysisError("SELECT "+tc.call, "42883", "function "+tc.sig+" does not exist")
			step.Diagnostic.Hint = dblinkQuerySignatureHint
			s.run(step)
		}
		for _, tc := range []struct{ q, sig string }{
			{"SELECT * FROM dbc_ext.dblink_fetch() AS r(n integer)", "dbc_ext.dblink_fetch()"},
			{"SELECT * FROM dbc_ext.dblink_fetch('c'::text) AS r(n integer)", "dbc_ext.dblink_fetch(text)"},
			{"SELECT * FROM dbc_ext.dblink_fetch('c'::text,true) AS r(n integer)", "dbc_ext.dblink_fetch(text, boolean)"},
		} {
			step := fixture.ImplicitError(tc.q, fixture.Diagnostic{
				Code: "42883", Message: "function " + tc.sig + " does not exist",
				Hint: dblinkQuerySignatureHint, Position: "15",
			})
			step.SelectRows = true
			s.run(step)
		}

		// Aggregate/window modifiers rejected on scalar cursor routines.
		for _, tc := range []struct{ call, suffix, msg string }{
			{"dbc_ext.dblink_open('c','SELECT 1')", " FILTER (WHERE true)", "FILTER specified, but dbc_ext.dblink_open is not an aggregate function"},
			{"dbc_ext.dblink_close('c')", " OVER ()", "OVER specified, but dbc_ext.dblink_close is not a window function nor an aggregate function"},
		} {
			s.run(execCatalogAnalysisError("SELECT "+tc.call+tc.suffix, "42809", tc.msg))
		}

		// BOOL vs TEXT overload selection and missing-connection diagnostics (never conninfo fallback).
		for _, tc := range []struct{ q, msg string }{
			{"SELECT dbc_ext.dblink_open('c','SELECT 1') AS value", "connection not available"},
			{"SELECT dbc_ext.dblink_open('c','SELECT 1',false) AS value", "connection not available"},
			{"SELECT dbc_ext.dblink_open('missing','c','false') AS value", `connection "missing" not available`},
			{"SELECT dbc_ext.dblink_open('missing','c','SELECT 1',false) AS value", `connection "missing" not available`},
			{"SELECT dbc_ext.dblink_open('','c','SELECT 1') AS value", `connection "" not available`},
			{"SELECT dbc_ext.dblink_open('host=127.0.0.1 dbname=x','c','SELECT 1',false) AS value", `connection "host=127.0.0.1 dbname=x" not available`},
			{"SELECT * FROM dbc_ext.dblink_fetch('c',1) AS r(n integer)", "connection not available"},
			{"SELECT * FROM dbc_ext.dblink_fetch('c',1,false) AS r(n integer)", "connection not available"},
			{"SELECT * FROM dbc_ext.dblink_fetch('missing','c',1) AS r(n integer)", `connection "missing" not available`},
			{"SELECT * FROM dbc_ext.dblink_fetch('missing','c',1,false) AS r(n integer)", `connection "missing" not available`},
			{"SELECT dbc_ext.dblink_close('c') AS value", "connection not available"},
			{"SELECT dbc_ext.dblink_close('c',false) AS value", "connection not available"},
			{"SELECT dbc_ext.dblink_close('missing','false') AS value", `connection "missing" not available`},
			{"SELECT dbc_ext.dblink_close('missing','c',false) AS value", `connection "missing" not available`},
			{"SELECT dbc_ext.dblink_close('','c') AS value", `connection "" not available`},
		} {
			s.run(connectionError(tc.q, "08003", tc.msg))
		}

		// Record column definition list errors for dblink_fetch.
		const fetchFrom = "SELECT * FROM dbc_ext.dblink_fetch(NULL::text,1)"
		for _, tc := range []struct {
			suffix string
			want   fixture.Diagnostic
		}{
			{"", fixture.Diagnostic{
				Code: "42601", Message: `a column definition list is required for functions returning "record"`, Position: "15",
			}},
			{" AS r(v)", fixture.Diagnostic{
				Code: "42601", Message: `a column definition list is required for functions returning "record"`, Position: "15",
			}},
			{" AS r(v integer,v integer)", fixture.Diagnostic{
				Code: "42701", Message: `column name "v" specified more than once`,
			}},
			{" AS r(v anyelement)", fixture.Diagnostic{
				Code: "42P16", Message: `column "v" has pseudo-type anyelement`,
			}},
			{" WITH ORDINALITY AS r(v integer)", fixture.Diagnostic{
				Code: "42601", Message: "WITH ORDINALITY cannot be used with a column definition list",
				Hint: "Put the column definition list inside ROWS FROM().", Position: "71",
			}},
		} {
			step := fixture.ImplicitError(fetchFrom+tc.suffix, tc.want)
			step.SelectRows, step.ErrorStage = true, "execute"
			if s.prepared {
				step.ErrorStage = "prepare"
			}
			s.run(step)
		}

		// Quiet prepare/describe and view creation without touching any endpoint.
		if s.prepared {
			const heldOpen = "SELECT dbc_ext.dblink_open($1::text,$2::text,$3::text,$4::boolean) AS value"
			held, err := s.c.PrepareContext(s.p.Ctx, heldOpen)
			if err != nil {
				s.t.Fatal("prepare dblink_open", err)
			}
			defer held.Close()
			x := fixture.HeldStatement{Executor: s.c, Statement: held, SQL: heldOpen}
			fixture.RunStep(s.t, s.p.Ctx, x, s.b.Recorder, connectionText(heldOpen, nil, "missing", nil, "SELECT 1", false))
		}
		s.exec("CREATE VIEW dbc_ext.dc_desc AS SELECT * FROM dbc_ext.dblink_fetch('missing','c',1,false) AS r(n integer,v text)")
		s.run(fixture.Select(
			"SELECT attname::text AS name,atttypid::bigint AS type FROM pg_attribute WHERE attrelid='dbc_ext.dc_desc'::regclass AND attnum>0 AND NOT attisdropped ORDER BY attnum",
			[]string{"name", "type"}, []string{"TEXT", "INT8"}, [][]any{{"n", int64(23)}, {"v", int64(25)}}))

		// Ordinary shadow in public does not affect qualified dbc_ext calls.
		s.exec("CREATE FUNCTION public.dblink_close(text) RETURNS text LANGUAGE SQL AS $$SELECT 'shadow close'::text$$")
		defer s.exec("DROP FUNCTION public.dblink_close(text)")
		s.run(connectionText("SELECT public.dblink_close('c'::text) AS value", "shadow close"))

		// EXECUTE ACL checks: constant-folded scalar NULL vs runtime NULL vs SRF NULL vs non-NULL.
		s.exec("GRANT USAGE ON SCHEMA dbc_ext TO dbc_reader")
		s.exec("CREATE TEMP TABLE dbc_null_input(v text)")
		fixture.RunStep(s.t, s.p.Ctx, s.c, s.b.Recorder, fixture.Exec("INSERT INTO dbc_null_input VALUES(NULL)", 1))
		s.exec("GRANT SELECT ON dbc_null_input TO dbc_reader")
		s.exec("REVOKE EXECUTE ON FUNCTION dbc_ext.dblink_open(text,text) FROM PUBLIC")
		s.exec("REVOKE EXECUTE ON FUNCTION dbc_ext.dblink_fetch(text,integer) FROM PUBLIC")
		s.exec("REVOKE EXECUTE ON FUNCTION dbc_ext.dblink_close(text) FROM PUBLIC")
		s.exec("SET SESSION AUTHORIZATION dbc_reader")
		defer s.exec("RESET SESSION AUTHORIZATION")

		s.run(connectionText("SELECT dbc_ext.dblink_open(NULL::text,'SELECT 1'::text) AS value", nil))
		s.run(connectionText("SELECT dbc_ext.dblink_close(NULL::text) AS value", nil))
		s.run(connectionError("SELECT dbc_ext.dblink_open(v,'SELECT 1'::text) AS value FROM dbc_null_input", "42501", "permission denied for function dblink_open"))
		s.run(connectionError("SELECT dbc_ext.dblink_close(v) AS value FROM dbc_null_input", "42501", "permission denied for function dblink_close"))
		s.run(connectionError("SELECT dbc_ext.dblink_open('c','SELECT 1') AS value", "42501", "permission denied for function dblink_open"))
		s.run(connectionError("SELECT * FROM dbc_ext.dblink_fetch(NULL::text,1) AS r(n integer)", "42501", "permission denied for function dblink_fetch"))
		s.run(connectionError("SELECT dbc_ext.dblink_close('c') AS value", "42501", "permission denied for function dblink_close"))

		s.exec("RESET SESSION AUTHORIZATION")
		s.exec("REVOKE USAGE ON SCHEMA dbc_ext FROM dbc_reader")
		s.exec("SET SESSION AUTHORIZATION dbc_reader")
		s.run(execCatalogAnalysisError("SELECT dbc_ext.dblink_close('c')", "42501", "permission denied for schema dbc_ext"))

		if s.provider.OpenCalls() != before || len(*s.notices) != notices {
			s.t.Fatal("declarations, NULLs, or local rejections contacted the endpoint or emitted a notice")
		}
	})
}

func TestReferenceDblinkCursorNulls(t *testing.T) {
	connectionCase(t, false, func(s *connectionScenario) {
		before, notices := s.provider.OpenCalls(), len(*s.notices)

		type nullForm struct {
			fn       string
			srf      bool
			casts    []string
			literals []string
			values   []any
		}
		forms := []nullForm{
			{"dblink_open", false, []string{"text", "text"}, []string{"'c'", "'not SQL'"}, []any{"c", "not SQL"}},
			{"dblink_open", false, []string{"text", "text", "boolean"}, []string{"'c'", "'not SQL'", "false"}, []any{"c", "not SQL", false}},
			{"dblink_open", false, []string{"text", "text", "text"}, []string{"'missing'", "'c'", "'not SQL'"}, []any{"missing", "c", "not SQL"}},
			{"dblink_open", false, []string{"text", "text", "text", "boolean"}, []string{"'missing'", "'c'", "'not SQL'", "false"}, []any{"missing", "c", "not SQL", false}},
			{"dblink_fetch", true, []string{"text", "integer"}, []string{"'c'", "1"}, []any{"c", int64(1)}},
			{"dblink_fetch", true, []string{"text", "integer", "boolean"}, []string{"'c'", "1", "false"}, []any{"c", int64(1), false}},
			{"dblink_fetch", true, []string{"text", "text", "integer"}, []string{"'missing'", "'c'", "1"}, []any{"missing", "c", int64(1)}},
			{"dblink_fetch", true, []string{"text", "text", "integer", "boolean"}, []string{"'missing'", "'c'", "1", "false"}, []any{"missing", "c", int64(1), false}},
			{"dblink_close", false, []string{"text"}, []string{"'c'"}, []any{"c"}},
			{"dblink_close", false, []string{"text", "boolean"}, []string{"'c'", "false"}, []any{"c", false}},
			{"dblink_close", false, []string{"text", "text"}, []string{"'missing'", "'c'"}, []any{"missing", "c"}},
			{"dblink_close", false, []string{"text", "text", "boolean"}, []string{"'missing'", "'c'", "false"}, []any{"missing", "c", false}},
		}

		for _, form := range forms {
			for nullIdx := range form.casts {
				literal := make([]string, len(form.casts))
				bound := make([]string, len(form.casts))
				values := append([]any(nil), form.values...)
				values[nullIdx] = nil
				for i, cast := range form.casts {
					v := form.literals[i]
					if i == nullIdx {
						v = "NULL"
					}
					literal[i] = v + "::" + cast
					bound[i] = fmt.Sprintf("$%d::%s", i+1, cast)
				}
				if form.srf {
					const call = "SELECT * FROM dbc_ext.%s(%s) AS r(n integer)"
					s.run(fixture.Select(fmt.Sprintf(call, form.fn, strings.Join(literal, ",")), []string{"n"}, []string{"INT4"}, nil))
					s.run(fixture.Select(fmt.Sprintf(call, form.fn, strings.Join(bound, ",")), []string{"n"}, []string{"INT4"}, nil, values...))
				} else {
					const call = "SELECT dbc_ext.%s(%s) AS value"
					s.run(connectionText(fmt.Sprintf(call, form.fn, strings.Join(literal, ",")), nil))
					s.run(connectionText(fmt.Sprintf(call, form.fn, strings.Join(bound, ",")), nil, values...))
				}
			}
		}

		if s.provider.OpenCalls() != before || len(*s.notices) != notices {
			s.t.Fatal("STRICT NULL across cursor overloads contacted the endpoint or emitted a notice")
		}
	})
}
