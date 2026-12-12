package reference_test

import (
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

const dblinkErrorMsgSQL = "SELECT dbc_ext.dblink_error_message($1::text) AS value"

func TestReferenceDblinkErrorSignatures(t *testing.T) {
	connectionCase(t, false, func(s *connectionScenario) {
		start, opens := len(*s.notices), s.provider.OpenCalls()

		const catalog = `SELECT p.proname::text AS name,p.proargtypes::text AS args,
			p.prorettype::bigint AS result,p.proretset AS sets,p.proisstrict AS strict,
			p.prosecdef AS definer,p.provolatile::text AS volatility,p.proparallel::text AS parallel,
			p.prosrc AS symbol,p.probin AS binary,p.proargnames IS NULL AS unnamed,
			p.pronargdefaults=0 AS no_defaults,p.procost::integer AS cost,
			p.prorows::integer AS estimated_rows,
			has_function_privilege('public',p.oid,'EXECUTE') AS public_execute
			FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace
			WHERE n.nspname='dbc_ext' AND p.proname='dblink_error_message'
			ORDER BY p.pronargs,p.proargtypes::text`
		s.run(fixture.Select(catalog,
			[]string{"name", "args", "result", "sets", "strict", "definer", "volatility", "parallel", "symbol", "binary", "unnamed", "no_defaults", "cost", "estimated_rows", "public_execute"},
			[]string{"TEXT", "TEXT", "INT8", "BOOL", "BOOL", "BOOL", "TEXT", "TEXT", "TEXT", "TEXT", "BOOL", "BOOL", "INT4", "INT4", "BOOL"},
			[][]any{
				{"dblink_error_message", "25", int64(25), false, true, false, "v", "r", "dblink_error_message", "$libdir/dblink", true, true, int64(1), int64(0), true},
			}))

		const owned = `SELECT count(*) AS n
			FROM pg_depend d
			JOIN pg_extension e ON e.oid=d.refobjid
			JOIN pg_proc p ON p.oid=d.objid
			JOIN pg_namespace n ON n.oid=p.pronamespace
			WHERE d.classid=1255 AND d.refclassid=3079 AND d.deptype='e'
			AND e.extname='dblink' AND n.nspname='dbc_ext'
			AND p.proname='dblink_error_message'`
		s.run(fixture.Select(owned, []string{"n"}, []string{"INT8"}, [][]any{{int64(1)}}))

		if !s.b.PG {
			s.run(fixture.Select(
				"SELECT count(*) AS n FROM pg_depend d JOIN pg_extension e ON e.oid=d.refobjid WHERE d.refclassid=3079 AND d.deptype='e' AND e.extname='dblink'",
				[]string{"n"}, []string{"INT8"}, [][]any{{int64(41)}}))
		}

		for _, tc := range []struct{ q, message string }{
			{"SELECT dbc_ext.dblink_error_message()", "function dbc_ext.dblink_error_message() does not exist"},
			{"SELECT dbc_ext.dblink_error_message(1)", "function dbc_ext.dblink_error_message(integer) does not exist"},
			{"SELECT dbc_ext.dblink_error_message('a','b')", "function dbc_ext.dblink_error_message(unknown, unknown) does not exist"},
			{"SELECT dbc_ext.dblink_error_message(connname => 'c')", "function dbc_ext.dblink_error_message(connname => unknown) does not exist"},
		} {
			step := fixture.ImplicitError(tc.q, fixture.Diagnostic{
				Code: "42883", Message: tc.message, Hint: dblinkQuerySignatureHint, Position: "8",
			})
			step.SelectRows = true
			s.run(step)
		}

		for _, tc := range []struct{ q, message string }{
			{"SELECT dbc_ext.dblink_error_message('c') FILTER (WHERE true)", "FILTER specified, but dbc_ext.dblink_error_message is not an aggregate function"},
			{"SELECT dbc_ext.dblink_error_message('c') OVER ()", "OVER specified, but dbc_ext.dblink_error_message is not a window function nor an aggregate function"},
		} {
			step := connectionError(tc.q, "42809", tc.message)
			step.ErrorStage = ""
			step.Diagnostic.Position = "8"
			s.run(step)
		}

		if s.provider.OpenCalls() != opens || len(*s.notices) != start {
			s.t.Fatal("signature/syntax checks contacted the endpoint or emitted a notice")
		}
	})
}

func TestReferenceDblinkErrorNulls(t *testing.T) {
	t.Run("nulls-acl-and-missing", func(t *testing.T) {
		connectionCase(t, false, func(s *connectionScenario) {
			start, opens := len(*s.notices), s.provider.OpenCalls()

			s.run(connectionText("SELECT dbc_ext.dblink_error_message(NULL::text) AS value", nil))
			s.run(connectionText(dblinkErrorMsgSQL, nil, nil))

			s.exec("CREATE TEMP TABLE dbc_err_null_input(v text)")
			defer s.exec("DROP TABLE dbc_err_null_input")
			s.run(fixture.Exec("INSERT INTO dbc_err_null_input VALUES (NULL)", 1))
			s.run(connectionText("SELECT dbc_ext.dblink_error_message(v) AS value FROM dbc_err_null_input", nil))

			missing := fixture.Diagnostic{Code: "08003", Message: `connection "missing" not available`}
			dblinkQueryError(s, dblinkErrorMsgSQL, missing, "missing")
			dblinkQueryError(s, dblinkErrorMsgSQL, fixture.Diagnostic{Code: "08003", Message: `connection "" not available`}, "")

			s.exec("CREATE ROLE dbc_reader")
			s.exec("GRANT USAGE ON SCHEMA dbc_ext TO dbc_reader")
			s.exec("GRANT SELECT ON dbc_err_null_input TO dbc_reader")
			s.exec("REVOKE EXECUTE ON FUNCTION dbc_ext.dblink_error_message(text) FROM PUBLIC")
			s.exec("SET SESSION AUTHORIZATION dbc_reader")
			defer s.exec("RESET SESSION AUTHORIZATION")

			// Constant NULL eliminates a STRICT scalar call during planning,
			// returning typed NULL without EXECUTE admission.
			s.run(connectionText("SELECT dbc_ext.dblink_error_message(NULL::text) AS value", nil))

			// Non-NULL, parameterized, and runtime NULL-column calls reject with 42501.
			for _, tc := range []struct {
				q    string
				args []any
			}{
				{"SELECT dbc_ext.dblink_error_message('missing') AS value", nil},
				{"SELECT dbc_ext.dblink_error_message(v) AS value FROM dbc_err_null_input", nil},
				{dblinkErrorMsgSQL, []any{"missing"}},
			} {
				s.run(connectionError(tc.q, "42501", "permission denied for function dblink_error_message", tc.args...))
			}

			s.exec("RESET SESSION AUTHORIZATION")
			s.exec("GRANT EXECUTE ON FUNCTION dbc_ext.dblink_error_message(text) TO dbc_reader")
			s.exec("REVOKE USAGE ON SCHEMA dbc_ext FROM dbc_reader")
			s.exec("SET SESSION AUTHORIZATION dbc_reader")
			step := connectionError("SELECT dbc_ext.dblink_error_message(NULL::text) AS value", "42501", "permission denied for schema dbc_ext")
			step.ErrorStage = ""
			step.Diagnostic.Position = "8"
			s.run(step)
			s.exec("RESET SESSION AUTHORIZATION")

			if s.provider.OpenCalls() != opens || len(*s.notices) != start {
				s.t.Fatal("STRICT NULL, unknown connection, or ACL denial contacted the endpoint or emitted a notice")
			}
		})
	})

	t.Run("unknown-with-default-and-63-byte-truncation", func(t *testing.T) {
		connectionCase(t, true, func(s *connectionScenario) {
			_, defaultPID := s.open(nil)
			before := s.activity()
			missing := fixture.Diagnostic{Code: "08003", Message: `connection "missing" not available`}
			dblinkQueryError(s, dblinkErrorMsgSQL, missing, "missing")
			s.unchangedActivity(before)
			s.disconnect(nil, defaultPID)

			// 63-byte silent name truncation matches dblink_connect lookup.
			prefix := strings.Repeat("e", 63)
			longA := prefix + "_alpha"
			longB := prefix + "_beta"
			_, namedPID := s.open(new(longA))
			s.run(connectionText(dblinkErrorMsgSQL, "OK", longA))
			s.run(connectionText(dblinkErrorMsgSQL, "OK", longB))
			s.run(connectionText(dblinkErrorMsgSQL, "OK", prefix))
			s.disconnect(new(prefix), namedPID)
			dblinkQueryError(s, dblinkErrorMsgSQL, fixture.Diagnostic{
				Code:    "08003",
				Message: `connection "` + longA + `" not available`,
			}, longA)
		})
	})
}
