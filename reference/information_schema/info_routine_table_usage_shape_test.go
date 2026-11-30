package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceInfoRoutineTableUsageShape(t *testing.T) {
	rtuScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, database string) {
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
		empty := rtuProjection(b.PG, "routine_name='rtu_shape_use'", nil)
		run(empty)
		run(fixture.Prepared(empty))
		var attributes [][]any
		for i, name := range rtuColumns {
			attributes = append(attributes, []any{int64(i + 1), name, "information_schema", "sql_identifier", "d", int64(19), int64(-1), false, int64(950), int64(0), false})
		}
		fixture.PgDescriptionExecutorRows(t, p, b, c, fixture.Select(`SELECT a.attnum,a.attname,n.nspname,t.typname,t.typtype,t.typbasetype,a.atttypmod,a.attnotnull,a.attcollation,a.attndims,t.typnotnull FROM pg_catalog.pg_attribute a JOIN pg_catalog.pg_type t ON t.oid=a.atttypid JOIN pg_catalog.pg_namespace n ON n.oid=t.typnamespace WHERE a.attrelid='information_schema.routine_table_usage'::regclass AND a.attnum>0 ORDER BY a.attnum`, []string{"attnum", "attname", "nspname", "typname", "typtype", "typbasetype", "atttypmod", "attnotnull", "attcollation", "attndims", "typnotnull"}, []string{"INT2", "NAME", "NAME", "NAME", "CHAR", "OID", "INT4", "BOOL", "OID", "INT2", "BOOL"}, attributes))
		run(fixture.Select(`SELECT c.reltype=t.oid AS same_type,t.typrelid=c.oid AS same_relation,a.typelem=t.oid AS array_element,t.typarray=a.oid AS array_link FROM pg_catalog.pg_class c JOIN pg_catalog.pg_type t ON t.oid=c.reltype JOIN pg_catalog.pg_type a ON a.oid=t.typarray WHERE c.oid='information_schema.routine_table_usage'::regclass`, []string{"same_type", "same_relation", "array_element", "array_link"}, []string{"BOOL", "BOOL", "BOOL", "BOOL"}, [][]any{{true, true, true, true}}))
		rtuSetup(t, p, b, c, "CREATE TABLE rtu_shape_t(a integer)", "CREATE FUNCTION rtu_shape_use() RETURNS integer BEGIN ATOMIC SELECT a FROM rtu_shape_t; END")
		id := rsuIdentity(t, p, c, "public", "rtu_shape_use", "")
		s := rtuProjection(b.PG, "routine_name='rtu_shape_use'", [][]any{rsuRow(database, "public", "rtu_shape_use", id, "public", "rtu_shape_t")})
		run(s)
		run(fixture.Prepared(s))
		rsuHeld(t, p, c, b.Recorder, s.Query)(s)
		for _, step := range []fixture.Step{s, rtuProjection(b.PG, "FALSE", nil)} {
			for _, prepared := range []bool{false, true} {
				func() {
					rows, closeQuery, err := fixture.TransactionQuery(p.Ctx, c, step.Query, prepared)
					if err != nil {
						t.Fatal(err)
					}
					defer func() {
						if err := closeQuery(); err != nil {
							t.Error(err)
						}
					}()
					columns, err := rows.ColumnTypes()
					if err != nil {
						t.Fatal(err)
					}
					rtuMetadata(t, columns, b.PG)
					count := 0
					for rows.Next() {
						values := make([]any, 9)
						dest := make([]any, 9)
						for i := range values {
							dest[i] = &values[i]
						}
						if err := rows.Scan(dest...); err != nil {
							t.Fatal(err)
						}
						for i, v := range values {
							step.CheckRaw(t, i, count, v)
						}
						count++
					}
					if err := rows.Err(); err != nil || count != len(step.Rows) {
						t.Fatalf("rows=%d error=%v", count, err)
					}
					if err := rows.Close(); err != nil {
						t.Fatal(err)
					}
					rtuMetadata(t, columns, b.PG)
				}()
			}
		}
	})
}

func TestReferenceInfoRoutineTableUsageDiagnostics(t *testing.T) {
	rtuScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, database string) {
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
		d := fixture.ControlsReferenceDiagnostic("42703", `column "missing" does not exist`)
		d.Position = "8"
		for _, prepared := range []bool{false, true} {
			s := fixture.ErrorDiagnostic("SELECT missing FROM information_schema.routine_table_usage", d)
			s.SelectRows, s.Prepared, s.ErrorStage = true, prepared, "execute"
			if prepared {
				s.ErrorStage = "prepare"
			}
			run(s)
		}
		rtuSetup(t, p, b, c, "CREATE TABLE rtu_diag_t(a integer)", "CREATE FUNCTION rtu_diag_use() RETURNS integer BEGIN ATOMIC SELECT a FROM rtu_diag_t; END")
		id := rsuIdentity(t, p, c, "public", "rtu_diag_use", "")
		d = fixture.ControlsReferenceDiagnostic("2BP01", "cannot drop table rtu_diag_t because other objects depend on it")
		d.Detail = "function rtu_diag_use() depends on table rtu_diag_t"
		d.Hint = "Use DROP ... CASCADE to drop the dependent objects too."
		s := fixture.ErrorDiagnostic("DROP TABLE rtu_diag_t RESTRICT", d)
		s.ErrorStage = "execute"
		run(s)
		run(rtuProjection(b.PG, "routine_name='rtu_diag_use'", [][]any{rsuRow(database, "public", "rtu_diag_use", id, "public", "rtu_diag_t")}))
		run(fixture.Select("SELECT 1 AS alive", []string{"alive"}, []string{"INT4"}, [][]any{{int64(1)}}))
	})
}
