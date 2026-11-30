package reference_test

import (
	"bytes"
	"database/sql"
	"reflect"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

const tucRelation = "information_schema.triggered_update_columns"
const tucRead = "SELECT * FROM " + tucRelation

var tucColumns = []string{"trigger_catalog", "trigger_schema", "trigger_name", "event_object_catalog", "event_object_schema", "event_object_table", "event_object_column"}
var tucTypes = []string{"NAME", "NAME", "NAME", "NAME", "NAME", "NAME", "NAME"}

func tucRow(database, schema, trigger, table, column string) []any {
	return []any{database, schema, trigger, database, schema, table, column}
}

func tucScenario(t *testing.T, body func(*testing.T, *fixture.Pair, fixture.Backend, *sql.Conn, string), schemas ...string) {
	t.Helper()
	fixture.SchemaReferenceCleanup(t, schemas...)
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := c.Close(); err != nil {
					t.Error(err)
				}
			})
			var database string
			if err := c.QueryRowContext(p.Ctx, "SELECT current_database()").Scan(&database); err != nil {
				t.Fatal(err)
			}
			body(t, p, b, c, database)
		})
	}
}

func tucSelect(pg bool, query string, want [][]any, args ...any) fixture.Step {
	s := fixture.Select(query, tucColumns, tucTypes, want, args...)
	s.Bag = true
	s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
		tucMetadata(t, rows, pg)
	}
	return s
}

func tucMetadata(t *testing.T, rows *sql.Rows, pg bool) []*sql.ColumnType {
	t.Helper()
	columns, err := rows.ColumnTypes()
	if err != nil {
		t.Fatal(err)
	}
	tucAssertMetadata(t, columns, pg)
	return columns
}

func tucAssertMetadata(t *testing.T, columns []*sql.ColumnType, pg bool) {
	t.Helper()
	if len(columns) != len(tucColumns) {
		t.Fatalf("column count %d, want %d", len(columns), len(tucColumns))
	}
	scan := reflect.TypeFor[string]()
	if pg {
		scan = reflect.TypeFor[any]()
	}
	for i, c := range columns {
		nullable, nullableKnown := c.Nullable()
		if c.Name() != tucColumns[i] || c.DatabaseTypeName() != "NAME" || c.ScanType() != scan || nullable != !pg || nullableKnown != !pg {
			t.Fatalf("column %d: %s %s %v nullable=%t/%t", i, c.Name(), c.DatabaseTypeName(), c.ScanType(), nullable, nullableKnown)
		}
		length, lengthKnown := c.Length()
		precision, scale, decimalKnown := c.DecimalSize()
		if length != 0 || lengthKnown || precision != 0 || scale != 0 || decimalKnown {
			t.Fatalf("column %d: length=%d/%t decimal=%d/%d/%t", i, length, lengthKnown, precision, scale, decimalKnown)
		}
	}
}

func tucRetain(t *testing.T, p *fixture.Pair, b fixture.Backend, s fixture.Step) func() {
	t.Helper()
	// Use a separate pooled session from the DDL/read connection while the cursor is open.
	rows, err := b.DB.QueryContext(p.Ctx, s.Query, s.Args...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rows.Close() })
	columns := tucMetadata(t, rows, b.PG)
	return func() {
		t.Helper()
		var got [][]any
		for rows.Next() {
			values := make([]any, len(tucColumns))
			dest := make([]any, len(values))
			for i := range values {
				dest[i] = &values[i]
			}
			if err := rows.Scan(dest...); err != nil {
				t.Fatal(err)
			}
			for i, value := range values {
				fixture.AssertRawValue(t, b.PG, "NAME", value)
				values[i] = fixture.Normalize(value)
			}
			got = append(got, values)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
		if _, match := fixture.CompareRows(got, s.Rows, s.Bag); !match {
			t.Fatalf("retained rows %#v, want %#v", got, s.Rows)
		}
		tucAssertMetadata(t, columns, b.PG)
	}
}

