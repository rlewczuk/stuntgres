package reference_test

import (
	"database/sql"
	"reflect"
	"testing"

	"stuntgres/reference/fixture"
)

var rtuColumns = []string{"specific_catalog", "specific_schema", "specific_name", "routine_catalog", "routine_schema", "routine_name", "table_catalog", "table_schema", "table_name"}
var rtuTypes = []string{"NAME", "NAME", "NAME", "NAME", "NAME", "NAME", "NAME", "NAME", "NAME"}
var rtuRoles = []string{"rtu_source", "rtu_owner", "rtu_reader", "rtu_set", "rtu_noinherit", "rtu_middle", "rtu_leaf"}

func rtuScenario(t *testing.T, body func(*testing.T, *fixture.Pair, fixture.Backend, *sql.Conn, string)) {
	t.Helper()
	fixture.SchemaReferenceCleanup(t, "rtu_private")
	fixture.SchemaReferenceCleanup(t, "rtu_moved")
	fixture.RoleReferenceCleanup(t, rtuRoles)
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			defer func() {
				for _, q := range []string{"RESET ROLE", "RESET SESSION AUTHORIZATION", "DROP SCHEMA IF EXISTS rtu_private CASCADE", "DROP SCHEMA IF EXISTS rtu_moved CASCADE"} {
					if _, err := c.ExecContext(p.Ctx, q); err != nil {
						t.Error(err)
					}
				}
			}()
			var database string
			if err := c.QueryRowContext(p.Ctx, "SELECT current_database()").Scan(&database); err != nil || database == "" {
				t.Fatalf("database=%q error=%v", database, err)
			}
			body(t, p, b, c, database)
		})
	}
}

func rtuMetadata(t *testing.T, columns []*sql.ColumnType, pg bool) {
	t.Helper()
	if len(columns) != 9 {
		t.Fatalf("columns=%v", columns)
	}
	for i, c := range columns {
		length, lengthOK := c.Length()
		precision, scale, decimalOK := c.DecimalSize()
		nullable, nullableOK := c.Nullable()
		scan := reflect.TypeFor[string]()
		if pg {
			scan = reflect.TypeFor[any]()
		}
		if c.Name() != rtuColumns[i] || c.DatabaseTypeName() != "NAME" || c.ScanType() != scan || length != 0 || lengthOK || precision != 0 || scale != 0 || decimalOK || nullable != !pg || nullableOK != !pg {
			t.Fatalf("column %d name=%s type=%s scan=%v length=%d/%t decimal=%d/%d/%t nullable=%t/%t", i, c.Name(), c.DatabaseTypeName(), c.ScanType(), length, lengthOK, precision, scale, decimalOK, nullable, nullableOK)
		}
	}
}

func rtuProjection(pg bool, where string, want [][]any) fixture.Step {
	s := fixture.Select("SELECT * FROM information_schema.routine_table_usage WHERE "+where, rtuColumns, rtuTypes, want)
	s.Bag = true
	s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
		columns, err := rows.ColumnTypes()
		if err != nil {
			t.Fatal(err)
		}
		rtuMetadata(t, columns, pg)
	}
	s.CheckRaw = func(t *testing.T, column, row int, value any) bool {
		_, ok := value.(string)
		if pg {
			_, ok = value.([]byte)
		}
		if !ok {
			t.Fatalf("raw NAME column %d row %d=%T(%v)", column, row, value, value)
		}
		return true // Normalized complete rows are compared independently.
	}
	return s
}

func rtuSetup(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, queries ...string) {
	t.Helper()
	for _, q := range queries {
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
	}
}
