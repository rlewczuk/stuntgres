package reference_test

import (
	"database/sql"
	"strings"
	"testing"
	"unicode/utf8"

	"stuntgres/reference/fixture"
)

type scalarQueryLoopTargetError struct {
	declarations, beforeLoop, markedTargets string
	code, message                           string
}

func checkScalarQueryLoopTargetError(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, tc scalarQueryLoopTargetError) {
	t.Helper()
	const routine = "ql_scalar_bad"
	prefix := "CREATE FUNCTION ql_scalar_bad() RETURNS void LANGUAGE plpgsql AS $$\n-- é before the target\n<<bb>>\n"
	if tc.declarations != "" {
		prefix += "DECLARE " + tc.declarations + "\n"
	}
	q := prefix + "BEGIN\n  " + tc.beforeLoop + "FOR " + tc.markedTargets + " IN SELECT 1,2 LOOP END LOOP;\nEND bb $$"
	checkScalarQueryLoopTargetDiagnostic(t, p, b, c, q, routine, tc.code, tc.message)
	userOperatorExec(t, p, b, c, "CREATE FUNCTION ql_scalar_bad() RETURNS integer LANGUAGE plpgsql AS $$DECLARE x integer; BEGIN FOR x IN SELECT 7 LOOP END LOOP; RETURN x; END $$")
	plpgsqlValue(t, p, b, c, "SELECT ql_scalar_bad() AS v", "INT4", int64(7))
	userOperatorExec(t, p, b, c, "DROP FUNCTION ql_scalar_bad()")
}

func checkScalarQueryLoopTargetDiagnostic(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, markedSQL, routine, code, message string) {
	t.Helper()
	prefix, suffix, ok := strings.Cut(markedSQL, "|")
	if !ok || suffix == "" || strings.Contains(suffix, "|") {
		t.Fatalf("expected one diagnostic location marker in %q", markedSQL)
	}
	q := prefix + suffix
	want := fixture.ControlsReferenceDiagnostic(code, message)
	leading := len(suffix) - len(strings.TrimLeft(suffix, " \t\r\n"))
	want.Position = fixture.Position(utf8.RuneCountInString(prefix+suffix[:leading]) + 1)
	step := fixture.ErrorDiagnostic(q, want)
	step.ErrorStage = "execute"
	for _, route := range []fixture.Step{step, fixture.Prepared(step)} {
		fixture.RunStep(t, p.Ctx, c, b.Recorder, route)
		if routine != "" {
			plpgsqlValue(t, p, b, c, "SELECT count(*) AS v FROM pg_proc WHERE proname='"+routine+"'", "INT8", int64(0))
		}
	}
}

