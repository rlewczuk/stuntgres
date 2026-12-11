package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func (s *connectionScenario) asyncInt4(q string, value any, args ...any) fixture.Step {
	step := fixture.Select(q, []string{"value"}, []string{"INT4"}, [][]any{{value}}, args...)
	step.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
		t.Helper()
		m, err := rows.ColumnTypes()
		if err != nil || len(m) != 1 || m[0].Name() != "value" || m[0].DatabaseTypeName() != "INT4" {
			t.Fatal("INT4 descriptor before Next", m, err)
		}
		fixture.ScalarAssertMetadata(t, s.b.PG, m)
	}
	return step
}

func TestReferenceDblinkAsyncSignatures(t *testing.T) {
	connectionCase(t, false, func(s *connectionScenario) {
		start, opens := len(*s.notices), s.provider.OpenCalls()
		s.exec("CREATE ROLE dbc_reader")

		const catalog = `SELECT p.proname::text AS name,p.proargtypes::text AS args,
			p.prorettype::bigint AS result,p.proretset AS sets,p.proisstrict AS strict,
			p.prosecdef AS definer,p.provolatile::text AS volatility,p.proparallel::text AS parallel,
			p.prosrc AS symbol,p.probin AS binary,p.proargnames IS NULL AS unnamed,
			p.pronargdefaults=0 AS no_defaults,p.procost::integer AS cost,
			p.prorows::integer AS estimated_rows,
			has_function_privilege('public',p.oid,'EXECUTE') AS public_execute
			FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace
			WHERE n.nspname='dbc_ext'
			AND p.proname IN ('dblink_send_query','dblink_is_busy','dblink_get_result','dblink_cancel_query')
			ORDER BY p.proname,p.pronargs,p.proargtypes::text`
		s.run(fixture.Select(catalog,
			[]string{"name", "args", "result", "sets", "strict", "definer", "volatility", "parallel", "symbol", "binary", "unnamed", "no_defaults", "cost", "estimated_rows", "public_execute"},
			[]string{"TEXT", "TEXT", "INT8", "BOOL", "BOOL", "BOOL", "TEXT", "TEXT", "TEXT", "TEXT", "BOOL", "BOOL", "INT4", "INT4", "BOOL"},
			[][]any{
				{"dblink_cancel_query", "25", int64(25), false, true, false, "v", "r", "dblink_cancel_query", "$libdir/dblink", true, true, int64(1), int64(0), true},
				{"dblink_get_result", "25", int64(2249), true, true, false, "v", "r", "dblink_get_result", "$libdir/dblink", true, true, int64(1), int64(1000), true},
				{"dblink_get_result", "25 16", int64(2249), true, true, false, "v", "r", "dblink_get_result", "$libdir/dblink", true, true, int64(1), int64(1000), true},
				{"dblink_is_busy", "25", int64(23), false, true, false, "v", "r", "dblink_is_busy", "$libdir/dblink", true, true, int64(1), int64(0), true},
				{"dblink_send_query", "25 25", int64(23), false, true, false, "v", "r", "dblink_send_query", "$libdir/dblink", true, true, int64(1), int64(0), true},
			}))

		const owned = `SELECT count(*) AS n
			FROM pg_depend d
			JOIN pg_extension e ON e.oid=d.refobjid
			JOIN pg_proc p ON p.oid=d.objid
			JOIN pg_namespace n ON n.oid=p.pronamespace
			WHERE d.classid=1255 AND d.refclassid=3079 AND d.deptype='e'
			AND e.extname='dblink' AND n.nspname='dbc_ext'
			AND p.proname IN ('dblink_send_query','dblink_is_busy','dblink_get_result','dblink_cancel_query')`
		s.run(fixture.Select(owned, []string{"n"}, []string{"INT8"}, [][]any{{int64(5)}}))

		if !s.b.PG {
			s.run(fixture.Select(
				"SELECT count(*) AS n FROM pg_depend d JOIN pg_extension e ON e.oid=d.refobjid WHERE d.refclassid=3079 AND d.deptype='e' AND e.extname='dblink'",
				[]string{"n"}, []string{"INT8"}, [][]any{{int64(22)}}))
		}

		for _, tc := range []struct{ q, message, pos string }{
			{"SELECT dbc_ext.dblink_send_query()", "function dbc_ext.dblink_send_query() does not exist", "8"},
			{"SELECT dbc_ext.dblink_send_query('c')", "function dbc_ext.dblink_send_query(unknown) does not exist", "8"},
			{"SELECT dbc_ext.dblink_send_query('c',1)", "function dbc_ext.dblink_send_query(unknown, integer) does not exist", "8"},
			{"SELECT dbc_ext.dblink_send_query(connname => 'c',sql => 'SELECT 1')", "function dbc_ext.dblink_send_query(connname => unknown, sql => unknown) does not exist", "8"},
			{"SELECT dbc_ext.dblink_is_busy()", "function dbc_ext.dblink_is_busy() does not exist", "8"},
			{"SELECT dbc_ext.dblink_is_busy(1)", "function dbc_ext.dblink_is_busy(integer) does not exist", "8"},
			{"SELECT dbc_ext.dblink_is_busy(connname => 'c')", "function dbc_ext.dblink_is_busy(connname => unknown) does not exist", "8"},
			{"SELECT dbc_ext.dblink_cancel_query()", "function dbc_ext.dblink_cancel_query() does not exist", "8"},
			{"SELECT dbc_ext.dblink_cancel_query(1)", "function dbc_ext.dblink_cancel_query(integer) does not exist", "8"},
			{"SELECT dbc_ext.dblink_cancel_query(connname => 'c')", "function dbc_ext.dblink_cancel_query(connname => unknown) does not exist", "8"},
			{"SELECT * FROM dbc_ext.dblink_get_result() AS r(n integer)", "function dbc_ext.dblink_get_result() does not exist", "15"},
			{"SELECT * FROM dbc_ext.dblink_get_result(1) AS r(n integer)", "function dbc_ext.dblink_get_result(integer) does not exist", "15"},
			{"SELECT * FROM dbc_ext.dblink_get_result('c',1) AS r(n integer)", "function dbc_ext.dblink_get_result(unknown, integer) does not exist", "15"},
			{"SELECT * FROM dbc_ext.dblink_get_result(connname => 'c') AS r(n integer)", "function dbc_ext.dblink_get_result(connname => unknown) does not exist", "15"},
		} {
			step := fixture.ImplicitError(tc.q, fixture.Diagnostic{
				Code: "42883", Message: tc.message, Hint: dblinkQuerySignatureHint, Position: tc.pos,
			})
			step.SelectRows = true
			s.run(step)
		}

		for _, tc := range []struct{ q, message string }{
			{"SELECT dbc_ext.dblink_send_query('c','SELECT 1') FILTER (WHERE true)", "FILTER specified, but dbc_ext.dblink_send_query is not an aggregate function"},
			{"SELECT dbc_ext.dblink_send_query('c','SELECT 1') OVER ()", "OVER specified, but dbc_ext.dblink_send_query is not a window function nor an aggregate function"},
			{"SELECT dbc_ext.dblink_is_busy('c') FILTER (WHERE true)", "FILTER specified, but dbc_ext.dblink_is_busy is not an aggregate function"},
			{"SELECT dbc_ext.dblink_is_busy('c') OVER ()", "OVER specified, but dbc_ext.dblink_is_busy is not a window function nor an aggregate function"},
			{"SELECT dbc_ext.dblink_cancel_query('c') FILTER (WHERE true)", "FILTER specified, but dbc_ext.dblink_cancel_query is not an aggregate function"},
			{"SELECT dbc_ext.dblink_cancel_query('c') OVER ()", "OVER specified, but dbc_ext.dblink_cancel_query is not a window function nor an aggregate function"},
		} {
			step := connectionError(tc.q, "42809", tc.message)
			step.ErrorStage = ""
			step.Diagnostic.Position = "8"
			s.run(step)
		}

		const from = "SELECT * FROM dbc_ext.dblink_get_result(NULL::text)"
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
				Hint: "Put the column definition list inside ROWS FROM().", Position: "74",
			}},
		} {
			step := fixture.ImplicitError(from+tc.suffix, tc.want)
			step.SelectRows, step.ErrorStage = true, "execute"
			if s.prepared {
				step.ErrorStage = "prepare"
			}
			s.run(step)
		}

		whereStep := fixture.ImplicitError(
			"SELECT 1 WHERE dbc_ext.dblink_get_result('missing') IS NOT NULL",
			fixture.Diagnostic{Code: "0A000", Message: "set-returning functions are not allowed in WHERE", Position: "16"},
		)
		whereStep.SelectRows = true
		s.run(whereStep)

		if s.provider.OpenCalls() != opens || len(*s.notices) != start {
			s.t.Fatal("signature/syntax checks contacted the endpoint or emitted a notice")
		}
	})
}

