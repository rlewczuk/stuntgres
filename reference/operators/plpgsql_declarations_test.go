package reference_test

import (
	"database/sql"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferencePLpgSQLCoreDeclarations(t *testing.T) {
	plpgsqlSelectedCast(t)
	for _, tc := range []struct {
		name, body, typ string
		value           any
	}{
		{"null", "DECLARE x integer; BEGIN RETURN x IS NULL; END", "BOOL", true},
		{"type_copy", "DECLARE x CONSTANT integer NOT NULL := 7; y x%TYPE; BEGIN y := NULL; RETURN y IS NULL; END", "BOOL", true},
		{"forms", "DECLARE x integer = 1; y integer DEFAULT x+1; z integer := y+1; BEGIN z = z+1; RETURN z; END", "INT4", int64(4)},
		{"io", "DECLARE s text := '42'; n integer; BEGIN n := s; RETURN n; END", "INT4", int64(42)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
				result := "integer"
				if tc.typ == "BOOL" {
					result = "boolean"
				}
				userOperatorExec(t, p, b, c, "CREATE FUNCTION pl_decl() RETURNS "+result+" LANGUAGE plpgsql AS $$"+tc.body+"$$")
				plpgsqlValue(t, p, b, c, "SELECT pl_decl() AS v", tc.typ, tc.value)
			})
		})
	}
	for _, tc := range []struct {
		name, body, code, message, action string
		compile                           bool
	}{
		{"constant", "DECLARE x CONSTANT integer := 1; BEGIN x := 2; RETURN x; END", "22005", `variable "x" is declared CONSTANT`, "", true},
		{"constant_alias", "DECLARE x CONSTANT integer := 1; a ALIAS FOR x; BEGIN a := 2; RETURN x; END", "22005", `variable "x" is declared CONSTANT`, "", true},
		{"nn_missing", "DECLARE x integer NOT NULL; BEGIN RETURN x; END", "22004", `variable "x" must have a default value, since it's declared NOT NULL`, "", true},
		{"nn_init", "DECLARE x integer NOT NULL := NULL; BEGIN RETURN x; END", "22004", `null value cannot be assigned to variable "x" declared NOT NULL`, "statement block local variable initialization", false},
		{"nn_write", "DECLARE x integer NOT NULL := 1; BEGIN x := NULL; RETURN x; END", "22004", `null value cannot be assigned to variable "x" declared NOT NULL`, "assignment", false},
		{"bad_io", "DECLARE s text := 'bad'; n integer; BEGIN n := s; RETURN n; END", "22P02", `invalid input syntax for type integer: "bad"`, "assignment", false},
		{"typmod", "DECLARE x varchar(3); y x%TYPE := 'abcd'; BEGIN RETURN 1; END", "22001", "value too long for type character varying(3)", "statement block local variable initialization", false},
		{"missing_alias", "DECLARE a ALIAS FOR x; BEGIN RETURN 1; END", "42704", `variable "x" does not exist`, "", true},
		{"missing_type", "DECLARE a x%TYPE; BEGIN RETURN 1; END", "42704", `variable "x" does not exist`, "", true},
		{"duplicate", "DECLARE x integer; x integer; BEGIN RETURN 1; END", "42601", `duplicate declaration at or near "x"`, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
				q := "CREATE FUNCTION pl_decl_error() RETURNS integer LANGUAGE plpgsql AS $$" + tc.body + "$$"
				want := fixture.ControlsReferenceDiagnostic(tc.code, tc.message)
				if tc.compile {
					want.Position = map[string]string{
						"constant": "110", "constant_alias": "125", "nn_missing": "89",
						"missing_alias": "91", "duplicate": "90",
					}[tc.name]
					if tc.name == "missing_type" {
						want.Context = `compilation of PL/pgSQL function "pl_decl_error" near line 1`
					}
					plpgsqlError(t, p, c, q, false, want)
					plpgsqlValue(t, p, b, c, "SELECT count(*) AS v FROM pg_proc WHERE proname='pl_decl_error'", "INT8", int64(0))
				} else {
					userOperatorExec(t, p, b, c, q)
					want = plpgsqlRuntimeDiagnostic(tc.code, tc.message, "pl_decl_error()", tc.action)
					plpgsqlError(t, p, c, "SELECT pl_decl_error()", true, want)
				}
				plpgsqlValue(t, p, b, c, "SELECT 9 AS v", "INT4", int64(9))
			})
		})
	}
	t.Run("column_type", func(t *testing.T) {
		plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			userOperatorExec(t, p, b, c,
				"CREATE TABLE pl_type_source(x varchar(3) NOT NULL DEFAULT 'abc' CHECK(x <> 'bad'))",
				"CREATE FUNCTION pl_column_type() RETURNS boolean LANGUAGE plpgsql AS $$DECLARE x pl_type_source.x%TYPE; BEGIN RETURN x IS NULL; END$$")
			plpgsqlValue(t, p, b, c, "SELECT pl_column_type() AS v", "BOOL", true)
		})
	})
}

