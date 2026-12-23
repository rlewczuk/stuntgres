package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

// plReuseStep is one statement of a session: a command, one TEXT value or a
// failure whose complete diagnostic is given.
type plReuseStep struct {
	exec    string
	call    string
	want    string
	failure *fixture.Diagnostic
	// pgFailure is PostgreSQL's diagnostic where stuntgres still differs and
	// gives want or failure: PostgreSQL rejects a changed record while it keeps
	// its plan, and stuntgres analyzes the expression again.
	pgFailure *fixture.Diagnostic
}

func plReuseFailure(code, message, context string) *fixture.Diagnostic {
	d := fixture.ControlsReferenceDiagnostic(code, message)
	d.Context = context
	return &d
}

func plReuseSteps(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, steps []plReuseStep) {
	t.Helper()
	for _, s := range steps {
		switch {
		case s.exec != "":
			if _, err := c.ExecContext(p.Ctx, s.exec); err != nil {
				t.Fatalf("%s: %v", s.exec, err)
			}
		case s.pgFailure != nil && b.PG:
			plpgsqlError(t, p, c, "SELECT "+s.call+" AS v", true, *s.pgFailure)
		case s.failure != nil:
			plpgsqlError(t, p, c, "SELECT "+s.call+" AS v", true, *s.failure)
		default:
			plReuseText(t, p, b, c, s.call, s.want)
		}
	}
}