func TestReferenceInfoTriggeredUpdateColumnsShape(t *testing.T) {
	tucScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, database string) {
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
		both := func(s fixture.Step) { run(s); run(fixture.Prepared(s)) }
		both(tucSelect(b.PG, tucRead, nil))
		tucIdentity(t, p, b, c, both)
		tucDefinition(t, p, b, c, both)

		query := tucRead + " WHERE trigger_schema=$1"
		held := itHeld(t, p, c, b.Recorder, query)
		held(tucSelect(b.PG, query, nil, "tuc_shape"))
		for _, q := range []string{
			"CREATE SCHEMA tuc_shape",
			"CREATE TABLE tuc_shape.tuc_shape_data(a integer,b integer)",
			"CREATE FUNCTION public.tuc_shape_identity() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RETURN NEW; END$$",
			"CREATE TRIGGER tuc_shape_selected BEFORE UPDATE OF b ON tuc_shape.tuc_shape_data FOR EACH ROW EXECUTE FUNCTION public.tuc_shape_identity()",
		} {
			run(fixture.Exec(q, 0))
		}
		want := [][]any{tucRow(database, "tuc_shape", "tuc_shape_selected", "tuc_shape_data", "b")}
		populated := tucSelect(b.PG, query, want, "tuc_shape")
		both(populated)
		held(populated)
		null := tucSelect(b.PG, query, nil, nil)
		both(null)
		held(null)
		for _, filter := range []string{"FALSE", "event_object_table='absent'", "event_object_column IS NULL"} {
			both(tucSelect(b.PG, query+" AND "+filter, nil, "tuc_shape"))
		}
		both(tucSelect(b.PG, query+" AND event_object_column IS NOT NULL", want, "tuc_shape"))
		both(tucSelect(b.PG, "SELECT u.* FROM (VALUES (1)) AS keep(x) LEFT JOIN "+tucRelation+" u ON u.trigger_schema=$1 AND u.trigger_name='absent'", [][]any{{nil, nil, nil, nil, nil, nil, nil}}, "tuc_shape"))

		if !b.PG {
			tucNativeControls(t, p, b, both, populated)
		}
	}, "tuc_shape")
}

func tucIdentity(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, both func(fixture.Step)) {
	t.Helper()
	attrs := make([][]any, 0, len(tucColumns))
	for i, name := range tucColumns {
		attrs = append(attrs, []any{int64(i + 1), name, "information_schema", "sql_identifier", "d", int64(19), int64(-1), false, int64(950), int64(0), false})
	}
	fixture.PgDescriptionExecutorRows(t, p, b, c, fixture.Select(`SELECT a.attnum,a.attname,n.nspname,t.typname,t.typtype,t.typbasetype,a.atttypmod,a.attnotnull,a.attcollation,a.attndims,t.typnotnull
FROM pg_catalog.pg_attribute a JOIN pg_catalog.pg_type t ON t.oid=a.atttypid JOIN pg_catalog.pg_namespace n ON n.oid=t.typnamespace
WHERE a.attrelid='information_schema.triggered_update_columns'::regclass AND a.attnum>0 ORDER BY a.attnum`,
		[]string{"attnum", "attname", "nspname", "typname", "typtype", "typbasetype", "atttypmod", "attnotnull", "attcollation", "attndims", "typnotnull"},
		[]string{"INT2", "NAME", "NAME", "NAME", "CHAR", "OID", "INT4", "BOOL", "OID", "INT2", "BOOL"}, attrs))
	both(fixture.Select(`SELECT c.relkind,t.typname,t.typtype,a.typname AS array_name,t.typrelid=c.oid AS relation_link,a.typrelid=0::oid AS array_no_relation,
       a.typelem=t.oid AS element_link,t.typnamespace=c.relnamespace AND a.typnamespace=c.relnamespace AS same_namespace
FROM pg_catalog.pg_class c JOIN pg_catalog.pg_type t ON t.oid=c.reltype JOIN pg_catalog.pg_type a ON a.oid=t.typarray
WHERE c.oid='information_schema.triggered_update_columns'::regclass`,
		[]string{"relkind", "typname", "typtype", "array_name", "relation_link", "array_no_relation", "element_link", "same_namespace"},
		[]string{"CHAR", "NAME", "CHAR", "NAME", "BOOL", "BOOL", "BOOL", "BOOL"},
		[][]any{{"v", "triggered_update_columns", "c", "_triggered_update_columns", true, true, true, true}}))
}

