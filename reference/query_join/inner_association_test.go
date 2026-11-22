package reference_test

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

func TestMain(m *testing.M) {
	os.Exit(fixture.Main(m))
}

const joinAssociationBridgeQuery = `SELECT pkn.nspname AS pk_schema,pkc.relname AS pk_table,pka.attname AS pk_column,
 fkn.nspname AS fk_schema,fkc.relname AS fk_table,fka.attname AS fk_column,con.conname AS fk_name
 FROM pg_catalog.pg_namespace pkn,pg_catalog.pg_class pkc,pg_catalog.pg_attribute pka,
 pg_catalog.pg_namespace fkn,pg_catalog.pg_class fkc,pg_catalog.pg_attribute fka,pg_catalog.pg_constraint con
 WHERE pkn.oid=pkc.relnamespace AND pkc.oid=pka.attrelid AND con.confrelid=pkc.oid
 AND fkn.oid=fkc.relnamespace AND fkc.oid=fka.attrelid AND con.conrelid=fkc.oid
 AND pka.attnum>0 AND fka.attnum>0 AND con.contype='f' AND fkn.nspname=$1 AND fkc.relname=$2`

func joinAssociationScenario(t *testing.T, body func(*testing.T, *fixture.Pair, fixture.Backend, *sql.Conn)) {
	t.Helper()
	fixture.SchemaReferenceCleanup(t, "bridgeproof")
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			for _, q := range []string{
				"CREATE SCHEMA bridgeproof",
				"CREATE TABLE bridgeproof.p(id INT PRIMARY KEY)",
				"CREATE TABLE bridgeproof.c(pid INT REFERENCES bridgeproof.p(id),extra INT)",
				"CREATE TABLE bridgeproof.d(pid INT REFERENCES bridgeproof.p(id))",
			} {
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
			}
			body(t, p, b, c)
		})
	}
}

func joinAssociationSelection(table any) fixture.Step {
	var rows [][]any
	switch table {
	case "c":
		rows = [][]any{{"bridgeproof", "p", "id", "bridgeproof", "c", "pid", "c_pid_fkey"}, {"bridgeproof", "p", "id", "bridgeproof", "c", "extra", "c_pid_fkey"}}
	case "d":
		rows = [][]any{{"bridgeproof", "p", "id", "bridgeproof", "d", "pid", "d_pid_fkey"}}
	}
	s := fixture.Select(joinAssociationBridgeQuery, strings.Fields("pk_schema pk_table pk_column fk_schema fk_table fk_column fk_name"), strings.Fields("NAME NAME NAME NAME NAME NAME NAME"), rows, "bridgeproof", table)
	s.Bag = true
	return s
}

func TestReferenceQueryJoinsBridgeAssociation(t *testing.T) {
	joinAssociationScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		for _, table := range []any{"c", "d", "missing", nil} {
			for _, prepared := range []bool{false, true} {
				s := joinAssociationSelection(table)
				s.Prepared = prepared
				fixture.RunStep(t, p.Ctx, c, b.Recorder, s)
			}
		}
		ctx := context.WithValue(p.Ctx, fixture.RecorderKey{}, b.Recorder)
		stmt, err := c.PrepareContext(ctx, joinAssociationBridgeQuery)
		if err != nil {
			t.Fatal(err)
		}
		defer stmt.Close()
		held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: joinAssociationBridgeQuery}
		for _, table := range []any{"c", "d", "c", "missing", nil, "c"} {
			fixture.RunStep(t, p.Ctx, held, b.Recorder, joinAssociationSelection(table))
		}
	})
}

