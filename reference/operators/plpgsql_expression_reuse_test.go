package reference_test

import (
	"database/sql"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

// plReuseText runs a call exactly once: a second execution in the same session
// is a separate observation of the retained expression.
func plReuseText(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, call, want string) {
	t.Helper()
	fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select("SELECT "+call+" AS v", []string{"v"}, []string{"TEXT"}, [][]any{{want}}))
}

// The first analysis of a simple expression chooses its functions for the
// session. Only DISCARD PLANS or a change of a used object selects again.
func TestReferencePLpgSQLExpressionReuse(t *testing.T) {
	plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		userOperatorExec(t, p, b, c,
			"CREATE FUNCTION ov(numeric) RETURNS text AS $$ SELECT 'numeric' $$ LANGUAGE sql",
			"CREATE FUNCTION call_ov() RETURNS text AS $$ DECLARE i int := 1; BEGIN RETURN ov(i); END $$ LANGUAGE plpgsql",
			"CREATE FUNCTION set_ov() RETURNS text AS $$ DECLARE i int := 1; a text[]; BEGIN a[1] := ov(i); RETURN a[1]; END $$ LANGUAGE plpgsql")
		plReuseText(t, p, b, c, "call_ov()", "numeric")
		plReuseText(t, p, b, c, "set_ov()", "numeric")
		userOperatorExec(t, p, b, c, "CREATE FUNCTION ov(int) RETURNS text AS $$ SELECT 'int' $$ LANGUAGE sql")
		plReuseText(t, p, b, c, "call_ov()", "numeric")
		plReuseText(t, p, b, c, "set_ov()", "numeric")
		userOperatorExec(t, p, b, c, "DISCARD PLANS")
		plReuseText(t, p, b, c, "call_ov()", "int")
		plReuseText(t, p, b, c, "set_ov()", "int")
	})
}

// A record field that changed its type is analyzed again and returns its value.
// PostgreSQL rejects it with the number of its datum: the position among all
// variables, fields, INTO rows and CASE values of the body. Both report a
// missing field.
func TestReferencePLpgSQLExpressionReuseRecordShape(t *testing.T) {
	for _, tc := range []struct {
		name, args, declare, call, body string
		value, code, message, context   string
	}{
		{
			name: "assignment", call: "", value: "1z", declare: "DECLARE r record; o text := '';",
			body:    "FOR i IN 1..2 LOOP IF i = 1 THEN SELECT 1 AS x INTO r; ELSE SELECT 'z'::text AS x INTO r; END IF; o := o || r.x; END LOOP; RETURN o;",
			code:    "42804",
			message: "type of parameter 5 (text) does not match that when preparing the plan (integer)",
			context: "at assignment",
		},
		{
			name: "nested_declaration", args: "k int", call: "1", value: "1z", declare: "DECLARE r record; o text := '';",
			body:    "FOR i IN 1..2 LOOP IF i = 1 THEN SELECT 1 AS x INTO r; ELSE SELECT 'z'::text AS x INTO r; END IF; DECLARE v text := r.x; BEGIN o := o || v; END; END LOOP; RETURN o;",
			code:    "42804",
			message: "type of parameter 6 (text) does not match that when preparing the plan (integer)",
			context: "during statement block local variable initialization",
		},
		{
			name: "into_row_and_case", args: "k int", call: "1", value: "1z", declare: "DECLARE r record; v int; w int; o text := '';",
			body:    "FOR i IN 1..2 LOOP SELECT 1, 2 INTO v, w; CASE k WHEN 1 THEN NULL; END CASE; IF i = 1 THEN SELECT 1 AS x INTO r; ELSE SELECT 'z'::text AS x INTO r; END IF; o := o || r.x; END LOOP; RETURN o;",
			code:    "42804",
			message: "type of parameter 10 (text) does not match that when preparing the plan (integer)",
			context: "at assignment",
		},
		{
			name: "output_row", args: "OUT a text, OUT b text", call: "", value: "(z,)", declare: "DECLARE r record;",
			body:    "FOR i IN 1..2 LOOP IF i = 1 THEN SELECT 1 AS x INTO r; ELSE SELECT 'z'::text AS x INTO r; END IF; a := r.x; END LOOP;",
			code:    "42804",
			message: "type of parameter 7 (text) does not match that when preparing the plan (integer)",
			context: "at assignment",
		},
		{
			name: "missing_field", call: "", declare: "DECLARE r record; o text := '';",
			body:    "FOR i IN 1..2 LOOP IF i = 1 THEN SELECT 1 AS x INTO r; ELSE SELECT 1 AS y INTO r; END IF; o := o || r.x; END LOOP; RETURN o;",
			code:    "42703",
			message: `record "r" has no field "x"`,
			context: "at assignment",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
				returns := " RETURNS text"
				identity := "pl_shape()"
				if tc.name == "output_row" {
					returns = ""
				} else if tc.args != "" {
					identity = "pl_shape(integer)"
				}
				userOperatorExec(t, p, b, c, "CREATE FUNCTION pl_shape("+tc.args+")"+returns+" LANGUAGE plpgsql AS $$"+tc.declare+" BEGIN "+tc.body+" END$$")
				want := fixture.ControlsReferenceDiagnostic(tc.code, tc.message)
				want.Context = "PL/pgSQL function " + identity + " line 1 " + tc.context
				step := plReuseStep{call: "pl_shape(" + tc.call + ")::text", want: tc.value, pgFailure: &want}
				if tc.value == "" {
					// The new analysis fails, which adds its context line.
					failure := want
					failure.Context = "PL/pgSQL assignment \"o := o || r.x\"\n" + want.Context
					step.failure = &failure
				}
				plReuseSteps(t, p, b, c, []plReuseStep{step, step})
				plpgsqlValue(t, p, b, c, "SELECT 1 AS v", "INT4", int64(1))
			})
		})
	}
}