func TestReferencePLpgSQLUnreservedNames(t *testing.T) {
	plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		steps := func(t *testing.T) func(fixture.Step) {
			return func(step fixture.Step) {
				t.Helper()
				fixture.RunStep(t, p.Ctx, c, b.Recorder, step)
			}
		}
		t.Run("notification_fixture", func(t *testing.T) {
			run := steps(t)
			userOperatorExec(t, p, b, c,
				`CREATE TABLE notification_templates (id uuid PRIMARY KEY, name text UNIQUE, title_template text, body_template text, "group" text)`,
				`CREATE TABLE users (id uuid PRIMARY KEY, email text, username text, hashed_password bytea, created_at timestamptz, updated_at timestamptz, status text, rbac_roles text[], deleted boolean)`,
				`CREATE TYPE notification_method AS ENUM ('smtp', 'webhook')`,
				`CREATE TABLE notification_messages (id uuid PRIMARY KEY, notification_template_id uuid REFERENCES notification_templates, user_id uuid REFERENCES users, method notification_method, created_by text, payload jsonb)`)
			// Coder migration fixture 000221_notifications.up.sql.
			migration := fixture.Exec(`DO
$$
    DECLARE
        template text;
    BEGIN
        SELECT 'You successfully did {{.thing}}!' INTO template;

        INSERT INTO notification_templates (id, name, title_template, body_template, "group")
        VALUES ('a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11', 'A', template, template, 'Group 1'),
               ('b0eebc99-9c0b-4ef8-bb6d-6bb9bd380a12', 'B', template, template, 'Group 1'),
               ('c0eebc99-9c0b-4ef8-bb6d-6bb9bd380a13', 'C', template, template, 'Group 2');

        INSERT INTO users(id, email, username, hashed_password, created_at, updated_at, status, rbac_roles, deleted)
        VALUES ('fc1511ef-4fcf-4a3b-98a1-8df64160e35a', 'githubuser@coder.com', 'githubuser', '\x', '2022-11-02 13:05:21.445455+02', '2022-11-02 13:05:21.445455+02', 'active', '{}', false) ON CONFLICT DO NOTHING;

        INSERT INTO notification_messages (id, notification_template_id, user_id, method, created_by, payload)
        VALUES (
                gen_random_uuid(), 'a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11', 'fc1511ef-4fcf-4a3b-98a1-8df64160e35a', 'smtp'::notification_method, 'test', '{}'
               );
    END
$$;`, 0)
			const text = "You successfully did {{.thing}}!"
			rows := fixture.Select(`SELECT name, title_template, body_template, "group" FROM notification_templates ORDER BY name`,
				[]string{"name", "title_template", "body_template", "group"}, []string{"TEXT", "TEXT", "TEXT", "TEXT"},
				[][]any{{"A", text, text, "Group 1"}, {"B", text, text, "Group 1"}, {"C", text, text, "Group 2"}})
			for _, prepared := range []bool{false, true} {
				write, read := migration, rows
				if prepared {
					write, read = fixture.Prepared(write), fixture.Prepared(read)
				}
				run(write)
				run(read)
				run(fixture.Exec("DELETE FROM notification_messages", 1))
				run(fixture.Exec("DELETE FROM notification_templates", 3))
				run(fixture.Exec("DELETE FROM users", 1))
			}
		})
		t.Run("name_positions", func(t *testing.T) {
			run := steps(t)
			reduced := fixture.Exec(`DO $$ DECLARE template text; BEGIN SELECT 'x' INTO template; END $$;`, 0)
			run(reduced)
			run(fixture.Prepared(reduced))
			userOperatorExec(t, p, b, c,
				"CREATE TABLE pl_keyword_row (value text)",
				`CREATE FUNCTION pl_keyword_names() RETURNS text LANGUAGE plpgsql AS $$
DECLARE
    template text;
    normalize text DEFAULT 'Q';
    "Template" text DEFAULT normalize;
BEGIN
    template := 'x';
    normalize := 'Z';
    RETURN "template" || "Template" || normalize;
END $$`,
				`CREATE FUNCTION pl_keyword_targets() RETURNS text LANGUAGE plpgsql AS $$
DECLARE
    template text DEFAULT 'seed';
    comment template%TYPE DEFAULT template;
    abort ALIAS FOR comment;
    cursor CURSOR(filter text, table text) FOR SELECT filter || "table";
    data pl_keyword_row%ROWTYPE;
    table text;
    filter integer;
BEGIN
    COMMENT ON TABLE pl_keyword_row IS 'keyword name witness';
    comment := comment || '!';
    abort := abort || '?';
    OPEN cursor(table => '#', filter => comment);
    FETCH cursor INTO table;
    CLOSE cursor;
    FOR filter IN 1..2 LOOP
        template := template || filter::text;
    END LOOP;
    FOREACH filter IN ARRAY ARRAY[3,4] LOOP
        template := template || filter::text;
    END LOOP;
    FOR filter IN SELECT 5 LOOP
        template := template || filter::text;
    END LOOP;
    SELECT "table" INTO data;
    RETURN data.value || ':' || template;
END $$`)
			plpgsqlValue(t, p, b, c, "SELECT pl_keyword_names() AS v", "TEXT", "xQZ")
			plpgsqlValue(t, p, b, c, "SELECT pl_keyword_targets() AS v", "TEXT", "seed!?#:seed12345")
		})
		t.Run("name_boundaries", func(t *testing.T) {
			userOperatorExec(t, p, b, c,
				`CREATE FUNCTION pl_keyword_copy() RETURNS integer LANGUAGE plpgsql AS $$
DECLARE
    table integer DEFAULT 1;
    "next" table%TYPE DEFAULT 2;
    cursor CURSOR(filter integer, template integer) FOR SELECT filter * 10 + template;
    data integer;
BEGIN
    OPEN cursor(next, next);
    FETCH cursor INTO data;
    CLOSE cursor;
    RETURN data;
END $$`,
				`CREATE FUNCTION pl_keyword_cursor_for() RETURNS integer LANGUAGE plpgsql AS $$
DECLARE
    table CURSOR FOR SELECT 5 AS n;
    total integer DEFAULT 0;
BEGIN
    FOR data IN table LOOP
        total := total + data.n;
    END LOOP;
    RETURN total;
END $$`)
			plpgsqlValue(t, p, b, c, "SELECT pl_keyword_copy() AS v", "INT4", int64(22))
			plpgsqlValue(t, p, b, c, "SELECT pl_keyword_cursor_for() AS v", "INT4", int64(5))
		})
		t.Run("cursor_query_ambiguity", func(t *testing.T) {
			userOperatorExec(t, p, b, c,
				`CREATE FUNCTION pl_keyword_values_for() RETURNS integer LANGUAGE plpgsql AS $$
DECLARE
    values CURSOR(a integer) FOR SELECT a * 10 AS column1;
    select CURSOR(table integer) FOR SELECT "table" * 100 AS n;
    total integer DEFAULT 0;
BEGIN
    FOR data IN values(5) LOOP
        total := total + data.column1;
    END LOOP;
    FOR data IN values(a => 6) LOOP
        total := total + data.column1;
    END LOOP;
    FOR data IN select(table => 2) LOOP
        total := total + data.n;
    END LOOP;
    DECLARE
        values integer DEFAULT 4;
    BEGIN
        FOR data IN select(values) LOOP
            total := total + data.n;
        END LOOP;
    END;
    DECLARE
        values integer;
        select integer;
        data record;
        filter integer;
    BEGIN
        FOR data IN VALUES(5) LOOP
            total := total + data.column1;
        END LOOP;
        FOR filter IN SELECT(7) LOOP
            total := total + filter;
        END LOOP;
        FOR filter IN SELECT (SELECT 3) LOOP
            total := total + filter;
        END LOOP;
        FOR filter IN SELECT (ROW(7,'z'::text)).f1 LOOP
            total := total + filter;
        END LOOP;
        FOR filter IN SELECT ((SELECT 1) UNION SELECT 1) LOOP
            total := total + filter;
        END LOOP;
        FOR data IN SELECT LOOP
            total := total + 11;
        END LOOP;
    END;
    RETURN total;
END $$`)
			plpgsqlValue(t, p, b, c, "SELECT pl_keyword_values_for() AS v", "INT4", int64(744))
			for _, tc := range []struct {
				formals, actuals, suffix, marker, message string
			}{
				{"a integer", "7", "AS n", "AS n", `syntax error at or near "AS"`},
				{"a integer", "7", `"n"`, `"n" LOOP`, `syntax error at or near ""n""`},
				{"a integer, b integer", "7", "AS n", ") AS n", `not enough arguments for cursor "select"`},
				{"a integer, b integer", "$0", "AS n", ") AS n", `not enough arguments for cursor "select"`},
				{"a integer, b integer", "a => 7", "AS n", ") AS n", `not enough arguments for cursor "select"`},
				{"a integer", "missing := 7", "AS n", "missing", `cursor "select" has no argument named "missing"`},
				{"a integer", "7, 8", "AS n", ", 8)", `too many arguments for cursor "select"`},
			} {
				q := `DO $$ DECLARE select CURSOR(` + tc.formals + `) FOR SELECT a; data record; BEGIN FOR data IN SELECT(` + tc.actuals + `) ` + tc.suffix + ` LOOP NULL; END LOOP; END $$`
				want := fixture.ControlsReferenceDiagnostic("42601", tc.message)
				want.Position = fixture.Position(strings.Index(q, tc.marker) + 1)
				plpgsqlError(t, p, c, q, false, want)
			}
			for _, suffix := range []string{"", " AS n"} {
				q := `DO $$ DECLARE select CURSOR(a integer, b integer) FOR SELECT a; x integer; y integer; BEGIN FOR x, y IN SELECT(7)` + suffix + ` LOOP NULL; END LOOP; END $$`
				want := fixture.ControlsReferenceDiagnostic("42601", `cursor FOR loop must have only one target variable`)
				want.Position = fixture.Position(strings.Index(q, "x, y IN") + 1)
				plpgsqlError(t, p, c, q, false, want)
			}
			q := `DO $$ DECLARE data record; BEGIN FOR data IN SELECT(a => 7) AS n LOOP NULL; END LOOP; END $$`
			want := fixture.ControlsReferenceDiagnostic("42601", `syntax error at or near "=>"`)
			want.Position = fixture.Position(strings.Index(q, "=>") + 1)
			plpgsqlError(t, p, c, q, false, want)
		})
		t.Run("query_for_tail", func(t *testing.T) {
			run := steps(t)
			run(fixture.Exec("CREATE TABLE pl_keyword_lock_target (n integer)", 0))
			run(fixture.Exec("INSERT INTO pl_keyword_lock_target VALUES (17)", 1))
			for _, tc := range []struct {
				name, source string
				want         int64
			}{
				{"limit", "((SELECT n FROM (VALUES (3), (4)) AS src(n) ORDER BY n) LIMIT 1)", 3},
				{"order", "((SELECT n FROM (VALUES (5), (7)) AS src(n)) ORDER BY n DESC OFFSET 1 ROW FETCH NEXT ROW ONLY)", 5},
				{"offset", "((SELECT n FROM (VALUES (9), (11)) AS src(n) ORDER BY n) OFFSET 1)", 11},
				{"fetch", "((SELECT n FROM (VALUES (13), (15)) AS src(n) ORDER BY n) FETCH FIRST ROW ONLY)", 13},
				{"locking", "((SELECT n FROM pl_keyword_lock_target) FOR UPDATE)", 17},
			} {
				t.Run(tc.name, func(t *testing.T) {
					name := "pl_keyword_for_tail_" + tc.name
					userOperatorExec(t, p, b, c, `CREATE FUNCTION `+name+`() RETURNS integer LANGUAGE plpgsql AS $$
DECLARE
    item integer;
    total integer DEFAULT 0;
BEGIN
    FOR item IN SELECT `+tc.source+` LOOP
        total := total + item;
    END LOOP;
    RETURN total;
END $$`)
					plpgsqlValue(t, p, b, c, "SELECT "+name+"() AS v", "INT4", tc.want)
				})
			}
		})
		t.Run("reserved_names", func(t *testing.T) {
			run := steps(t)
			run(fixture.Exec("CREATE TABLE pl_keyword_effect (value text)", 0))
			for _, name := range []string{"all", "strict", "execute"} {
				q := `DO $$ DECLARE ` + name + ` text; BEGIN INSERT INTO pl_keyword_effect VALUES ('unexpected'); END $$`
				want := fixture.ControlsReferenceDiagnostic("42601", `syntax error at or near "`+name+`"`)
				want.Position = "15"
				plpgsqlError(t, p, c, q, false, want)
			}
			q := `DO $$ DECLARE table text; BEGIN table := 'x'; INSERT INTO pl_keyword_effect VALUES ('unexpected'); END $$`
			want := fixture.ControlsReferenceDiagnostic("42601", `syntax error at or near "table"`)
			want.Position = "33"
			plpgsqlError(t, p, c, q, false, want)
			q = `DO $$ DECLARE binary CONSTANT integer := 1; BEGIN binary := 2; INSERT INTO pl_keyword_effect VALUES ('unexpected'); END $$`
			want = fixture.ControlsReferenceDiagnostic("22005", `variable "binary" is declared CONSTANT`)
			want.Position = "51"
			plpgsqlError(t, p, c, q, false, want)
			plpgsqlValue(t, p, b, c, "SELECT count(*) AS v FROM pl_keyword_effect", "INT8", int64(0))
		})
	})
}

