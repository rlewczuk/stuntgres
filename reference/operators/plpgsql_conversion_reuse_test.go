package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

// A value converted to a type whose input reads the catalog resolves its names
// on every call, also when the expression itself needs no new analysis.
func TestReferencePLpgSQLConversionCatalogInput(t *testing.T) {
	for _, tc := range []struct {
		name, args, returns, body, call, want string
	}{
		{name: "literal", returns: "text", want: "integer",
			body: "DECLARE r regtype; o text; BEGIN r := 'int4'; o := r; RETURN o; END"},
		{name: "variable", args: "v text", call: "'pg_class'", returns: "text", want: "pg_class",
			body: "DECLARE r regclass; BEGIN r := v; RETURN r; END"},
		{name: "return", returns: "regclass", want: "pg_class",
			body: "BEGIN RETURN 'pg_class'; END"},
		{name: "initializer", returns: "text", want: "pg_class",
			body: "DECLARE r regclass := 'pg_class'; BEGIN RETURN r; END"},
		{name: "output", args: "OUT a regtype, OUT b regrole", returns: "record", want: "(integer,pg_monitor)",
			body: "BEGIN a := 'int4'; b := 'pg_monitor'; END"},
		{name: "scalar_types", returns: "text", want: `now,"abs(integer)",||/,"+(integer,integer)",simple,simple,public,"""C"""`,
			body: `DECLARE a regproc; b regprocedure; c regoper; d regoperator; e regconfig; f regdictionary; g regnamespace; h regcollation; BEGIN a := 'now'; b := 'abs(int4)'; c := '||/'; d := '+(int4,int4)'; e := 'simple'; f := 'simple'; g := 'public'; h := '"C"'; RETURN trim(row(a, b, c, d, e, f, g, h)::text, '()'); END`},
		{name: "array", returns: "text", want: "{pg_class,pg_type}",
			body: "DECLARE r regclass[]; BEGIN r := '{pg_class,pg_type}'; RETURN r; END"},
		{name: "composite_text", returns: "text", want: "(integer,1)",
			body: "DECLARE r pl_reg; BEGIN r := '(int4,1)'; RETURN r; END"},
		{name: "composite_row", returns: "text", want: "(integer,1)",
			body: "DECLARE r pl_reg; BEGIN r := row('int4'::text, 1); RETURN r; END"},
		{name: "composite_field", returns: "text", want: "integer,text,",
			body: "DECLARE r pl_reg; o text := ''; BEGIN FOREACH r.a IN ARRAY ARRAY['int4', 'text'] LOOP o := o || r.a::text || ','; END LOOP; RETURN o; END"},
		{name: "domain", returns: "text", want: "integer",
			body: "DECLARE r pl_regdom; BEGIN r := 'int4'; RETURN r; END"},
		{name: "domain_check", returns: "text", want: "(pg_class)",
			body: "DECLARE r pl_checked; BEGIN r := '(pg_class)'; RETURN r; END"},
		{name: "diagnostics", returns: "text", want: "pg_class",
			body: "DECLARE r regclass; BEGIN BEGIN RAISE EXCEPTION USING TABLE = 'pg_class'; EXCEPTION WHEN raise_exception THEN GET STACKED DIAGNOSTICS r = TABLE_NAME; END; RETURN r; END"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
				userOperatorExec(t, p, b, c,
					"CREATE TYPE pl_reg AS (a regtype, b integer)",
					"CREATE DOMAIN pl_regdom AS regtype",
					"CREATE DOMAIN pl_relname AS text CHECK (VALUE IS NULL OR VALUE::regclass IS NOT NULL)",
					"CREATE TYPE pl_checked AS (a pl_relname)",
					"CREATE FUNCTION pl_v("+tc.args+") RETURNS "+tc.returns+" LANGUAGE plpgsql AS $$"+tc.body+"$$")
				for range 3 {
					plReuseText(t, p, b, c, "pl_v("+tc.call+")::text", tc.want)
				}
			})
		})
	}
	t.Run("set", func(t *testing.T) {
		plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			userOperatorExec(t, p, b, c, "CREATE FUNCTION pl_v(OUT v regtype) RETURNS SETOF regtype LANGUAGE plpgsql AS $$BEGIN v := 'int4'; RETURN NEXT; v := 'text'; RETURN NEXT; END$$")
			for range 3 {
				plReuseText(t, p, b, c, "(SELECT string_agg(v::text, ',') FROM pl_v() v)", "integer,text")
			}
		})
	})
	t.Run("trigger", func(t *testing.T) {
		plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			userOperatorExec(t, p, b, c,
				"CREATE TABLE pl_t(v text)",
				"CREATE FUNCTION pl_tr() RETURNS trigger LANGUAGE plpgsql AS $$DECLARE r regclass; BEGIN r := TG_TABLE_NAME; NEW.v := r; RETURN NEW; END$$",
				"CREATE TRIGGER pl_t_tr BEFORE INSERT ON pl_t FOR EACH ROW EXECUTE FUNCTION pl_tr()")
			for range 3 {
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("INSERT INTO pl_t DEFAULT VALUES", 1))
			}
			plReuseText(t, p, b, c, "(SELECT string_agg(v, ',') FROM pl_t)", "pl_t,pl_t,pl_t")
		})
	})
	t.Run("transaction", func(t *testing.T) {
		plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			userOperatorExec(t, p, b, c, "CREATE PROCEDURE pl_p(INOUT v text) LANGUAGE plpgsql AS $$DECLARE r regclass; BEGIN r := 'pg_class'; v := v || r::oid || ','; COMMIT; r := 'pg_type'; v := v || r::oid || ','; ROLLBACK; r := 'pg_proc'; v := v || r::oid; END$$")
			for range 3 {
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select("CALL pl_p('')", []string{"v"}, []string{"TEXT"}, [][]any{{"1259,1247,1255"}}))
			}
		})
	})
	t.Run("missing", func(t *testing.T) {
		plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			userOperatorExec(t, p, b, c, "CREATE FUNCTION pl_v() RETURNS text LANGUAGE plpgsql AS $$DECLARE s text := 'pl_none'; r regclass; BEGIN r := s; RETURN r; END$$")
			for range 3 {
				plpgsqlError(t, p, c, "SELECT pl_v()", true, plpgsqlRuntimeDiagnostic("42P01", `relation "pl_none" does not exist`, "pl_v()", "assignment"))
			}
		})
	})
}