func tucDefinition(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, both func(fixture.Step)) {
	t.Helper()
	var oid int64
	if err := c.QueryRowContext(p.Ctx, "SELECT 'information_schema.triggered_update_columns'::regclass::oid::bigint").Scan(&oid); err != nil {
		t.Fatal(err)
	}
	want, ok := ivBuiltinDefinitions[tucRelation]
	if !ok {
		t.Fatal("missing independent canonical definition")
	}
	const prettyWhere = `
  WHERE n.oid = c.relnamespace AND c.oid = t.tgrelid AND t.oid = ta.tgoid AND a.attrelid = t.tgrelid AND a.attnum = ta.tgattnum AND NOT t.tgisinternal AND NOT pg_is_other_temp_schema(n.oid) AND (pg_has_role(c.relowner, 'USAGE'::text) OR has_column_privilege(c.oid, a.attnum, 'INSERT, UPDATE, REFERENCES'::text));`
	const prettyTargets = ` SELECT current_database()::information_schema.sql_identifier AS trigger_catalog,
    n.nspname::information_schema.sql_identifier AS trigger_schema,
    t.tgname::information_schema.sql_identifier AS trigger_name,
    current_database()::information_schema.sql_identifier AS event_object_catalog,
    n.nspname::information_schema.sql_identifier AS event_object_schema,
    c.relname::information_schema.sql_identifier AS event_object_table,
    a.attname::information_schema.sql_identifier AS event_object_column`
	const pretty = prettyTargets + `
   FROM pg_namespace n,
    pg_class c,
    pg_trigger t,
    ( SELECT ta0.tgoid,
            (ta0.tgat).x AS tgattnum,
            (ta0.tgat).n AS tgattpos
           FROM ( SELECT pg_trigger.oid AS tgoid,
                    information_schema._pg_expandarray(pg_trigger.tgattr) AS tgat
                   FROM pg_trigger) ta0) ta,
    pg_attribute a` + prettyWhere
	const width100 = prettyTargets + `
   FROM pg_namespace n, pg_class c, pg_trigger t,
    ( SELECT ta0.tgoid, (ta0.tgat).x AS tgattnum, (ta0.tgat).n AS tgattpos
           FROM ( SELECT pg_trigger.oid AS tgoid,
                    information_schema._pg_expandarray(pg_trigger.tgattr) AS tgat
                   FROM pg_trigger) ta0) ta, pg_attribute a` + prettyWhere
	const width250 = ` SELECT current_database()::information_schema.sql_identifier AS trigger_catalog, n.nspname::information_schema.sql_identifier AS trigger_schema, t.tgname::information_schema.sql_identifier AS trigger_name,
    current_database()::information_schema.sql_identifier AS event_object_catalog, n.nspname::information_schema.sql_identifier AS event_object_schema, c.relname::information_schema.sql_identifier AS event_object_table,
    a.attname::information_schema.sql_identifier AS event_object_column
   FROM pg_namespace n, pg_class c, pg_trigger t,
    ( SELECT ta0.tgoid, (ta0.tgat).x AS tgattnum, (ta0.tgat).n AS tgattpos
           FROM ( SELECT pg_trigger.oid AS tgoid, information_schema._pg_expandarray(pg_trigger.tgattr) AS tgat
                   FROM pg_trigger) ta0) ta, pg_attribute a` + prettyWhere
	for _, route := range []struct {
		query string
		arg   any
		want  string
	}{
		{"SELECT pg_get_viewdef($1::oid) AS definition", oid, want},
		{"SELECT pg_get_viewdef($1::text) AS definition", tucRelation, want},
		{"SELECT pg_get_viewdef($1::oid,true) AS definition", oid, pretty},
		{"SELECT pg_get_viewdef($1::text,true) AS definition", tucRelation, pretty},
	} {
		s := fixture.Select(route.query, []string{"definition"}, []string{"TEXT"}, [][]any{{route.want}}, route.arg)
		both(s)
		itHeld(t, p, c, b.Recorder, route.query)(s)
	}
	const wrapped = "SELECT pg_get_viewdef($1::oid,$2::integer) AS definition"
	held := itHeld(t, p, c, b.Recorder, wrapped)
	for _, layout := range []struct {
		width int64
		want  string
	}{{0, pretty}, {100, width100}, {250, width250}} {
		s := fixture.Select(wrapped, []string{"definition"}, []string{"TEXT"}, [][]any{{layout.want}}, oid, layout.width)
		both(s)
		held(s)
	}
}

func tucNativeControls(t *testing.T, p *fixture.Pair, b fixture.Backend, both func(fixture.Step), populated fixture.Step) {
	t.Helper()
	retained := tucRetain(t, p, b, populated)
	var dump bytes.Buffer
	if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
		t.Fatal(err)
	}
	stream := dump.String()
	if !strings.Contains(stream, `CREATE TRIGGER "tuc_shape_selected" BEFORE UPDATE OF b`) {
		t.Fatal("dump omitted the stored UPDATE OF definition")
	}
	if strings.Contains(stream, "triggered_update_columns") {
		t.Fatal("dump serialized the virtual view or its rows")
	}
	if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
		t.Fatal(err)
	}
	both(tucSelect(false, tucRead, nil))
	if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(dump.Bytes())); err != nil {
		t.Fatal(err)
	}
	both(populated)
	retained()
}

