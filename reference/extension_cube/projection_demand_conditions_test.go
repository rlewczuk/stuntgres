package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

// Every condition over computed columns is tested, though the first of them to
// run evaluates the column for the others.
func TestReferenceProjectionDemandConditions(t *testing.T) {
	const (
		found = "exists (select 1 from a r where r.y = t.x)"
		one   = found + " and t.x = 77"
	)
	conditions := []struct {
		where string
		ids   []int // Of the rows that qualify.
	}{
		{where: one},
		{where: "not exists (select 1 from a r where r.y = t.x + 100) and t.x = 77"},
		{where: "(select max(y) from a r where r.y >= t.x) > 0 and t.x = 77"},
		{where: "t.x = 77 and " + found + " and t.x > 0"},
		{where: found + " and t.x = 77 and t.x > 0"},
		{where: found + " and t.x > 0 and t.x = 77"},
		{where: found + " and t.x > 2 and t.x < 5", ids: []int{2, 3}},
	}
	projectionScenario(t, []string{
		"CREATE TABLE a(id int,x int,y int)",
		"INSERT INTO a SELECT g,g,g+1 FROM generate_series(1,5) g",
		"CREATE VIEW ax AS SELECT id,x+1 AS x FROM a",
		"CREATE VIEW ad AS SELECT id,100/(id-3) AS x FROM a",
	}, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, exec func(...string)) {
		run := func(s fixture.Step) {
			t.Helper()
			fixture.RunStep(t, p.Ctx, c, b.Recorder, s)
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Prepared(s))
		}
		selected := func(query string, ids []int, args ...any) fixture.Step {
			want := [][]any{}
			for _, id := range ids {
				want = append(want, projectionRow(id))
			}
			s := fixture.Select(query, []string{"id"}, []string{"INT4"}, want, args...)
			s.Bag = true
			return s
		}
		rows := func(query string, ids []int, args ...any) {
			t.Helper()
			run(selected(query, ids, args...))
		}
		// A write that changes rows runs once and is rolled back.
		once := func(s fixture.Step) {
			t.Helper()
			exec("BEGIN")
			fixture.RunStep(t, p.Ctx, c, b.Recorder, s)
			exec("ROLLBACK")
		}
		writes := func(query string, count int64) {
			t.Helper()
			once(fixture.Exec(query, count))
		}
		for _, source := range []string{"(select id,x+1 as x from a) t", "ax t"} {
			for _, tc := range conditions {
				query := "select t.id from " + source + " where " + tc.where
				rows(query, tc.ids)
				writes("delete from a where id in ("+query+")", int64(len(tc.ids)))
			}
			rows("select t.id from "+source+" where "+found+" and t.x = $1::int", nil, int64(77))

			// The other statements and clauses that test conditions.
			for _, condition := range []struct {
				sql string
				ids []int
			}{{sql: one}, {sql: found + " and t.x > 2 and t.x < 5", ids: []int{2, 3}}} {
				where := " where a.id = t.id and " + condition.sql
				count := int64(len(condition.ids))
				writes("update a set y = y from "+source+where, count)
				writes("delete from a using "+source+where, count)
				writes("update a set y = y where exists (select 1 from "+source+where+")", count)
				once(selected("delete from a using "+source+where+" returning a.id", condition.ids))
				once(selected("merge into a using "+source+" on a.id = t.id and "+condition.sql+
					" when matched then delete returning a.id", condition.ids))
			}
			rows("select t.id from a o join "+source+" on o.id = t.id and "+one, nil)
			rows("select o.id from a o left join "+source+" on o.id = t.id and "+one+" where t.id is not null", nil)
			rows("select t.id from "+source+" where "+one+" for update", nil)
			rows("select t.id from "+source+" group by t.id,t.x having "+one, nil)

			// Each rescan tests the conditions again.
			rows("select o.id from a o where exists (select 1 from "+source+" where "+found+" and t.x = 77 and t.id = o.id)", nil)
			rows("select s.id from (values (3),(77)) v(k), lateral (select t.id from "+source+" where "+found+" and t.x = v.k) s", []int{2})
		}

		// No subquery is needed when the column calls nothing: the first
		// condition that reads it keeps its value for the others.
		plain := "(select id,coalesce(x,0) as x from a) t"
		rows("select t.id from "+plain+" where t.x > 0 and t.x = 77", nil)
		rows("select t.id from "+plain+" where t.x > 0 and t.x > 2 and t.x < 5", []int{3, 4})
		rows("select t.id from a o join "+plain+" on o.id = t.id and t.x > o.id - 9 and t.x > o.id + 70", nil)
		writes("delete from a where id in (select t.id from "+plain+" where t.x > 0 and t.x = 77)", 0)

		// A condition that reads no computed column is still tested first.
		for _, source := range []string{"(select id,100/(id-3) as x from a) t", "ad t"} {
			for _, where := range []string{
				"t.x > -200 and t.id <> 3",
				found + " is not null and t.x > -200 and t.x < 200 and t.id <> 3",
			} {
				rows("select t.id from "+source+" where "+where, []int{1, 2, 4, 5})
			}
		}

		// Parallel plans leave these conditions to the same filter.
		exec("SET debug_parallel_query=on")
		rows("select t.id from ax t where "+one, nil)
		exec("RESET debug_parallel_query")
	})
}