func TestReferenceDblinkAsyncNulls(t *testing.T) {
	t.Run("nulls-acl-and-missing", func(t *testing.T) {
		connectionCase(t, false, func(s *connectionScenario) {
			start, opens := len(*s.notices), s.provider.OpenCalls()

			for _, tc := range []struct {
				q    string
				args []any
			}{
				{"SELECT dbc_ext.dblink_send_query(NULL::text,'SELECT 1') AS value", nil},
				{"SELECT dbc_ext.dblink_send_query('missing',NULL::text) AS value", nil},
				{"SELECT dbc_ext.dblink_send_query($1::text,$2::text) AS value", []any{nil, "SELECT 1"}},
				{"SELECT dbc_ext.dblink_send_query($1::text,$2::text) AS value", []any{"missing", nil}},
				{"SELECT dbc_ext.dblink_is_busy(NULL::text) AS value", nil},
				{"SELECT dbc_ext.dblink_is_busy($1::text) AS value", []any{nil}},
			} {
				s.run(s.asyncInt4(tc.q, nil, tc.args...))
			}

			for _, tc := range []struct {
				q    string
				args []any
			}{
				{"SELECT dbc_ext.dblink_cancel_query(NULL::text) AS value", nil},
				{"SELECT dbc_ext.dblink_cancel_query($1::text) AS value", []any{nil}},
			} {
				s.run(connectionText(tc.q, nil, tc.args...))
			}

			for _, tc := range []struct {
				call string
				args []any
			}{
				{"NULL::text", nil},
				{"$1::text", []any{nil}},
				{"NULL::text,true", nil},
				{"'missing',NULL::boolean", nil},
				{"$1::text,$2::boolean", []any{nil, false}},
				{"$1::text,$2::boolean", []any{"missing", nil}},
			} {
				step := fixture.Select("SELECT * FROM dbc_ext.dblink_get_result("+tc.call+") AS r(n integer,label text)",
					[]string{"n", "label"}, []string{"INT4", "TEXT"}, nil, tc.args...)
				step.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
					t.Helper()
					m, err := rows.ColumnTypes()
					if err != nil || len(m) != 2 || m[0].DatabaseTypeName() != "INT4" || m[1].DatabaseTypeName() != "TEXT" {
						t.Fatal("dblink_get_result NULL metadata", m, err)
					}
					fixture.ScalarAssertMetadata(t, s.b.PG, m)
				}
				s.run(step)
			}

			missing := fixture.Diagnostic{Code: "08003", Message: `connection "missing" not available`}
			dblinkQueryError(s, "SELECT dbc_ext.dblink_send_query($1::text,$2::text) AS value", missing, "missing", "SELECT 1")
			dblinkQueryError(s, "SELECT dbc_ext.dblink_is_busy($1::text) AS value", missing, "missing")
			dblinkQueryError(s, "SELECT dbc_ext.dblink_cancel_query($1::text) AS value", missing, "missing")
			dblinkQueryError(s, "SELECT * FROM dbc_ext.dblink_get_result($1::text) AS r(n integer)", missing, "missing")
			dblinkQueryError(s, "SELECT * FROM dbc_ext.dblink_get_result($1::text,$2::boolean) AS r(n integer)", missing, "missing", false)
			dblinkQueryError(s, "SELECT dbc_ext.dblink_get_result($1::text)", missing, "missing")

			s.exec("CREATE ROLE dbc_reader")
			s.exec("GRANT USAGE ON SCHEMA dbc_ext TO dbc_reader")
			s.exec("CREATE TEMP TABLE dbc_async_null_input(v text)")
			defer s.exec("DROP TABLE dbc_async_null_input")
			s.run(fixture.Exec("INSERT INTO dbc_async_null_input VALUES (NULL)", 1))
			s.exec("GRANT SELECT ON dbc_async_null_input TO dbc_reader")
			for _, sig := range []string{
				"dblink_send_query(text,text)",
				"dblink_is_busy(text)",
				"dblink_cancel_query(text)",
				"dblink_get_result(text)",
				"dblink_get_result(text,boolean)",
			} {
				s.exec("REVOKE EXECUTE ON FUNCTION dbc_ext." + sig + " FROM PUBLIC")
			}
			s.exec("SET SESSION AUTHORIZATION dbc_reader")
			defer s.exec("RESET SESSION AUTHORIZATION")
			// Constant NULL eliminates a STRICT scalar call during planning,
			// returning typed NULL without EXECUTE admission.
			s.run(s.asyncInt4("SELECT dbc_ext.dblink_send_query(NULL::text,NULL::text) AS value", nil))
			s.run(s.asyncInt4("SELECT dbc_ext.dblink_is_busy(NULL::text) AS value", nil))
			s.run(connectionText("SELECT dbc_ext.dblink_cancel_query(NULL::text) AS value", nil))
			// Non-NULL, runtime NULL-column, and SRF calls all leave a genuine
			// call that must reject with 42501.
			for _, tc := range []struct {
				q    string
				fn   string
				args []any
			}{
				{"SELECT dbc_ext.dblink_send_query('missing','SELECT 1') AS value", "dblink_send_query", nil},
				{"SELECT dbc_ext.dblink_send_query(v,'SELECT 1') AS value FROM dbc_async_null_input", "dblink_send_query", nil},
				{"SELECT dbc_ext.dblink_send_query($1::text,$2::text) AS value", "dblink_send_query", []any{"missing", "SELECT 1"}},
				{"SELECT dbc_ext.dblink_is_busy('missing') AS value", "dblink_is_busy", nil},
				{"SELECT dbc_ext.dblink_is_busy(v) AS value FROM dbc_async_null_input", "dblink_is_busy", nil},
				{"SELECT dbc_ext.dblink_is_busy($1::text) AS value", "dblink_is_busy", []any{"missing"}},
				{"SELECT dbc_ext.dblink_cancel_query('missing') AS value", "dblink_cancel_query", nil},
				{"SELECT dbc_ext.dblink_cancel_query(v) AS value FROM dbc_async_null_input", "dblink_cancel_query", nil},
				{"SELECT dbc_ext.dblink_cancel_query($1::text) AS value", "dblink_cancel_query", []any{"missing"}},
				{"SELECT * FROM dbc_ext.dblink_get_result(NULL::text) AS r(n integer)", "dblink_get_result", nil},
				{"SELECT * FROM dbc_ext.dblink_get_result($1::text) AS r(n integer)", "dblink_get_result", []any{nil}},
				{"SELECT * FROM dbc_ext.dblink_get_result(NULL::text,NULL::boolean) AS r(n integer)", "dblink_get_result", nil},
				{"SELECT * FROM dbc_ext.dblink_get_result($1::text,$2::boolean) AS r(n integer)", "dblink_get_result", []any{nil, nil}},
			} {
				s.run(connectionError(tc.q, "42501", "permission denied for function "+tc.fn, tc.args...))
			}
			s.exec("RESET SESSION AUTHORIZATION")
			for _, sig := range []string{
				"dblink_send_query(text,text)",
				"dblink_is_busy(text)",
				"dblink_cancel_query(text)",
				"dblink_get_result(text)",
				"dblink_get_result(text,boolean)",
			} {
				s.exec("GRANT EXECUTE ON FUNCTION dbc_ext." + sig + " TO dbc_reader")
			}
			s.exec("REVOKE USAGE ON SCHEMA dbc_ext FROM dbc_reader")
			s.exec("SET SESSION AUTHORIZATION dbc_reader")
			for _, tc := range []struct{ q, pos string }{
				{"SELECT dbc_ext.dblink_send_query(NULL::text,NULL::text) AS value", "8"},
				{"SELECT dbc_ext.dblink_is_busy(NULL::text) AS value", "8"},
				{"SELECT dbc_ext.dblink_cancel_query(NULL::text) AS value", "8"},
				{"SELECT * FROM dbc_ext.dblink_get_result(NULL::text) AS r(n integer)", "15"},
			} {
				step := connectionError(tc.q, "42501", "permission denied for schema dbc_ext")
				step.ErrorStage = ""
				step.Diagnostic.Position = tc.pos
				s.run(step)
			}
			s.exec("RESET SESSION AUTHORIZATION")

			if s.provider.OpenCalls() != opens || len(*s.notices) != start {
				s.t.Fatal("STRICT NULL, unknown connection, or ACL denial contacted the endpoint or emitted a notice")
			}
		})
	})

	t.Run("unknown-with-default-connection", func(t *testing.T) {
		connectionCase(t, true, func(s *connectionScenario) {
			_, defaultPID := s.open(nil)
			before := s.activity()
			missing := fixture.Diagnostic{Code: "08003", Message: `connection "missing" not available`}
			dblinkQueryError(s, "SELECT dbc_ext.dblink_send_query($1::text,$2::text) AS value", missing, "missing", "SELECT 1")
			dblinkQueryError(s, "SELECT dbc_ext.dblink_is_busy($1::text) AS value", missing, "missing")
			dblinkQueryError(s, "SELECT dbc_ext.dblink_cancel_query($1::text) AS value", missing, "missing")
			dblinkQueryError(s, "SELECT * FROM dbc_ext.dblink_get_result($1::text) AS r(n integer)", missing, "missing")
			dblinkQueryError(s, "SELECT * FROM dbc_ext.dblink_get_result($1::text,$2::boolean) AS r(n integer)", missing, "missing", false)
			s.unchangedActivity(before)
			s.disconnect(nil, defaultPID)
		})
	})
}