// Every change of an object, setting or privilege that an expression uses is
// observed by its next evaluation, between calls and within a running one.
func TestReferencePLpgSQLExpressionInvalidation(t *testing.T) {
	missing := func(name string) *fixture.Diagnostic {
		d := plReuseFailure("42883", "function "+name+"() does not exist", "PL/pgSQL function pl_v() line 1 at RETURN")
		d.Hint = "No function matches the given name and argument types. You might need to add explicit type casts."
		d.InternalPosition, d.InternalQuery = "1", name+"()"
		return d
	}
	dom := plReuseFailure("23514", `value for domain pl_dom violates check constraint "pl_dom_check1"`, "PL/pgSQL function pl_v(integer) line 1 at assignment")
	dom.Schema, dom.DataType, dom.Constraint = "public", "pl_dom", "pl_dom_check1"
	for _, tc := range []struct {
		name  string
		steps []plReuseStep
	}{
		{"replaced_function", []plReuseStep{
			{exec: "CREATE FUNCTION pl_a() RETURNS text LANGUAGE plpgsql AS $$BEGIN RETURN 'one'; END$$"},
			{exec: "CREATE FUNCTION pl_v() RETURNS text LANGUAGE plpgsql AS $$BEGIN RETURN pl_a(); END$$"},
			{call: "pl_v()", want: "one"},
			{exec: "CREATE OR REPLACE FUNCTION pl_a() RETURNS text LANGUAGE plpgsql AS $$BEGIN RETURN 'two'; END$$"},
			{call: "pl_v()", want: "two"},
			{exec: "DROP FUNCTION pl_a()"},
			{call: "pl_v()", failure: missing("pl_a")},
			{exec: "CREATE FUNCTION pl_a() RETURNS integer LANGUAGE sql AS 'SELECT 3'"},
			{call: "pl_v()", want: "3"},
		}},
		{"replaced_operator", []plReuseStep{
			{exec: "CREATE FUNCTION pl_op(integer, integer) RETURNS integer LANGUAGE sql IMMUTABLE AS 'SELECT $1 * 10 + $2'"},
			{exec: "CREATE FUNCTION pl_op2(integer, integer) RETURNS integer LANGUAGE sql IMMUTABLE AS 'SELECT $1 * 100 + $2'"},
			{exec: "CREATE OPERATOR public.### (LEFTARG = integer, RIGHTARG = integer, FUNCTION = pl_op)"},
			{exec: "CREATE FUNCTION pl_v(i integer) RETURNS text LANGUAGE plpgsql AS $$BEGIN RETURN i ### 2; END$$"},
			{call: "pl_v(1)", want: "12"},
			{call: "pl_v(2)", want: "22"},
			{exec: "DROP OPERATOR public.### (integer, integer)"},
			{exec: "CREATE OPERATOR public.### (LEFTARG = integer, RIGHTARG = integer, FUNCTION = pl_op2)"},
			{call: "pl_v(1)", want: "102"},
		}},
		{"search_path", []plReuseStep{
			{exec: "CREATE SCHEMA pl_s1"}, {exec: "CREATE SCHEMA pl_s2"},
			{exec: "CREATE FUNCTION pl_s1.pl_a() RETURNS integer LANGUAGE sql AS 'SELECT 1'"},
			{exec: "CREATE FUNCTION pl_s2.pl_a() RETURNS integer LANGUAGE sql AS 'SELECT 2'"},
			{exec: "CREATE FUNCTION public.pl_v() RETURNS text LANGUAGE plpgsql AS $$BEGIN RETURN pl_a(); END$$"},
			{exec: "CREATE FUNCTION public.pl_w() RETURNS text LANGUAGE plpgsql AS $$DECLARE r text := ''; BEGIN FOR i IN 1..3 LOOP r := r || pl_a(); PERFORM set_config('search_path', 'pl_s2, public', true); END LOOP; RETURN r; END$$"},
			{exec: "SET search_path = pl_s1, public"},
			{call: "pl_v()", want: "1"},
			{exec: "SET search_path = pl_s2, public"},
			{call: "pl_v()", want: "2"},
			{exec: "SET search_path = pl_s1, public"},
			{call: "pl_v()", want: "1"},
			{call: "pl_w()", want: "122"},
			{call: "pl_w()", want: "122"},
			{exec: "RESET search_path"},
		}},
		{"domain", []plReuseStep{
			{exec: "CREATE DOMAIN pl_dom AS integer CHECK (VALUE > 0)"},
			{exec: "CREATE FUNCTION pl_v(i integer) RETURNS text LANGUAGE plpgsql AS $$DECLARE d integer; BEGIN d := i::pl_dom; RETURN d; END$$"},
			{call: "pl_v(5)", want: "5"},
			{call: "pl_v(5)", want: "5"},
			{exec: "ALTER DOMAIN pl_dom ADD CHECK (VALUE < 5)"},
			{call: "pl_v(5)", failure: dom},
			{call: "pl_v(4)", want: "4"},
		}},
		{"enum", []plReuseStep{
			{exec: "CREATE TYPE pl_en AS ENUM ('a')"},
			{exec: "CREATE FUNCTION pl_v(t text) RETURNS text LANGUAGE plpgsql AS $$BEGIN RETURN t::pl_en; END$$"},
			{call: "pl_v('b')", failure: plReuseFailure("22P02", `invalid input value for enum pl_en: "b"`, "PL/pgSQL function pl_v(text) line 1 at RETURN")},
			{call: "pl_v('a')", want: "a"},
			{exec: "ALTER TYPE pl_en ADD VALUE 'b'"},
			{call: "pl_v('b')", want: "b"},
			{exec: "ALTER TYPE pl_en RENAME VALUE 'b' TO 'c'"},
			{call: "pl_v('b')", failure: plReuseFailure("22P02", `invalid input value for enum pl_en: "b"`, "PL/pgSQL function pl_v(text) line 1 at RETURN")},
			{call: "pl_v('c')", want: "c"},
		}},
		{"date_style", []plReuseStep{
			{exec: "CREATE FUNCTION pl_v(d date) RETURNS text LANGUAGE plpgsql AS $$DECLARE r text; BEGIN r := 'on ' || d; RETURN r; END$$"},
			{exec: "CREATE FUNCTION pl_w(t text) RETURNS text LANGUAGE plpgsql AS $$DECLARE d date; BEGIN d := t::date; RETURN to_char(d, 'YYYYMMDD'); END$$"},
			{exec: "SET datestyle = 'ISO, DMY'"},
			{call: "pl_v('2026-12-01')", want: "on 2026-12-01"},
			{call: "pl_w('01/02/2026')", want: "20260201"},
			{exec: "SET datestyle = 'German'"},
			{call: "pl_v('2026-12-01')", want: "on 01.12.2026"},
			{exec: "SET datestyle = 'ISO, MDY'"},
			{call: "pl_w('01/02/2026')", want: "20260102"},
			{exec: "RESET datestyle"},
		}},
		{"float_digits_in_loop", []plReuseStep{
			{exec: "CREATE FUNCTION pl_v() RETURNS text LANGUAGE plpgsql AS $$DECLARE f float8 := 0.1; r text := ''; BEGIN f := f + 0.2; FOR i IN 1..3 LOOP r := r || f::text || ','; PERFORM set_config('extra_float_digits', (1 - i)::text, true); END LOOP; RETURN r; END$$"},
			{call: "pl_v()", want: "0.30000000000000004,0.3,0.3,"},
			{exec: "RESET extra_float_digits"},
			{exec: "DO $$DECLARE f float8 := 0.1; r text := ''; BEGIN f := f + 0.2; FOR i IN 1..3 LOOP r := r || f::text || ','; PERFORM set_config('extra_float_digits', (1 - i)::text, true); END LOOP; PERFORM set_config('pl.v', r, false); END$$"},
			{call: "current_setting('pl.v')", want: "0.30000000000000004,0.3,0.3,"},
		}},
		{"time_zone_in_loop", []plReuseStep{
			{exec: "CREATE FUNCTION pl_v() RETURNS text LANGUAGE plpgsql AS $$DECLARE r text := ''; BEGIN FOR i IN 1..3 LOOP r := r || extract(hour FROM timestamptz '2026-01-01 12:00+00') || ','; PERFORM set_config('timezone', '+0' || i, true); END LOOP; RETURN r; END$$"},
			{exec: "SET timezone = 'UTC'"},
			{call: "pl_v()", want: "12,13,14,"},
			{call: "pl_v()", want: "12,13,14,"},
			{exec: "RESET timezone"},
		}},
		{"redefined_in_loop", []plReuseStep{
			{exec: "CREATE FUNCTION pl_a() RETURNS integer LANGUAGE sql AS 'SELECT 1'"},
			{exec: "CREATE FUNCTION pl_v() RETURNS text LANGUAGE plpgsql AS $$DECLARE r text := ''; BEGIN FOR i IN 1..3 LOOP r := r || pl_a() || ','; IF i = 1 THEN EXECUTE 'CREATE OR REPLACE FUNCTION pl_a() RETURNS integer LANGUAGE sql AS ''SELECT 9'''; END IF; END LOOP; RETURN r; END$$"},
			{call: "pl_v()", want: "1,9,9,"},
			{exec: "BEGIN"},
			{exec: "CREATE OR REPLACE FUNCTION pl_a() RETURNS integer LANGUAGE sql AS 'SELECT 7'"},
			{call: "pl_v()", want: "7,9,9,"},
			{exec: "ROLLBACK"},
			{call: "pl_a()::text", want: "9"},
			{call: "pl_v()", want: "9,9,9,"},
		}},
		{"rolled_back_definition", []plReuseStep{
			{exec: "CREATE FUNCTION pl_a() RETURNS integer LANGUAGE sql AS 'SELECT 1'"},
			{exec: "CREATE FUNCTION pl_v() RETURNS text LANGUAGE plpgsql AS $$BEGIN RETURN pl_a(); END$$"},
			{call: "pl_v()", want: "1"},
			{exec: "BEGIN"},
			{exec: "CREATE OR REPLACE FUNCTION pl_a() RETURNS integer LANGUAGE sql AS 'SELECT 7'"},
			{call: "pl_v()", want: "7"},
			{exec: "ROLLBACK"},
			{call: "pl_v()", want: "1"},
		}},
		{"discard_in_function", []plReuseStep{
			{exec: "CREATE FUNCTION pl_v() RETURNS text LANGUAGE plpgsql AS $$DECLARE r integer := 0; BEGIN FOR i IN 1..3 LOOP r := r + i; EXECUTE 'DISCARD PLANS'; END LOOP; RETURN r; END$$"},
			{call: "pl_v()", want: "6"},
			{exec: "DISCARD PLANS"},
			{call: "pl_v()", want: "6"},
			{exec: "DISCARD ALL"},
			{call: "pl_v()", want: "6"},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "search_path" {
				fixture.SchemaReferenceCleanup(t, "pl_s1", "pl_s2")
			}
			plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
				plReuseSteps(t, p, b, c, tc.steps)
			})
		})
	}
}