func TestReferencePLpgSQLExpressionReuseValues(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup []string
		calls [][2]string
	}{
		{
			name: "moved_field",
			setup: []string{
				"CREATE FUNCTION pl_v() RETURNS text LANGUAGE plpgsql AS $$DECLARE r record; o text := ''; BEGIN FOR i IN 1..2 LOOP IF i = 1 THEN SELECT 1 AS x INTO r; ELSE SELECT 'skip'::text AS y, 2 AS x INTO r; END IF; o := o || r.x; END LOOP; RETURN o; END$$",
			},
			calls: [][2]string{{"pl_v()", "12"}},
		},
		{
			name: "whole_record",
			setup: []string{
				"CREATE FUNCTION pl_v() RETURNS text LANGUAGE plpgsql AS $$DECLARE r record; o text := ''; BEGIN FOR i IN 1..2 LOOP IF i = 1 THEN SELECT 1 AS x INTO r; ELSE SELECT 'z'::text AS y, 2 AS x INTO r; END IF; o := o || r::text; END LOOP; RETURN o; END$$",
			},
			calls: [][2]string{{"pl_v()", "(1)(z,2)"}},
		},
		{
			// An expansion follows the columns of the current record. The
			// catalog change makes PostgreSQL analyze again as well.
			name: "expanded_record",
			setup: []string{
				"CREATE TYPE pl_one AS (x integer)", "CREATE TYPE pl_two AS (x integer, y text)",
				"CREATE FUNCTION pl_v() RETURNS text LANGUAGE plpgsql AS $$DECLARE r record; o text := ''; BEGIN FOR i IN 1..2 LOOP IF i = 1 THEN r := ROW(1)::pl_one; ELSE r := ROW(2, 'z')::pl_two; END IF; o := o || ROW((r).*)::text; GRANT USAGE ON SCHEMA public TO public; END LOOP; RETURN o; END$$",
			},
			calls: [][2]string{{"pl_v()", "(1)(2,z)"}},
		},
		{
			// A temporal literal keeps the value of the first analysis.
			name: "now_literal",
			setup: []string{
				"CREATE FUNCTION pl_v() RETURNS text LANGUAGE plpgsql AS $$BEGIN RETURN 'now'::timestamptz = now(); END$$",
			},
			calls: [][2]string{{"pl_v()", "true"}, {"pl_v()", "false"}, {"pl_v()", "false"}},
		},
		{
			// Analysis belongs to one trigger, not to the shared function.
			name: "trigger_per_table",
			setup: []string{
				"CREATE TABLE pl_t1(x integer)", "CREATE TABLE pl_t2(x text)", "CREATE TABLE pl_log(v text)",
				"CREATE FUNCTION pl_tr() RETURNS trigger LANGUAGE plpgsql AS $$DECLARE v text; BEGIN v := NEW.x; INSERT INTO pl_log VALUES (TG_TABLE_NAME || v); RETURN NEW; END$$",
				"CREATE TRIGGER pl_t1_tr BEFORE INSERT ON pl_t1 FOR EACH ROW EXECUTE FUNCTION pl_tr()",
				"CREATE TRIGGER pl_t2_tr BEFORE INSERT ON pl_t2 FOR EACH ROW EXECUTE FUNCTION pl_tr()",
				"CREATE FUNCTION pl_v() RETURNS text LANGUAGE plpgsql AS $$DECLARE o text; BEGIN FOR i IN 1..2 LOOP INSERT INTO pl_t1 VALUES (i); INSERT INTO pl_t2 VALUES ('a'); END LOOP; SELECT string_agg(v, ',' ORDER BY v) INTO o FROM pl_log; RETURN o; END$$",
			},
			calls: [][2]string{{"pl_v()", "pl_t11,pl_t12,pl_t2a,pl_t2a"}},
		},
		{
			// Subscripts, sources and CASE values are read again each time.
			name: "assignment_values",
			setup: []string{
				"CREATE FUNCTION pl_v() RETURNS text LANGUAGE plpgsql AS $$DECLARE a integer[]; r record; o text := ''; BEGIN FOR i IN 1..3 LOOP a[i] := i * 10; END LOOP; SELECT 0 AS f INTO r; FOR i IN 1..3 LOOP r.f := r.f + a[i]; CASE i WHEN 1 THEN o := o || 'a'; WHEN 2, 3 THEN o := o || 'b'; END CASE; END LOOP; a := '[5:5]={7}'; a[6] := a[5] + 1; RETURN o || r.f || a::text; END$$",
			},
			calls: [][2]string{{"pl_v()", "abb60[5:6]={7,8}"}, {"pl_v()", "abb60[5:6]={7,8}"}},
		},
		{
			name: "recursion",
			setup: []string{
				"CREATE FUNCTION pl_f(n integer) RETURNS numeric LANGUAGE plpgsql AS $$BEGIN IF n < 2 THEN RETURN 1; END IF; RETURN n * pl_f(n - 1); END$$",
			},
			calls: [][2]string{{"pl_f(20)::text", "2432902008176640000"}, {"pl_f(5)::text", "120"}},
		},
		{
			name: "exception_block",
			setup: []string{
				"CREATE FUNCTION pl_v() RETURNS text LANGUAGE plpgsql AS $$DECLARE r text := ''; a integer; BEGIN FOR i IN 0..3 LOOP BEGIN a := 6 / (i - 1); r := r || a || ','; EXCEPTION WHEN division_by_zero THEN r := r || 'x,'; END; END LOOP; RETURN r; END$$",
			},
			calls: [][2]string{{"pl_v()", "-6,x,6,3,"}, {"pl_v()", "-6,x,6,3,"}},
		},
		{
			// A volatile body and a stable callee both see its earlier commands.
			name: "volatile",
			setup: []string{
				"CREATE SEQUENCE pl_sq", "CREATE TABLE pl_rows(v integer)",
				"CREATE FUNCTION pl_count() RETURNS bigint LANGUAGE sql STABLE AS 'SELECT count(*) FROM pl_rows'",
				"CREATE FUNCTION pl_v() RETURNS text LANGUAGE plpgsql AS $$DECLARE r text := ''; BEGIN FOR i IN 1..3 LOOP r := r || nextval('pl_sq') || ':' || pl_count() || ','; INSERT INTO pl_rows VALUES (i); END LOOP; RETURN r; END$$",
			},
			calls: [][2]string{{"pl_v()", "1:0,2:1,3:2,"}, {"pl_v()", "4:3,5:4,6:5,"}},
		},
		{
			// A simple expression leaves the row count of the last command.
			name: "row_count",
			setup: []string{
				"CREATE TABLE pl_rows AS SELECT 1 AS v", "INSERT INTO pl_rows VALUES (2)",
				"CREATE FUNCTION pl_v() RETURNS text LANGUAGE plpgsql AS $$DECLARE n bigint; a integer := 0; o text := ''; BEGIN FOR i IN 1..2 LOOP UPDATE pl_rows SET v = v; a := a + i; GET DIAGNOSTICS n = ROW_COUNT; o := o || n || ','; END LOOP; RETURN o; END$$",
			},
			calls: [][2]string{{"pl_v()", "2,2,"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
				for _, q := range tc.setup {
					if _, err := c.ExecContext(p.Ctx, q); err != nil {
						t.Fatalf("%s: %v", q, err)
					}
				}
				for _, call := range tc.calls {
					plReuseText(t, p, b, c, call[0], call[1])
				}
			})
		})
	}
}