// A further DECLARE is an element of the declaration list: all sections of a
// block form one list and one scope.
func TestReferencePLpgSQLDeclareSections(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		value      int64
	}{
		{"several", "DECLARE a int := 1; DECLARE b int := a + 1; DECLARE DECLARE c constant int := 3; BEGIN RETURN a * 100 + b * 10 + c; END", 123},
		{"labelled_nested", "<<l>> DECLARE a int; DECLARE b int := 2; BEGIN DECLARE x int := 5; DECLARE y int := x + l.b; BEGIN RETURN y; END; END l", 7},
		{"empty_only", "DECLARE DECLARE BEGIN RETURN 4; END", 4},
		{"quoted_name", `DECLARE a int; DECLARE "declare" int := 7; BEGIN RETURN "declare"; END`, 7},
		{"nested_single", "DECLARE a int := 1; BEGIN DECLARE b int := 6; BEGIN RETURN a + b; END; END", 7},
		{"product", "DECLARE x int := 4; DECLARE y int := 5; BEGIN RETURN x * y; END", 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
				userOperatorExec(t, p, b, c, "CREATE FUNCTION df() RETURNS integer LANGUAGE plpgsql AS $$"+tc.body+"$$")
				plpgsqlValue(t, p, b, c, "SELECT df() AS v", "INT4", tc.value)
			})
		})
	}
	t.Run("body_kinds", func(t *testing.T) {
		plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			block := fixture.Exec("DO $$ DECLARE a int := 1; DECLARE b int := a + 1; BEGIN INSERT INTO pl_sections_log VALUES (a * 10 + b); END $$", 0)
			userOperatorExec(t, p, b, c, "CREATE TABLE pl_sections_log (n integer)")
			fixture.RunStep(t, p.Ctx, c, b.Recorder, block)
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Prepared(block))
			userOperatorExec(t, p, b, c,
				"CREATE PROCEDURE pl_sections_proc() LANGUAGE plpgsql AS $$DECLARE a int := 3; DECLARE b int := a + 1; BEGIN INSERT INTO pl_sections_log VALUES (a * 10 + b); END$$",
				"CALL pl_sections_proc()",
				"CREATE TABLE pl_sections_row (n integer)",
				"CREATE FUNCTION pl_sections_trigger() RETURNS trigger LANGUAGE plpgsql AS $$DECLARE a int := NEW.n; DECLARE b int := a + 1; BEGIN NEW.n := a * 10 + b; RETURN NEW; END$$",
				"CREATE TRIGGER pl_sections_before BEFORE INSERT ON pl_sections_row FOR EACH ROW EXECUTE FUNCTION pl_sections_trigger()")
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("INSERT INTO pl_sections_row VALUES (5)", 1))
			plpgsqlValue(t, p, b, c, "SELECT string_agg(n::text, ',' ORDER BY n) AS v FROM pl_sections_log", "TEXT", "12,12,34")
			plpgsqlValue(t, p, b, c, "SELECT n AS v FROM pl_sections_row", "INT4", int64(56))
		})
	})
	const labelAfter = "block label must be placed before DECLARE, not after"
	for _, tc := range []struct {
		name, body, marker, message string
	}{
		{"duplicate", "DECLARE a int; DECLARE a int; BEGIN NULL; END", "a int; BEGIN", `duplicate declaration at or near "a"`},
		{"label_before_begin", "DECLARE a int; <<l>> BEGIN NULL; END", "<<", labelAfter},
		{"label_before_declare", "DECLARE a int; <<l>> DECLARE b int; BEGIN NULL; END", "<<", labelAfter},
		{"label_unclosed", "DECLARE a int; <<l BEGIN NULL; END", "BEGIN", `syntax error at or near "BEGIN"`},
		{"missing_semicolon", "DECLARE a int DECLARE b int; BEGIN NULL; END", "DECLARE b", `syntax error at or near "DECLARE"`},
		{"missing_begin", "DECLARE a int; END", "END", `syntax error at or near "END"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
				q := "DO $$ " + tc.body + " $$"
				want := fixture.ControlsReferenceDiagnostic("42601", tc.message)
				want.Position = fixture.Position(strings.Index(q, tc.marker) + 1)
				if tc.name == "missing_semicolon" && b.PG {
					// PostgreSQL reads the unterminated type as SQL text and names
					// it; native PL/pgSQL type syntax errors carry no context.
					want.Context = `invalid type name "int DECLARE b int"`
				}
				plpgsqlError(t, p, c, q, false, want)
				plpgsqlValue(t, p, b, c, "SELECT 9 AS v", "INT4", int64(9))
			})
		})
	}
}