func TestReferenceInfoTriggeredUpdateColumnsFeatureSmoke(t *testing.T) {
	tucScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, database string) {
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
		exec := func(q string) { run(fixture.Exec(q, 0)) }
		for _, q := range []string{
			"CREATE SCHEMA tuc_scope",
			"CREATE TABLE tuc_scope.tuc_data(a integer,b integer,c integer)",
			"CREATE FUNCTION public.tuc_identity() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RETURN NEW; END$$",
		} {
			exec(q)
		}
		query := tucRead + " WHERE trigger_schema IN ($1,$2)"
		project := func(want ...[]any) fixture.Step { return tucSelect(b.PG, query, want, "tuc_scope", "tuc_moved") }
		held := itHeld(t, p, c, b.Recorder, query)
		check := func(s fixture.Step) { run(s); held(s) }
		check(project())

		exec("CREATE TRIGGER tuc_selected BEFORE INSERT OR UPDATE OF b,a ON tuc_scope.tuc_data FOR EACH ROW WHEN (NEW.c>0) EXECUTE FUNCTION public.tuc_identity()")
		selected := func(name string) fixture.Step {
			return project(tucRow(database, "tuc_scope", name, "tuc_data", "a"), tucRow(database, "tuc_scope", name, "tuc_data", "b"))
		}
		check(selected("tuc_selected"))
		run(fixture.Prepared(selected("tuc_selected")))
		sibling := fixture.Select(`SELECT trigger_catalog,trigger_schema,trigger_name,event_object_catalog,event_object_schema,event_object_table,event_manipulation,action_timing,action_orientation,action_statement
FROM information_schema.triggers WHERE trigger_schema='tuc_scope' AND trigger_name='tuc_selected'`,
			[]string{"trigger_catalog", "trigger_schema", "trigger_name", "event_object_catalog", "event_object_schema", "event_object_table", "event_manipulation", "action_timing", "action_orientation", "action_statement"},
			[]string{"NAME", "NAME", "NAME", "NAME", "NAME", "NAME", "VARCHAR", "VARCHAR", "VARCHAR", "VARCHAR"},
			[][]any{
				{database, "tuc_scope", "tuc_selected", database, "tuc_scope", "tuc_data", "INSERT", "BEFORE", "ROW", "EXECUTE FUNCTION tuc_identity()"},
				{database, "tuc_scope", "tuc_selected", database, "tuc_scope", "tuc_data", "UPDATE", "BEFORE", "ROW", "EXECUTE FUNCTION tuc_identity()"},
			})
		sibling.Bag = true
		run(sibling)

		exec("CREATE TRIGGER tuc_plain BEFORE UPDATE ON tuc_scope.tuc_data FOR EACH ROW EXECUTE FUNCTION public.tuc_identity()")
		exec("CREATE TABLE tuc_scope.tuc_fk_parent(id integer PRIMARY KEY)")
		exec("CREATE TABLE tuc_scope.tuc_fk_child(id integer REFERENCES tuc_scope.tuc_fk_parent(id))")
		run(fixture.Select("SELECT count(*) AS n FROM pg_catalog.pg_trigger WHERE tgisinternal AND tgrelid IN ('tuc_scope.tuc_fk_parent'::regclass,'tuc_scope.tuc_fk_child'::regclass)",
			[]string{"n"}, []string{"INT8"}, [][]any{{int64(4)}}))
		check(selected("tuc_selected"))
		exec("ALTER TABLE tuc_scope.tuc_data DISABLE TRIGGER tuc_selected")
		check(selected("tuc_selected"))
		exec("ALTER TABLE tuc_scope.tuc_data ENABLE TRIGGER tuc_selected")
		check(selected("tuc_selected"))

		beforeRename := tucRetain(t, p, b, selected("tuc_selected"))
		exec("ALTER TRIGGER tuc_selected ON tuc_scope.tuc_data RENAME TO tuc_renamed")
		check(selected("tuc_renamed"))
		beforeRename()
		beforeReplace := tucRetain(t, p, b, selected("tuc_renamed"))
		exec("CREATE OR REPLACE TRIGGER tuc_renamed BEFORE UPDATE OF c ON tuc_scope.tuc_data FOR EACH ROW EXECUTE FUNCTION public.tuc_identity()")
		check(project(tucRow(database, "tuc_scope", "tuc_renamed", "tuc_data", "c")))
		beforeReplace()
		exec("ALTER TABLE tuc_scope.tuc_data RENAME COLUMN c TO renamed_c")
		check(project(tucRow(database, "tuc_scope", "tuc_renamed", "tuc_data", "renamed_c")))
		exec("ALTER TABLE tuc_scope.tuc_data RENAME TO tuc_renamed_data")
		check(project(tucRow(database, "tuc_scope", "tuc_renamed", "tuc_renamed_data", "renamed_c")))
		exec("CREATE SCHEMA tuc_moved")
		exec("ALTER TABLE tuc_scope.tuc_renamed_data SET SCHEMA tuc_moved")
		check(project(tucRow(database, "tuc_moved", "tuc_renamed", "tuc_renamed_data", "renamed_c")))
		exec("DROP TRIGGER tuc_renamed ON tuc_moved.tuc_renamed_data")
		check(project())

		// The child has a different physical attnum for b; its real clone
		// must resolve that column against the child, not against its parent.
		exec("CREATE TABLE tuc_scope.tuc_parent(a integer,b integer) PARTITION BY RANGE(a)")
		exec("CREATE TRIGGER tuc_partitioned BEFORE UPDATE OF b ON tuc_scope.tuc_parent FOR EACH ROW EXECUTE FUNCTION public.tuc_identity()")
		exec("CREATE TABLE tuc_scope.tuc_child(b integer,a integer)")
		exec("ALTER TABLE tuc_scope.tuc_parent ATTACH PARTITION tuc_scope.tuc_child FOR VALUES FROM (0) TO (10)")
		parent := tucRow(database, "tuc_scope", "tuc_partitioned", "tuc_parent", "b")
		child := tucRow(database, "tuc_scope", "tuc_partitioned", "tuc_child", "b")
		check(project(parent, child))
		exec("CREATE VIEW tuc_scope.tuc_view AS SELECT a,b FROM tuc_scope.tuc_parent")
		exec("CREATE TRIGGER tuc_statement BEFORE UPDATE OF b ON tuc_scope.tuc_view FOR EACH STATEMENT EXECUTE FUNCTION public.tuc_identity()")
		check(project(parent, child, tucRow(database, "tuc_scope", "tuc_statement", "tuc_view", "b")))
	}, "tuc_scope", "tuc_moved")
}