func TestReferenceQueryJoinsAssociationAuthority(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"association_reader"})
	joinAssociationScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
		run(fixture.Exec("CREATE ROLE association_reader", 0))
		run(fixture.Exec("GRANT USAGE ON SCHEMA bridgeproof TO association_reader", 0))
		defer func() {
			run(fixture.Exec("RESET ROLE", 0))
			run(fixture.Exec("GRANT EXECUTE ON FUNCTION pg_catalog.oideq(oid,oid) TO PUBLIC", 0))
		}()
		empty := strings.Replace(joinAssociationBridgeQuery, "WHERE ", "WHERE pkn.nspname=$3 AND ", 1)
		ctx := context.WithValue(p.Ctx, fixture.RecorderKey{}, b.Recorder)
		for _, tc := range []struct {
			query string
			args  []any
		}{{joinAssociationBridgeQuery, []any{"bridgeproof", "missing"}}, {empty, []any{"bridgeproof", "c", "association_missing_schema"}}} {
			stmt, err := c.PrepareContext(ctx, tc.query)
			if err != nil {
				t.Fatal(err)
			}
			defer stmt.Close()
			held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: tc.query}
			run(fixture.Exec("REVOKE EXECUTE ON FUNCTION pg_catalog.oideq(oid,oid) FROM PUBLIC", 0))
			run(fixture.Exec("SET ROLE association_reader", 0))
			for _, prepared := range []bool{false, true} {
				s := fixture.ErrorDiagnostic(tc.query, fixture.ControlsReferenceDiagnostic("42501", "permission denied for function oideq"), tc.args...)
				s.SelectRows, s.Prepared, s.ErrorStage = true, prepared, "execute"
				run(s)
			}
			s := fixture.ErrorDiagnostic(tc.query, fixture.ControlsReferenceDiagnostic("42501", "permission denied for function oideq"), tc.args...)
			s.SelectRows, s.ErrorStage = true, "execute"
			fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
			run(fixture.Exec("RESET ROLE", 0))
			run(fixture.Exec("GRANT EXECUTE ON FUNCTION pg_catalog.oideq(oid,oid) TO PUBLIC", 0))
			run(fixture.Exec("SET ROLE association_reader", 0))
			s = fixture.Select(tc.query, strings.Fields("pk_schema pk_table pk_column fk_schema fk_table fk_column fk_name"), strings.Fields("NAME NAME NAME NAME NAME NAME NAME"), nil, tc.args...)
			fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
			run(fixture.Exec("RESET ROLE", 0))
		}
	})
}

func TestReferenceQueryJoinsQuantifiedCallerFrame(t *testing.T) {
	p := fixture.NewScenario(t)
	rhs := "(SELECT v FROM (VALUES (1),(2),(2),(NULL::integer)) r(v) WHERE $2::boolean)"
	query := "SELECT $1::integer IN " + rhs + " AS member,$1::integer = ANY" + rhs +
		" AS equal_any,$1::integer > ANY" + rhs + " AS greater_any,$1::integer > ALL" + rhs + " AS greater_all"
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			ctx := context.WithValue(p.Ctx, fixture.RecorderKey{}, b.Recorder)
			stmt, err := c.PrepareContext(ctx, query)
			if err != nil {
				t.Fatal(err)
			}
			defer stmt.Close()
			held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: query}
			for _, tc := range []struct {
				arg      any
				nonempty bool
				row      []any
			}{
				{int64(1), true, []any{true, true, nil, false}},
				{int64(3), true, []any{nil, nil, true, nil}},
				{nil, true, []any{nil, nil, nil, nil}},
				{nil, false, []any{false, false, false, true}},
				{int64(1), true, []any{true, true, nil, false}},
			} {
				s := fixture.Select(query, strings.Fields("member equal_any greater_any greater_all"), strings.Fields("BOOL BOOL BOOL BOOL"), [][]any{tc.row}, tc.arg, tc.nonempty)
				for _, prepared := range []bool{false, true} {
					s.Prepared = prepared
					fixture.RunStep(t, p.Ctx, c, b.Recorder, s)
				}
				s.Prepared = false
				fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
			}
		})
	}
}

