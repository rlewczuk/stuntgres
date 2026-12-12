package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func intarrayGINScenario(t *testing.T, body func(*testing.T, *fixture.Pair, fixture.Backend, *sql.Conn)) {
	t.Helper()
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			body(t, p, b, c)
		})
	}
}

func intarrayGINRun(t *testing.T, p *fixture.Pair, b fixture.Backend, x fixture.Executor) func(fixture.Step) {
	t.Helper()
	return func(s fixture.Step) { fixture.RunStep(t, p.Ctx, x, b.Recorder, s) }
}

func intarrayGINHold(t *testing.T, p *fixture.Pair, c *sql.Conn, q string) fixture.HeldStatement {
	t.Helper()
	stmt, err := c.PrepareContext(p.Ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	return fixture.HeldStatement{Executor: c, Statement: stmt, SQL: q}
}

func intarrayGINIDs(b fixture.Backend, q string, ids []int64, args ...any) fixture.Step {
	var want [][]any
	for _, id := range ids {
		want = append(want, []any{id})
	}
	s := fixture.Select(q, []string{"id"}, []string{"INT4"}, want, args...)
	s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
		fixture.DriverBasicMetadata(t, rows, b.PG, s.Types, []bool{false})
	}
	return s
}

func intarrayGINClass(index, table, classSchema string) fixture.Step {
	return fixture.Select(`SELECT m.amname,c.opcname,n.nspname,f.opfname,c.opcdefault,i.indisvalid,i.indisready,i.indislive
		FROM pg_index i JOIN pg_class r ON r.oid=i.indexrelid JOIN pg_am m ON m.oid=r.relam
		JOIN pg_opclass c ON c.oid=i.indclass[0] AND c.opcmethod=m.oid
		JOIN pg_namespace n ON n.oid=c.opcnamespace
		JOIN pg_opfamily f ON f.oid=c.opcfamily AND f.opfmethod=m.oid AND f.opfnamespace=n.oid
		JOIN pg_depend d ON d.classid='pg_opclass'::regclass AND d.objid=c.oid AND d.deptype='e'
		JOIN pg_extension e ON d.refclassid='pg_extension'::regclass AND d.refobjid=e.oid AND e.extnamespace=n.oid
		WHERE r.oid=$1::regclass AND i.indrelid=$2::regclass AND e.extname='intarray'`,
		[]string{"amname", "opcname", "nspname", "opfname", "opcdefault", "indisvalid", "indisready", "indislive"},
		[]string{"NAME", "NAME", "NAME", "NAME", "BOOL", "BOOL", "BOOL", "BOOL"},
		[][]any{{"gin", "gin__int_ops", classSchema, "gin__int_ops", false, true, true, true}}, index, table)
}

func intarrayGINPendingLimit() fixture.Diagnostic {
	d := fixture.ControlsReferenceDiagnostic("22023", `value 63 out of bounds for option "gin_pending_list_limit"`)
	d.Detail = `Valid values are between "64" and "2147483647".`
	return d
}