// Whole records and parenthesised selections follow the current type. The catalog
// change between the types makes PostgreSQL analyze again as well.
func TestReferencePLpgSQLExpressionReuseRecordSelection(t *testing.T) {
	for _, tc := range []struct{ name, declare, expression, first, second string }{
		{"field", "DECLARE r record;", "(r).x", "5", "five"},
		{"whole_record", "DECLARE r record;", "r::text", "(5)", "(five)"},
		{"after_cursor", "DECLARE c CURSOR (n integer) FOR SELECT n; r record;", "(r).x", "5", "five"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
				userOperatorExec(t, p, b, c,
					"CREATE TYPE pl_ta AS (x integer)", "CREATE TYPE pl_tb AS (x text)",
					"CREATE FUNCTION pl_v(k integer) RETURNS text LANGUAGE plpgsql AS $$"+tc.declare+" BEGIN IF k = 1 THEN r := ROW(5)::pl_ta; ELSE r := ROW('five')::pl_tb; END IF; RETURN "+tc.expression+"; END$$")
				for range 2 {
					plReuseText(t, p, b, c, "pl_v(1)", tc.first)
					userOperatorExec(t, p, b, c, "GRANT USAGE ON SCHEMA public TO public")
					plReuseText(t, p, b, c, "pl_v(2)", tc.second)
					userOperatorExec(t, p, b, c, "GRANT USAGE ON SCHEMA public TO public")
				}
			})
		})
	}
}