func TestReferenceQueryJoinsDerivedCallerStateRecheck(t *testing.T) {
	query := `SELECT d.val FROM (SELECT id,v+1 AS val FROM association_state_rows) d
 WHERE d.val<15 ORDER BY d.id FOR UPDATE`
	for _, route := range []string{"direct", "prepared", "held"} {
		t.Run(route, func(t *testing.T) {
			fixture.QueryLockScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, a, c *sql.Conn) {
				fixture.RunStep(t, p.Ctx, a, b.Recorder, fixture.Exec("CREATE TABLE association_state_rows(id integer PRIMARY KEY,v integer)", 0))
				reader := fixture.QueryLockBegin(t, p.Ctx, c)
				var x fixture.Executor = reader
				ctx := context.WithValue(p.Ctx, fixture.RecorderKey{}, b.Recorder)
				if route == "held" {
					stmt, err := reader.PrepareContext(ctx, query)
					if err != nil {
						t.Fatal(err)
					}
					// Later worker cleanups must cancel and join before this statement closes.
					t.Cleanup(func() { stmt.Close() })
					x = fixture.HeldStatement{Executor: reader, Statement: stmt, SQL: query}
				}
				ap, cp := 0, 0
				if b.PG {
					ap = fixture.LockPID(t, p.Ctx, a)
					// The transaction already owns c; issue the PID query through it.
					if err := reader.QueryRowContext(p.Ctx, "SELECT pg_backend_pid()").Scan(&cp); err != nil {
						t.Fatal(err)
					}
				}
				raw := fixture.RawNative
				if b.PG {
					raw = fixture.RawPostgres
				}
				for i, tc := range []struct {
					value  int64
					commit bool
					want   []int64
				}{
					{11, true, []int64{12}},
					{30, true, nil},
					{11, false, []int64{11}},
					{11, true, []int64{12}},
				} {
					count := []int64{0, 3, 3, 2}[i]
					fixture.RunStep(t, p.Ctx, a, b.Recorder, fixture.Exec("DELETE FROM association_state_rows", count))
					fixture.RunStep(t, p.Ctx, a, b.Recorder, fixture.Exec("INSERT INTO association_state_rows VALUES(1,10),(2,20)", 2))
					fixture.RunStep(t, p.Ctx, reader, b.Recorder, fixture.Exec("SAVEPOINT association_phase", 0))
					holder := fixture.QueryLockBegin(t, p.Ctx, a)
					fixture.RunStep(t, p.Ctx, holder, b.Recorder, fixture.Exec("UPDATE association_state_rows SET v=$1 WHERE id=1", 1, tc.value))
					finished := make(chan struct{})
					await := fixture.LockOperation(t, p.Ctx, func(ctx context.Context) fixture.RelationOutcome {
						defer close(finished)
						ctx = context.WithValue(ctx, fixture.RecorderKey{}, b.Recorder)
						return fixture.RowQuery(ctx, x, query, route == "prepared", raw)
					})
					fixture.RelationLockPending(t, p, b, cp, ap, 0, "", finished)
					// Neither a newly matching row nor a newly qualifying sibling was captured.
					fixture.RunStep(t, p.Ctx, holder, b.Recorder, fixture.Exec("INSERT INTO association_state_rows VALUES(0,5)", 1))
					fixture.RunStep(t, p.Ctx, holder, b.Recorder, fixture.Exec("UPDATE association_state_rows SET v=0 WHERE id=2", 1))
					var err error
					if tc.commit {
						err = holder.Commit()
					} else {
						err = holder.Rollback()
					}
					if err != nil {
						t.Fatal(err)
					}
					fixture.ViewValues(t, await(), "val", "INT4", tc.want...)
					fixture.RunStep(t, p.Ctx, reader, b.Recorder, fixture.Exec("ROLLBACK TO SAVEPOINT association_phase", 0))
					fixture.RunStep(t, p.Ctx, reader, b.Recorder, fixture.Exec("RELEASE SAVEPOINT association_phase", 0))
				}
			})
		})
	}
}

func TestReferenceQueryJoinsExpressionRecipe(t *testing.T) {
	p := fixture.NewScenario(t)
	query := "UPDATE association_recipe_write SET payload=payload+1 WHERE id=$1 RETURNING id,payload,proof"
	columns := strings.Fields("id payload proof")
	types := strings.Fields("INT4 INT4 BOOL")
	baseQuery := "SELECT id,payload FROM association_recipe_base ORDER BY id"
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := c.Close(); err != nil {
					t.Error(err)
				}
			}()
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("CREATE TABLE association_recipe_base(id INT PRIMARY KEY,payload INT)", 0))
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("INSERT INTO association_recipe_base VALUES(1,0)", 1))
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(`CREATE VIEW association_recipe_write AS
 SELECT id,payload,(SELECT n0.oid=n2.oid
 FROM pg_catalog.pg_namespace n0,pg_catalog.pg_namespace n1,pg_catalog.pg_namespace n2
 WHERE n0.oid=n2.oid AND n1.oid=n2.oid AND n1.nspname='pg_catalog') AS proof
 FROM association_recipe_base`, 0))
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select(query, columns, types, [][]any{{int64(1), int64(1), true}}, int64(1)))
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Prepared(fixture.Select(query, columns, types, [][]any{{int64(1), int64(2), true}}, int64(1))))

			ctx := context.WithValue(p.Ctx, fixture.RecorderKey{}, b.Recorder)
			stmt, err := c.PrepareContext(ctx, query)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := stmt.Close(); err != nil {
					t.Error(err)
				}
			}()
			held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: query}
			fixture.RunStep(t, p.Ctx, held, b.Recorder, fixture.Select(query, columns, types, [][]any{{int64(1), int64(3), true}}, int64(1)))
			for _, arg := range []any{int64(2), nil} {
				for _, route := range []struct {
					executor fixture.Executor
					prepared bool
				}{
					{c, false},
					{c, true},
					{held, false},
				} {
					s := fixture.Select(query, columns, types, nil, arg)
					s.Prepared = route.prepared
					fixture.RunStep(t, p.Ctx, route.executor, b.Recorder, s)
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select(baseQuery, strings.Fields("id payload"), strings.Fields("INT4 INT4"), [][]any{{int64(1), int64(3)}}))
				}
			}
			fixture.RunStep(t, p.Ctx, held, b.Recorder, fixture.Select(query, columns, types, [][]any{{int64(1), int64(4), true}}, int64(1)))
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select(baseQuery, strings.Fields("id payload"), strings.Fields("INT4 INT4"), [][]any{{int64(1), int64(4)}}))
		})
	}
}
