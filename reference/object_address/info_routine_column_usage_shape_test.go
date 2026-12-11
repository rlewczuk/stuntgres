package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceInfoRoutineColumnUsageShape(t *testing.T) {
	rcuScenario(t, func(c *rcuCase) {
		where := "routine_name='rcu_shape_r'"
		c.check(where, nil)
		var attributes [][]any
		for i, name := range rcuColumns {
			attributes = append(attributes, []any{int64(i + 1), name, "information_schema", "sql_identifier", "d", int64(19), int64(-1), false, int64(950), int64(0), false})
		}
		fixture.PgDescriptionExecutorRows(t, c.p, c.b, c.conn, fixture.Select(`SELECT a.attnum,a.attname,n.nspname,t.typname,t.typtype,t.typbasetype,a.atttypmod,a.attnotnull,a.attcollation,a.attndims,t.typnotnull FROM pg_catalog.pg_attribute a JOIN pg_catalog.pg_type t ON t.oid=a.atttypid JOIN pg_catalog.pg_namespace n ON n.oid=t.typnamespace WHERE a.attrelid='information_schema.routine_column_usage'::regclass AND a.attnum>0 ORDER BY a.attnum`, []string{"attnum", "attname", "nspname", "typname", "typtype", "typbasetype", "atttypmod", "attnotnull", "attcollation", "attndims", "typnotnull"}, []string{"INT2", "NAME", "NAME", "NAME", "CHAR", "OID", "INT4", "BOOL", "OID", "INT2", "BOOL"}, attributes))
		c.run(fixture.Select(`SELECT c.relkind,c.reltype=t.oid AS same_type,t.typrelid=c.oid AS same_relation,a.typelem=t.oid AS array_element,t.typarray=a.oid AS array_link FROM pg_catalog.pg_class c JOIN pg_catalog.pg_type t ON t.oid=c.reltype JOIN pg_catalog.pg_type a ON a.oid=t.typarray WHERE c.oid='information_schema.routine_column_usage'::regclass`, []string{"relkind", "same_type", "same_relation", "array_element", "array_link"}, []string{"CHAR", "BOOL", "BOOL", "BOOL", "BOOL"}, [][]any{{"v", true, true, true, true}}))
		c.exec("CREATE TABLE rcu_shape_t(a integer)", "CREATE FUNCTION rcu_shape_r() RETURNS integer BEGIN ATOMIC SELECT a FROM rcu_shape_t; END")
		want := [][]any{c.row("public", "rcu_shape_r", "", "public", "rcu_shape_t", "a")}
		c.check(where, want)
		c.held(where)(want)
		for _, step := range []fixture.Step{rcuProjection(c.b.PG, where, want), rcuProjection(c.b.PG, "FALSE", nil), rcuProjection(c.b.PG, "column_name=NULL::information_schema.sql_identifier", nil)} {
			for _, prepared := range []bool{false, true} {
				rows, closeQuery, err := fixture.TransactionQuery(c.p.Ctx, c.conn, step.Query, prepared)
				if err != nil {
					t.Fatal(err)
				}
				func() {
					defer func() {
						if err := closeQuery(); err != nil {
							t.Error(err)
						}
					}()
					columns, err := rows.ColumnTypes()
					if err != nil {
						t.Fatal(err)
					}
					rcuMetadata(t, columns, c.b.PG)
					count := 0
					for rows.Next() {
						values, dest := make([]any, 10), make([]any, 10)
						for i := range values {
							dest[i] = &values[i]
						}
						if err := rows.Scan(dest...); err != nil {
							t.Fatal(err)
						}
						for i, value := range values {
							step.CheckRaw(t, i, count, value)
						}
						count++
					}
					if err := rows.Err(); err != nil || count != len(step.Rows) {
						t.Fatalf("count=%d error=%v", count, err)
					}
					if err := rows.Close(); err != nil {
						t.Fatal(err)
					}
					rcuMetadata(t, columns, c.b.PG)
				}()
			}
		}
	})
}

func TestReferenceInfoRoutineColumnUsageDiagnostics(t *testing.T) {
	rcuScenario(t, func(c *rcuCase) {
		for _, name := range []string{"missing", "sequence_name"} {
			d := fixture.ControlsReferenceDiagnostic("42703", `column "`+name+`" does not exist`)
			d.Position = "8"
			for _, prepared := range []bool{false, true} {
				s := fixture.ErrorDiagnostic("SELECT "+name+" FROM information_schema.routine_column_usage", d)
				s.SelectRows, s.Prepared, s.ErrorStage = true, prepared, "execute"
				if prepared {
					s.ErrorStage = "prepare"
				}
				c.run(s)
			}
		}
		c.exec("CREATE TABLE rcu_drop_t(a integer)", "CREATE FUNCTION rcu_drop_r() RETURNS integer BEGIN ATOMIC SELECT a FROM rcu_drop_t; END")
		want := [][]any{c.row("public", "rcu_drop_r", "", "public", "rcu_drop_t", "a")}
		for _, prepared := range []bool{false, true} {
			s := fixture.ErrorDiagnostic("ALTER TABLE rcu_drop_t DROP COLUMN a RESTRICT", rcuRestrict("rcu_drop_t", "a", "rcu_drop_r", ""))
			s.Prepared = prepared
			c.run(s)
			c.check("routine_name='rcu_drop_r'", want)
			d := fixture.ControlsReferenceDiagnostic("2BP01", "cannot drop table rcu_drop_t because other objects depend on it")
			d.Detail, d.Hint = "function rcu_drop_r() depends on table rcu_drop_t", "Use DROP ... CASCADE to drop the dependent objects too."
			s = fixture.ErrorDiagnostic("DROP TABLE rcu_drop_t RESTRICT", d)
			s.Prepared = prepared
			c.run(s)
			c.check("routine_name='rcu_drop_r'", want)
		}
		c.exec("ALTER TABLE rcu_drop_t DROP COLUMN a CASCADE")
		c.check("routine_name='rcu_drop_r'", nil)
		c.run(fixture.Select("SELECT proname FROM pg_catalog.pg_proc WHERE proname='rcu_drop_r'", []string{"proname"}, []string{"NAME"}, nil))
	})
}
