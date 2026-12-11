package reference_test

import (
	"database/sql"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

var rcuColumns = []string{"specific_catalog", "specific_schema", "specific_name", "routine_catalog", "routine_schema", "routine_name", "table_catalog", "table_schema", "table_name", "column_name"}
var rcuTypes = []string{"NAME", "NAME", "NAME", "NAME", "NAME", "NAME", "NAME", "NAME", "NAME", "NAME"}
var rcuRoles = []string{"rcu_owner", "rcu_reader", "rcu_set", "rcu_noinherit", "rcu_middle", "rcu_leaf", "rcu_broken", "rcu_routine_owner"}

type rcuCase struct {
	t        *testing.T
	p        *fixture.Pair
	b        fixture.Backend
	conn     *sql.Conn
	recorder *fixture.Recorder
	notices  *[]fixture.Diagnostic
	database string
}

func rcuScenario(t *testing.T, body func(*rcuCase)) {
	t.Helper()
	fixture.SchemaReferenceCleanup(t, "rcu_private")
	fixture.SchemaReferenceCleanup(t, "rcu_moved")
	fixture.RoleReferenceCleanup(t, rcuRoles)
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			var notices []fixture.Diagnostic
			_, conn, recorder := fixture.NoticeReferencePool(t, p, b.PG, &notices)
			t.Cleanup(func() {
				defer conn.Close()
				for _, q := range []string{"ROLLBACK", "RESET ROLE", "RESET SESSION AUTHORIZATION", "DROP SCHEMA IF EXISTS rcu_private CASCADE", "DROP SCHEMA IF EXISTS rcu_moved CASCADE"} {
					if _, err := conn.ExecContext(p.Ctx, q); err != nil {
						t.Error(err)
					}
				}
			})
			var database string
			if err := conn.QueryRowContext(p.Ctx, "SELECT current_database()").Scan(&database); err != nil || database == "" {
				t.Fatalf("database=%q error=%v", database, err)
			}
			body(&rcuCase{t, p, b, conn, recorder, &notices, database})
		})
	}
}

func (c *rcuCase) run(s fixture.Step) {
	c.t.Helper()
	fixture.RunStep(c.t, c.p.Ctx, c.conn, c.recorder, s)
}
func (c *rcuCase) exec(queries ...string) {
	c.t.Helper()
	for _, q := range queries {
		c.run(fixture.Exec(q, 0))
	}
}
func (c *rcuCase) row(schema, name, inputs, tableSchema, table, column string) []any {
	c.t.Helper()
	id := rcuIdentity(c.t, c.p, c.conn, schema, name, inputs)
	return []any{c.database, schema, id, c.database, schema, name, c.database, tableSchema, table, column}
}
func (c *rcuCase) check(where string, want [][]any) {
	c.t.Helper()
	s := rcuProjection(c.b.PG, where, want)
	c.run(s)
	c.run(fixture.Prepared(s))
}
func (c *rcuCase) held(where string) func([][]any) {
	c.t.Helper()
	query := rcuProjection(c.b.PG, where, nil).Query
	stmt, err := c.conn.PrepareContext(c.p.Ctx, query)
	if err != nil {
		c.t.Fatal(err)
	}
	c.t.Cleanup(func() { _ = stmt.Close() })
	held := fixture.HeldStatement{Executor: c.conn, Statement: stmt, SQL: query}
	run := func(s fixture.Step) { fixture.RunStep(c.t, c.p.Ctx, held, c.recorder, s) }
	return func(want [][]any) { run(rcuProjection(c.b.PG, where, want)) }
}

func rcuMetadata(t *testing.T, columns []*sql.ColumnType, pg bool) {
	t.Helper()
	if len(columns) != 10 {
		t.Fatalf("columns=%d want 10", len(columns))
	}
	for i, c := range columns {
		length, lengthOK := c.Length()
		precision, scale, decimalOK := c.DecimalSize()
		nullable, nullableOK := c.Nullable()
		scan := reflect.TypeFor[string]()
		if pg {
			scan = reflect.TypeFor[any]()
		}
		if c.Name() != rcuColumns[i] || c.DatabaseTypeName() != "NAME" || c.ScanType() != scan || length != 0 || lengthOK || precision != 0 || scale != 0 || decimalOK || nullable != !pg || nullableOK != !pg {
			t.Fatalf("column %d name=%s type=%s scan=%v length=%d/%t decimal=%d/%d/%t nullable=%t/%t", i, c.Name(), c.DatabaseTypeName(), c.ScanType(), length, lengthOK, precision, scale, decimalOK, nullable, nullableOK)
		}
	}
}

func rcuProjection(pg bool, where string, want [][]any) fixture.Step {
	s := fixture.Select("SELECT * FROM information_schema.routine_column_usage WHERE "+where, rcuColumns, rcuTypes, want)
	s.Bag = true
	s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
		columns, err := rows.ColumnTypes()
		if err != nil {
			t.Fatal(err)
		}
		rcuMetadata(t, columns, pg)
	}
	s.CheckRaw = func(t *testing.T, column, row int, value any) bool {
		text, ok := value.(string)
		if pg {
			bytes, bytesOK := value.([]byte)
			text, ok = string(bytes), bytesOK
		}
		if !ok {
			t.Fatalf("raw NAME column %d=%T(%v)", column, value, value)
		}
		for _, candidate := range want {
			if candidate[column] == text {
				return true
			}
		}
		t.Fatalf("unexpected raw NAME column %d=%q", column, text)
		return true
	}
	return s
}

// Released object-description wording; the root confirms all fields with PG18.6.
func rcuRestrict(table, column, routine, inputs string) fixture.Diagnostic {
	d := fixture.ControlsReferenceDiagnostic("2BP01", "cannot drop column "+column+" of table "+table+" because other objects depend on it")
	d.Detail = "function " + routine + "(" + inputs + ") depends on column " + column + " of table " + table
	d.Hint = "Use DROP ... CASCADE to drop the dependent objects too."
	return d
}

// Resolve generated identity independently of the usage/dependency views.
func rcuIdentity(t *testing.T, p *fixture.Pair, conn *sql.Conn, schema, name, inputs string) string {
	t.Helper()
	var oid int64
	quote := func(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
	if err := conn.QueryRowContext(p.Ctx, "SELECT $1::regprocedure::oid", quote(schema)+"."+quote(name)+"("+inputs+")").Scan(&oid); err != nil || oid <= 0 {
		t.Fatalf("routine oid=%d error=%v", oid, err)
	}
	suffix := "_" + strconv.FormatInt(oid, 10)
	prefix := []rune(name)
	for len(string(prefix))+len(suffix) > 63 {
		prefix = prefix[:len(prefix)-1]
	}
	return string(prefix) + suffix
}