func TestReferencePLpgSQLQueryLoopsScalarDiagnostics(t *testing.T) {
	t.Run("create_targets", func(t *testing.T) {
		plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			const constant = `variable "n" is declared CONSTANT`
			const unknown = "loop variable of loop over rows must be a record variable or list of scalar variables"
			maxTargets := strings.Repeat("x,", 1023) + "x"
			for _, tc := range []scalarQueryLoopTargetError{
				{"n CONSTANT integer := 42;", "", "|n", "22005", constant},
				{"n CONSTANT integer := 42; x integer;", "", "|n,x", "22005", constant},
				{"n CONSTANT integer := 42; x integer;", "", "x,|n", "22005", constant},
				{"n CONSTANT integer := 42; a ALIAS FOR n;", "", "|a", "22005", constant},
				{"", "", "|gone", "42601", unknown},
				{"", "RETURN; ", "|gone", "42601", unknown},
				{"x integer;", "", "|gone,x", "42601", `"gone" is not a known variable`},
				{"x integer;", "", "x,|gone", "42601", `"gone" is not a known variable`},
				{"", "", "|gone.field", "42601", `"gone.field" is not a known variable`},
				{"x integer;", "", "|x.bad", "42601", `"x.bad" is not a known variable`},
				{"r record; x integer;", "", "r|,x", "42601", `syntax error at or near ","`},
				{"r record; x integer;", "", "x,|r", "42601", `"r" is not a scalar variable`},
				{"a integer[];", "", "a|[1]", "42601", `syntax error at or near "["`},
				{"x integer;", "", maxTargets + "|,x", "54000", "too many INTO variables specified"},
			} {
				checkScalarQueryLoopTargetError(t, p, b, c, tc)
			}
			userOperatorExec(t, p, b, c, "CREATE FUNCTION ql_scalar_max() RETURNS boolean LANGUAGE plpgsql AS $$DECLARE x integer := 90; BEGIN FOR "+maxTargets+" IN SELECT 7 LOOP END LOOP; RETURN x IS NULL AND FOUND; END $$")
			plpgsqlValue(t, p, b, c, "SELECT ql_scalar_max() AS v", "BOOL", true)
		})
	})
	t.Run("keyword_targets", func(t *testing.T) {
		plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			for _, tc := range []scalarQueryLoopTargetError{
				{"x integer;", "", "x,|SliCe", "42601", `syntax error at or near "SliCe"`},
				{"x integer;", "", "x,|\"slice\"", "42601", `"slice" is not a known variable`},
				{"x integer;", "", "|slice,x", "42601", `syntax error at or near "slice"`},
				{"", "", "|slice", "42601", `syntax error at or near "slice"`},
			} {
				checkScalarQueryLoopTargetError(t, p, b, c, tc)
			}
			userOperatorExec(t, p, b, c, `CREATE FUNCTION ql_keyword_target() RETURNS text LANGUAGE plpgsql AS $$DECLARE x integer; slice integer; BEGIN FOR x,slice IN SELECT 1,2 LOOP END LOOP; RETURN x || ':' || slice; END $$`)
			plpgsqlValue(t, p, b, c, "SELECT ql_keyword_target() AS v", "TEXT", "1:2")
		})
	})
	t.Run("incomplete_lists", func(t *testing.T) {
		plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			for _, tc := range []scalarQueryLoopTargetError{
				{"r record;", "", "r|,", "42601", `syntax error at or near ","`},
				{"x integer;", "", "x,|", "42601", `syntax error at or near "IN"`},
				{"x integer; y integer;", "", "x,y,|", "42601", `syntax error at or near "IN"`},
				{"x CONSTANT integer := 42;", "", "|x,", "22005", `variable "x" is declared CONSTANT`},
				{"", "", "|x,", "42601", `"x" is not a known variable`},
				{"x integer;", "", "x,|gone,", "42601", `"gone" is not a known variable`},
			} {
				checkScalarQueryLoopTargetError(t, p, b, c, tc)
			}
		})
	})
	t.Run("field_boundaries", func(t *testing.T) {
		plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			const constant = `variable "r" is declared CONSTANT`
			const dot = `syntax error at or near "."`
			userOperatorExec(t, p, b, c, "CREATE TYPE ql_scalar_const_row AS (relpages integer)")
			for _, tc := range []scalarQueryLoopTargetError{
				{"r record;", "", "r.i.j|.k", "42601", dot},
				{"r record;", "", "bb.r.i /* fourth component */ |.j", "42601", dot},
				{"r record; x integer;", "", "x,|bb.r", "42601", `"bb.r" is not a scalar variable`},
				{"r CONSTANT ql_scalar_const_row := NULL;", "", "|r.relpages", "22005", constant},
				{"r CONSTANT ql_scalar_const_row := NULL; x integer;", "", "x,|r", "22005", constant},
				{"r CONSTANT ql_scalar_const_row := NULL; x integer;", "", "r|,x", "42601", `syntax error at or near ","`},
				{"", "", "x|[1]", "42601", `syntax error at or near "["`},
				{"x integer;", "", "x,|y[1]", "42601", `"y" is not a known variable`},
			} {
				checkScalarQueryLoopTargetError(t, p, b, c, tc)
			}
		})
	})
	t.Run("positional_spelling", func(t *testing.T) {
		const routine = "ql_scalar_zero"
		const unknown = `"$01" is not a known variable`
		for _, tc := range []struct {
			name, targets, message string
		}{
			{"singleton", "|$01", "loop variable of loop over rows must be a record variable or list of scalar variables"},
			{"first", "|$01,x", unknown},
			{"later", "x,|$01", unknown},
		} {
			t.Run(tc.name, func(t *testing.T) {
				plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
					q := "CREATE FUNCTION " + routine + "(integer) RETURNS void LANGUAGE plpgsql AS $$\n-- é before the target\n" +
						"DECLARE x integer; BEGIN FOR " + tc.targets + " IN SELECT 2 LOOP END LOOP; END $$"
					checkScalarQueryLoopTargetDiagnostic(t, p, b, c, q, routine, "42601", tc.message)
				})
			})
		}
	})
	t.Run("reserved_field_component", func(t *testing.T) {
		const routine = "ql_scalar_keyword"
		const body = `$$
-- é before the target
DECLARE r record;
BEGIN
  SELECT 1 AS "null" INTO r;
  FOR r /* gap */ |.null IN SELECT 2 LOOP END LOOP;
END $$`
		for _, tc := range []struct {
			name, prefix, routine string
		}{
			{"create", "CREATE FUNCTION " + routine + "() RETURNS void LANGUAGE plpgsql AS ", routine},
			{"do", "DO ", ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
					checkScalarQueryLoopTargetDiagnostic(t, p, b, c, tc.prefix+body, tc.routine, "42601", `syntax error at or near "."`)
				})
			})
		}
	})
	t.Run("runtime", func(t *testing.T) {
		plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			const forAction = "FOR over SELECT rows"
			unassigned := plpgsqlRuntimeDiagnostic("55000", `record "r" is not assigned yet`, "ql_scalar_unassigned()", forAction)
			unassigned.Detail = "The tuple structure of a not-yet-assigned record is indeterminate."
			conversion := plpgsqlRuntimeDiagnostic("22P02", `invalid input syntax for type integer: "bad"`, "ql_scalar_conversion()", forAction)
			notNull := plpgsqlRuntimeDiagnostic("22004", `null value cannot be assigned to variable "x" declared NOT NULL`, "ql_scalar_notnull()", forAction)
			laterCase := plpgsqlRuntimeDiagnostic("42883", "operator does not exist: integer = boolean", "ql_scalar_case()", "CASE")
			laterCase.Hint = "No operator matches the given name and argument types. You might need to add explicit type casts."
			laterCase.InternalQuery = `"__Case__Variable_3__" IN (true)`
			laterCase.InternalPosition = "24"
			for _, tc := range []struct {
				create, call string
				want         fixture.Diagnostic
			}{
				{
					`CREATE FUNCTION ql_scalar_unassigned() RETURNS integer LANGUAGE plpgsql AS $$DECLARE r record; BEGIN FOR r.i IN SELECT 1 LOOP END LOOP; RETURN 7; END $$`,
					"SELECT ql_scalar_unassigned() AS v", unassigned,
				},
				{
					`CREATE FUNCTION ql_scalar_conversion() RETURNS integer LANGUAGE plpgsql AS $$DECLARE x integer := 90; y integer := 91; BEGIN FOR x,y IN SELECT '7'::text,'bad'::text LOOP END LOOP; RETURN x; END $$`,
					"SELECT ql_scalar_conversion() AS v", conversion,
				},
				{
					`CREATE FUNCTION ql_scalar_notnull() RETURNS integer LANGUAGE plpgsql AS $$DECLARE x integer NOT NULL := 90; BEGIN FOR x IN SELECT 2 WHERE false LOOP END LOOP; RETURN x; END $$`,
					"SELECT ql_scalar_notnull() AS v", notNull,
				},
				{
					`CREATE FUNCTION ql_scalar_case() RETURNS integer LANGUAGE plpgsql AS $$DECLARE x integer; BEGIN FOR x IN SELECT 1 LOOP END LOOP; CASE x WHEN true THEN RETURN 1; ELSE RETURN 2; END CASE; END $$`,
					"SELECT ql_scalar_case() AS v", laterCase,
				},
			} {
				userOperatorExec(t, p, b, c, tc.create)
				plpgsqlError(t, p, c, tc.call, true, tc.want)
			}
			userOperatorExec(t, p, b, c, `CREATE FUNCTION ql_scalar_caught() RETURNS text LANGUAGE plpgsql AS $$
DECLARE x integer := 90; y integer := 91; entered boolean := false;
BEGIN
  FOUND := false;
  BEGIN
    FOR x,y IN SELECT '7'::text,'bad'::text LOOP entered := true; END LOOP;
  EXCEPTION WHEN invalid_text_representation THEN
    RETURN x || ':' || y || ':' || FOUND || ':' || entered;
  END;
  RETURN 'missing conversion failure';
END $$`)
			plpgsqlValue(t, p, b, c, "SELECT ql_scalar_caught() AS v", "TEXT", "7:91:false:false")
		})
	})
}