// An exception handler, and all that follows it, converts with the settings and
// the catalog from before the rolled-back block.
func TestReferencePLpgSQLConversionAfterRollback(t *testing.T) {
	missing := func(name string) *fixture.Diagnostic {
		return plReuseFailure("42P01", `relation "`+name+`" does not exist`, "PL/pgSQL function pl_v() line 1 at assignment")
	}
	for _, tc := range []struct {
		name, declare, changed, use, want string
		failure                           *fixture.Diagnostic
	}{
		{name: "output_setting", declare: "d date := '2020-01-02'", changed: "SET LOCAL datestyle = 'German'", use: "o := d", want: "2020-01-02"},
		{name: "input_setting", declare: "s text := '01/02/2020'; d date", changed: "SET LOCAL datestyle = 'ISO, DMY'", use: "d := s; o := d", want: "2020-01-02"},
		{name: "bytea_setting", declare: "d bytea := 'abc'", changed: "SET LOCAL bytea_output = 'escape'", use: "o := d", want: `\x616263`},
		{name: "catalog", declare: "s text := 'pl_gone'; r regclass", changed: "CREATE TABLE pl_gone()", use: "r := s; o := 'found'", failure: missing("pl_gone")},
		{name: "search_path", declare: "s text := 'sql_features'; r regclass", changed: "SET LOCAL search_path = information_schema", use: "r := s; o := 'found'", failure: missing("sql_features")},
		{name: "domain_check", declare: "s text := '(pl_gone)'; r pl_checked", changed: "CREATE TABLE pl_gone()", use: "r := s; o := 'found'", failure: missing("pl_gone")},
	} {
		for _, place := range []string{"handler", "after"} {
			t.Run(tc.name+"/"+place, func(t *testing.T) {
				plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
					handler, after := tc.use+";", ""
					if place == "after" {
						handler, after = "NULL;", tc.use+";"
					}
					userOperatorExec(t, p, b, c,
						"CREATE DOMAIN pl_relname AS text CHECK (VALUE IS NULL OR VALUE::regclass IS NOT NULL)",
						"CREATE TYPE pl_checked AS (a pl_relname)",
						"CREATE FUNCTION pl_v() RETURNS text LANGUAGE plpgsql AS $$DECLARE n integer; o text; "+tc.declare+"; BEGIN BEGIN "+tc.changed+"; "+tc.use+"; n := 1 / 0; EXCEPTION WHEN division_by_zero THEN "+handler+" END; "+after+" RETURN o; END$$")
					for range 3 {
						if tc.failure != nil {
							plpgsqlError(t, p, c, "SELECT pl_v()", true, *tc.failure)
						} else {
							plReuseText(t, p, b, c, "pl_v()", tc.want)
						}
					}
				})
			})
		}
	}
}
