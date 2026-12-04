package reference_test

import (
	"fmt"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceListPartitionForeignKeyTruncate(t *testing.T) {
	listPartitionMutationScenario(t, func(t *testing.T, run func(fixture.Step), _ bool) {
		for _, q := range []string{
			"CREATE TABLE fk_tr_p(b text,id int,PRIMARY KEY(b,id)) PARTITION BY LIST(b)",
			"CREATE UNLOGGED TABLE fk_tr_p_default PARTITION OF fk_tr_p DEFAULT",
			"CREATE UNLOGGED TABLE fk_tr_p_b PARTITION OF fk_tr_p FOR VALUES IN ('b')",
			"CREATE TABLE fk_tr_c(route text,b text,pid int,FOREIGN KEY(b,pid) REFERENCES fk_tr_p(b,id) ON DELETE CASCADE) PARTITION BY LIST(route)",
			"CREATE UNLOGGED TABLE fk_tr_c_default PARTITION OF fk_tr_c DEFAULT",
			"CREATE UNLOGGED TABLE fk_tr_c_special PARTITION OF fk_tr_c FOR VALUES IN ('special')",
		} {
			run(fixture.Exec(q, 0))
		}
		run(fixture.Exec("INSERT INTO fk_tr_p VALUES ('a',1),('b',2)", 2))
		run(fixture.Exec("INSERT INTO fk_tr_c VALUES ('default','a',1),('special','a',1),('special','b',2)", 3))

		restrict := func(q, parent string) fixture.Step {
			s := fixture.ImplicitError(q, fixture.Diagnostic{
				Code:    "0A000",
				Message: "cannot truncate a table referenced in a foreign key constraint",
				Detail:  `Table "fk_tr_c" references "` + parent + `".`,
				Hint:    `Truncate table "fk_tr_c" at the same time, or use TRUNCATE ... CASCADE.`,
			})
			s.ErrorStage = "execute"
			return s
		}
		parentRows := func(values ...[]any) fixture.Step {
			return fixture.Select("SELECT id FROM fk_tr_p ORDER BY id", []string{"id"}, []string{"INT4"}, values)
		}
		childRows := func(table string, values ...[]any) fixture.Step {
			return fixture.Select("SELECT pid FROM "+table+" ORDER BY pid", []string{"pid"}, []string{"INT4"}, values)
		}
		a, b := []any{int64(1)}, []any{int64(2)}
		run(restrict("TRUNCATE fk_tr_p_default, fk_tr_c_default RESTRICT", "fk_tr_p_default"))
		run(fixture.Prepared(restrict("TRUNCATE fk_tr_p_b, fk_tr_p_default RESTRICT", "fk_tr_p_b")))
		run(parentRows(a, b))
		run(childRows("fk_tr_c_default", a))
		run(childRows("fk_tr_c_special", a, b))

		// All referencing partitions are truncated, including rows that
		// reference a surviving sibling of the named provider partition.
		run(fixture.Prepared(fixture.Exec("TRUNCATE fk_tr_p_default CASCADE", 0)))
		run(parentRows(b))
		run(childRows("fk_tr_c_default"))
		run(childRows("fk_tr_c_special"))
	})
}

func TestReferenceListPartitionForeignKeyDeleteOnlyPublication(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }
			run(fixture.Exec("CREATE TABLE fk_pub_root(id int) PARTITION BY LIST(id)", 0))
			run(fixture.Exec("CREATE TABLE fk_pub_leaf PARTITION OF fk_pub_root DEFAULT", 0))
			run(fixture.Exec("INSERT INTO fk_pub_root VALUES (1)", 1))
			run(fixture.Exec("CREATE TABLE fk_pub_pick(id int)", 0))
			run(fixture.Exec("INSERT INTO fk_pub_pick VALUES (1)", 1))
			t.Cleanup(func() {
				if _, err := b.DB.ExecContext(p.Ctx, "DROP PUBLICATION IF EXISTS fk_delete_pub"); err != nil {
					t.Error(err)
				}
			})
			run(fixture.Exec("CREATE PUBLICATION fk_delete_pub FOR TABLE fk_pub_leaf WITH (publish = 'delete')", 0))

			only := fixture.Exec("DELETE FROM ONLY fk_pub_root WHERE id=1", 0)
			run(only)
			run(fixture.Prepared(only))
			rejected := func(q string) fixture.Step {
				s := fixture.ImplicitError(q, fixture.Diagnostic{
					Code:    "55000",
					Message: `cannot delete from table "fk_pub_leaf" because it does not have a replica identity and publishes deletes`,
					Hint:    "To enable deleting from the table, set REPLICA IDENTITY using ALTER TABLE.",
				})
				s.ErrorStage = "execute"
				return s
			}
			for _, table := range []string{"fk_pub_root", "ONLY fk_pub_leaf"} {
				run(rejected("DELETE FROM " + table + " WHERE id=1"))
			}
			for _, form := range listPartitionMatchingDeletes {
				q := fmt.Sprintf(form.query, "ONLY fk_pub_root", "fk_pub_pick", "d.id=s.id")
				run(fixture.Exec(q, 0))
				run(fixture.Prepared(fixture.Exec(q, 0)))
				for _, table := range []string{"fk_pub_root", "fk_pub_leaf"} {
					q := fmt.Sprintf(form.query, table, "fk_pub_pick", "d.id=s.id")
					run(rejected(q))
					run(fixture.Prepared(rejected(q)))
				}
				for _, table := range []string{"fk_pub_leaf", "fk_pub_pick"} {
					run(fixture.Select("SELECT id FROM "+table, []string{"id"}, []string{"INT4"}, [][]any{{int64(1)}}))
				}
			}
		})
	}
}

func TestReferenceListPartitionForeignKeyDeleteRoutineBoundary(t *testing.T) {
	listPartitionMutationScenario(t, func(t *testing.T, run func(fixture.Step), pg bool) {
		run(fixture.Exec("CREATE TABLE fk_routine_root(id int) PARTITION BY LIST(id)", 0))
		run(fixture.Exec("CREATE TABLE fk_routine_leaf PARTITION OF fk_routine_root DEFAULT", 0))
		run(fixture.Exec("INSERT INTO fk_routine_root VALUES (1)", 1))
		const deleteRow = "DELETE FROM fk_routine_root WHERE id=1"
		run(fixture.Exec("CREATE FUNCTION fk_routine_delete() RETURNS int LANGUAGE SQL VOLATILE AS $$ "+deleteRow+"; SELECT 1; $$", 0))
		const call = "SELECT fk_routine_delete() AS result"
		if pg {
			run(fixture.Select(call, []string{"result"}, []string{"INT4"}, [][]any{{int64(1)}}))
		} else {
			// The native LIST DELETE route deliberately does not admit routines.
			s := fixture.ImplicitError(call, fixture.Diagnostic{
				Code:    "0A000",
				Message: "deleting from partition hierarchies is unsupported",
				Context: `SQL function "fk_routine_delete" statement 1`,
			})
			s.SelectRows = true
			run(s)
			run(fixture.Exec(deleteRow, 1))
		}
		run(fixture.Select("SELECT id FROM fk_routine_leaf", []string{"id"}, []string{"INT4"}, nil))
	})
}

func listPartitionMutationScenario(t *testing.T, body func(*testing.T, func(fixture.Step), bool)) {
	t.Helper()
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			body(t, func(s fixture.Step) { fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }, b.PG)
		})
	}
}