// Every argument type of a record parameter has its own analysis.
func TestReferencePLpgSQLExpressionReuseRecordArgument(t *testing.T) {
	plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		userOperatorExec(t, p, b, c,
			"CREATE TYPE pl_ta AS (x integer)", "CREATE TYPE pl_tb AS (x text)",
			"CREATE FUNCTION pl_arg(k integer, r record) RETURNS text LANGUAGE plpgsql AS $$BEGIN RETURN (r).x; END$$")
		for _, call := range [][2]string{{"pl_ta", "5"}, {"pl_tb", "five"}, {"pl_ta", "5"}} {
			plReuseText(t, p, b, c, "pl_arg(1, ROW('"+call[1]+"')::"+call[0]+")", call[1])
		}
	})
}

// A record holds the base type of a domain over a composite type, so the
// domain and its base type are the same parameter type.
func TestReferencePLpgSQLExpressionReuseRecordDomain(t *testing.T) {
	setup := []string{
		"CREATE TYPE pl_ta AS (x integer)", "CREATE DOMAIN pl_dta AS pl_ta",
		"CREATE TABLE pl_t(id integer, c pl_dta DEFAULT ROW(4))", "DO $$BEGIN INSERT INTO pl_t(id) VALUES (1); END$$",
		"CREATE FUNCTION pl_mk() RETURNS pl_dta LANGUAGE sql AS 'SELECT ROW(3)::pl_dta'",
	}
	const assign = "IF k = 'base' THEN r := ROW(1)::pl_ta; ELSIF k = 'domain' THEN r := ROW(2)::pl_dta; ELSIF k = 'function' THEN r := pl_mk(); ELSE r := (SELECT c FROM pl_t); END IF;"
	for _, tc := range []struct{ name, expression, open, close string }{
		{"whole_record", "r::text", "(", ")"},
		{"field", "(r).x", "", ""},
	} {
		value := func(v string) string { return tc.open + v + tc.close }
		t.Run(tc.name, func(t *testing.T) {
			for _, order := range []struct {
				name, kinds string
				want        []string
			}{
				{"base_first", "base,domain,base", []string{"1", "2", "1"}},
				{"domain_first", "domain,base,domain", []string{"2", "1", "2"}},
				{"function", "base,function,base", []string{"1", "3", "1"}},
				{"column", "base,column,base", []string{"1", "4", "1"}},
			} {
				t.Run(order.name, func(t *testing.T) {
					plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
						userOperatorExec(t, p, b, c, setup...)
						userOperatorExec(t, p, b, c,
							"CREATE FUNCTION pl_loop(kinds text) RETURNS text LANGUAGE plpgsql AS $$DECLARE r record; k text; o text := ''; BEGIN FOREACH k IN ARRAY string_to_array(kinds, ',') LOOP "+assign+" o := o || "+tc.expression+"; END LOOP; RETURN o; END$$",
							"CREATE FUNCTION pl_one(k text) RETURNS text LANGUAGE plpgsql AS $$DECLARE r record; BEGIN "+assign+" RETURN "+tc.expression+"; END$$")
						all := ""
						for i, kind := range strings.Split(order.kinds, ",") {
							all += value(order.want[i])
							plReuseText(t, p, b, c, "pl_one('"+kind+"')", value(order.want[i]))
						}
						plReuseText(t, p, b, c, "pl_loop('"+order.kinds+"')", all)
					})
				})
			}
		})
	}
}