func TestReferenceInfoTriggeredUpdateColumnsDiagnostics(t *testing.T) {
	tucScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, database string) {
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
		for _, q := range []string{
			"CREATE SCHEMA tuc_diag",
			"CREATE TABLE tuc_diag.tuc_data(a integer,b integer)",
			"CREATE FUNCTION public.tuc_diag_identity() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RETURN NEW; END$$",
			"CREATE TRIGGER tuc_kept BEFORE UPDATE OF b,a ON tuc_diag.tuc_data FOR EACH ROW EXECUTE FUNCTION public.tuc_diag_identity()",
		} {
			run(fixture.Exec(q, 0))
		}
		want := tucSelect(b.PG, tucRead+" WHERE trigger_schema='tuc_diag'", [][]any{
			tucRow(database, "tuc_diag", "tuc_kept", "tuc_data", "a"),
			tucRow(database, "tuc_diag", "tuc_kept", "tuc_data", "b"),
		})
		check := func() { run(want); run(fixture.Prepared(want)) }
		check()
		missing := fixture.ControlsReferenceDiagnostic("42703", `column "missing" does not exist`)
		missing.Position = "8"
		for _, prepared := range []bool{false, true} {
			s := fixture.ErrorDiagnostic("SELECT missing FROM "+tucRelation, missing)
			s.SelectRows, s.Prepared, s.ErrorStage = true, prepared, "execute"
			if prepared {
				s.ErrorStage = "prepare"
			}
			run(s)
			check()
			for _, tc := range []struct{ query, code, message string }{
				{"CREATE OR REPLACE TRIGGER tuc_kept BEFORE UPDATE OF absent ON tuc_diag.tuc_data FOR EACH ROW EXECUTE FUNCTION public.tuc_diag_identity()", "42703", `column "absent" of relation "tuc_data" does not exist`},
				{"DROP TRIGGER absent ON tuc_diag.tuc_data", "42704", `trigger "absent" for table "tuc_data" does not exist`},
			} {
				s := fixture.ErrorDiagnostic(tc.query, fixture.ControlsReferenceDiagnostic(tc.code, tc.message))
				s.Prepared, s.ErrorStage = prepared, "execute"
				run(s)
				check()
			}
		}
	}, "tuc_diag")
}