// EXECUTE is checked at every evaluation, also of a retained expression.
func TestReferencePLpgSQLExpressionInvalidationPrivilege(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"pl_reuse_role"})
	plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		plReuseSteps(t, p, b, c, []plReuseStep{
			{exec: "CREATE ROLE pl_reuse_role"},
			{exec: "GRANT USAGE ON SCHEMA public TO pl_reuse_role"},
			{exec: "CREATE FUNCTION pl_a() RETURNS integer LANGUAGE plpgsql AS $$BEGIN RETURN 1; END$$"},
			{exec: "CREATE FUNCTION pl_v() RETURNS text LANGUAGE plpgsql AS $$BEGIN RETURN pl_a(); END$$"},
			{exec: "SET ROLE pl_reuse_role"},
			{call: "pl_v()", want: "1"},
			{call: "pl_v()", want: "1"},
			{exec: "RESET ROLE"},
			{exec: "REVOKE EXECUTE ON FUNCTION pl_a() FROM PUBLIC"},
			{exec: "SET ROLE pl_reuse_role"},
			{call: "pl_v()", failure: plReuseFailure("42501", "permission denied for function pl_a", "PL/pgSQL function pl_v() line 1 at RETURN")},
			{exec: "RESET ROLE"},
			{call: "pl_v()", want: "1"},
			{exec: "DROP FUNCTION pl_v(), pl_a()"},
		})
	})
}
