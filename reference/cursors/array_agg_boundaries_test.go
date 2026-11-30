package reference_test

import (
	"stuntgres/reference/fixture"
	"testing"
)

func TestReferenceArrayAggBoundaries(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }
			arrayAggSetup(run)
			for _, tc := range []struct{ q, want, action, token string }{
				{"SELECT array_agg(DISTINCT v ORDER BY v) FROM aa_array", "{{1,NULL},{3,4}}", "ordering", "v)"},
				{"SELECT array_agg(v ORDER BY v) FROM aa_array", "{{1,NULL},{3,4}}", "ordering", "v)"},
				{"SELECT array_agg(DISTINCT v) FROM aa_array WHERE id=1", "{{1,NULL}}", "DISTINCT", "v)"},
			} {
				s := arrayAggSelect(tc.q, "_INT4", [][]any{{tc.want}}, b.PG)
				if !b.PG {
					s = fixture.ImplicitError(tc.q, fixture.Diagnostic{Code: "0A000", Message: "aggregate " + tc.action + " is unsupported for type integer[]", Position: fixture.StringAggPosition(tc.q, tc.token, false)})
					s.SelectRows = true
				}
				fixture.ArrayAggBoth(run, s)
			}
			q := "SELECT array_agg(v) OVER () FROM aa_scalar WHERE id=1"
			s := arrayAggSelect(q, "_INT4", [][]any{{"{3}"}}, b.PG)
			fixture.ArrayAggBoth(run, s)
			q = "SELECT array_agg(v) FILTER(WHERE v IS NOT NULL) OVER () FROM aa_scalar WHERE id=1"
			s = arrayAggSelect(q, "_INT4", [][]any{{"{3}"}}, b.PG)
			if !b.PG {
				s = fixture.ImplicitError(q, fixture.Diagnostic{Code: "0A000", Message: "window aggregate FILTER is unsupported", Position: fixture.StringAggPosition(q, "FILTER", false)})
				s.SelectRows = true
			}
			fixture.ArrayAggBoth(run, s)
			for _, tc := range []struct{ q, code, msg, hint string }{
				{"SELECT array_agg() OVER ()", "42883", "function array_agg() does not exist", "No function matches the given name and argument types. You might need to add explicit type casts."},
				{"SELECT array_agg(NULL) OVER ()", "42725", "function array_agg(unknown) is not unique", "Could not choose a best candidate function. You might need to add explicit type casts."},
				{"SELECT array_agg(DISTINCT v) OVER () FROM aa_scalar", "0A000", "DISTINCT is not implemented for window functions", ""},
				{"SELECT array_agg(v ORDER BY id) OVER () FROM aa_scalar", "0A000", "aggregate ORDER BY is not implemented for window functions", ""},
			} {
				s = fixture.ImplicitError(tc.q, fixture.Diagnostic{Code: tc.code, Message: tc.msg, Hint: tc.hint, Position: "8"})
				s.SelectRows = true
				fixture.ArrayAggBoth(run, s)
			}
		})
	}
}

func TestReferenceBuiltinWindowArray(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }
			selectArrays := func(q string, names, types []string, rows [][]any, args ...any) fixture.Step {
				return fixture.ArrayReferenceSelect(q, names, types, types, rows, b.PG, args...)
			}
			run(fixture.Exec("CREATE TABLE wf(id int4,g int4,k int4,a int4)", 0))
			run(fixture.Exec("INSERT INTO wf VALUES (1,1,1,2),(2,1,1,2),(3,1,2,NULL),(4,1,3,8),(5,2,1,4)", 5))

			fixture.ArrayAggBoth(run, selectArrays("SELECT array_agg(a) OVER () AS whole FROM wf WHERE id=5",
				[]string{"whole"}, []string{"_INT4"}, [][]any{{"{4}"}}))
			fixture.ArrayAggBoth(run, selectArrays(`SELECT id,
				array_agg(g) OVER (PARTITION BY g) AS by_group,
				array_agg(a) OVER w AS peer_prefix,
				array_agg(a) OVER (PARTITION BY g ORDER BY id ROWS 1 PRECEDING) AS moving,
				array_agg(a) OVER (PARTITION BY g ORDER BY id ROWS 1 PRECEDING EXCLUDE CURRENT ROW) AS excluded,
				array_agg(a) OVER (PARTITION BY g ORDER BY id ROWS BETWEEN 1 PRECEDING AND 1 PRECEDING) AS previous,
				array_agg(a) OVER (ORDER BY id ROWS UNBOUNDED PRECEDING) AS growing,
				array_agg(a) OVER (ORDER BY id ROWS BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING) AS whole
				FROM wf WINDOW w AS (PARTITION BY g ORDER BY k) ORDER BY id`,
				[]string{"id", "by_group", "peer_prefix", "moving", "excluded", "previous", "growing", "whole"},
				[]string{"INT4", "_INT4", "_INT4", "_INT4", "_INT4", "_INT4", "_INT4", "_INT4"}, [][]any{
					{int64(1), "{1,1,1,1}", "{2,2}", "{2}", nil, nil, "{2}", "{2,2,NULL,8,4}"},
					{int64(2), "{1,1,1,1}", "{2,2}", "{2,2}", "{2}", "{2}", "{2,2}", "{2,2,NULL,8,4}"},
					{int64(3), "{1,1,1,1}", "{2,2,NULL}", "{2,NULL}", "{2}", "{2}", "{2,2,NULL}", "{2,2,NULL,8,4}"},
					{int64(4), "{1,1,1,1}", "{2,2,NULL,8}", "{NULL,8}", "{NULL}", "{NULL}", "{2,2,NULL,8}", "{2,2,NULL,8,4}"},
					{int64(5), "{2}", "{4}", "{4}", nil, nil, "{2,2,NULL,8,4}", "{2,2,NULL,8,4}"},
				}))
			fixture.ArrayAggBoth(run, selectArrays(`SELECT id,
				array_agg(a) OVER (PARTITION BY g ORDER BY k RANGE 1 PRECEDING) AS near_range,
				array_agg(a) OVER (PARTITION BY g ORDER BY k GROUPS 1 PRECEDING) AS near_groups,
				array_agg(a) OVER (PARTITION BY g ORDER BY gap RANGE 1 PRECEDING) AS gap_range,
				array_agg(a) OVER (PARTITION BY g ORDER BY gap GROUPS 1 PRECEDING) AS gap_groups
				FROM (SELECT wf.*, CASE WHEN id=4 THEN 4 ELSE k END AS gap FROM wf) AS keyed ORDER BY id`,
				[]string{"id", "near_range", "near_groups", "gap_range", "gap_groups"},
				[]string{"INT4", "_INT4", "_INT4", "_INT4", "_INT4"}, [][]any{
					{int64(1), "{2,2}", "{2,2}", "{2,2}", "{2,2}"},
					{int64(2), "{2,2}", "{2,2}", "{2,2}", "{2,2}"},
					{int64(3), "{2,2,NULL}", "{2,2,NULL}", "{2,2,NULL}", "{2,2,NULL}"},
					{int64(4), "{NULL,8}", "{NULL,8}", "{8}", "{NULL,8}"},
					{int64(5), "{4}", "{4}", "{4}", "{4}"},
				}))
			fixture.ArrayAggBoth(run, selectArrays(`SELECT
				array_agg(ARRAY[id,id+1]) OVER w AS growing,
				array_agg(CASE WHEN id=1 THEN '[0:1]={1,2}'::int4[] ELSE '[0:1]={2,3}'::int4[] END) OVER w AS bounded
				FROM wf WHERE id<=2 WINDOW w AS (ORDER BY id ROWS UNBOUNDED PRECEDING) ORDER BY id DESC`,
				[]string{"growing", "bounded"}, []string{"_INT4", "_INT4"},
				[][]any{{"{{1,2},{2,3}}", "[1:2][0:1]={{1,2},{2,3}}"}, {"{{1,2}}", "[1:1][0:1]={{1,2}}"}}))
			for _, prepared := range []bool{false, true} {
				q := `SELECT array_agg(CASE WHEN id=2 THEN NULL::int4[] ELSE ARRAY[id,id+1] END)
					OVER (ORDER BY id ROWS UNBOUNDED PRECEDING) AS growing FROM wf WHERE id<=2 ORDER BY id`
				arrayAggRuntimeError(t, p, b, q, prepared, fixture.Diagnostic{Code: "22004", Message: "cannot accumulate null arrays"}, "{{1,2}}")
			}
			fixture.ArrayAggBoth(run, selectArrays(`SELECT array_agg(8/(id-3))
				OVER (ORDER BY id ROWS 1 PRECEDING EXCLUDE CURRENT ROW) AS masked FROM wf WHERE id<=3 ORDER BY id`,
				[]string{"masked"}, []string{"_INT4"}, [][]any{{nil}, {"{-4}"}, {"{-8}"}}))

			// Observe the shortest prefix last. A restart at the same head would
			// also consume extra sequence values, even if it returned the right shapes.
			run(fixture.Exec("CREATE SEQUENCE wf_array_draw START WITH 1", 0))
			const volatile = `SELECT array_agg(nextval('wf_array_draw'))
				OVER (ORDER BY id ROWS UNBOUNDED PRECEDING) AS growing FROM wf WHERE id<=3 ORDER BY id DESC`
			run(selectArrays(volatile, []string{"growing"}, []string{"_INT8"}, [][]any{{"{1,2,3}"}, {"{1,2}"}, {"{1}"}}))
			run(fixture.Select("SELECT last_value FROM wf_array_draw", []string{"last_value"}, []string{"INT8"}, [][]any{{int64(3)}}))
			run(fixture.Prepared(selectArrays(volatile, []string{"growing"}, []string{"_INT8"}, [][]any{{"{4,5,6}"}, {"{4,5}"}, {"{4}"}})))
			run(fixture.Select("SELECT last_value FROM wf_array_draw", []string{"last_value"}, []string{"INT8"}, [][]any{{int64(6)}}))

			run(fixture.Exec("CREATE DOMAIN wf_element AS int4", 0))
			run(fixture.Exec(`CREATE VIEW wf_array_prefixes AS SELECT id,
				array_agg(a::wf_element) OVER (ORDER BY id ROWS UNBOUNDED PRECEDING) AS growing FROM wf`, 0))
			const view = "SELECT growing::text AS growing,pg_typeof(growing)::text AS family FROM wf_array_prefixes WHERE id<=2 ORDER BY id"
			fixture.ArrayAggBoth(run, fixture.Select(view, []string{"growing", "family"}, []string{"TEXT", "TEXT"},
				[][]any{{"{2}", "wf_element[]"}, {"{2,2}", "wf_element[]"}}))
			run(fixture.Exec("ALTER DOMAIN wf_element RENAME TO wf_element_moved", 0))
			fixture.ArrayAggBoth(run, fixture.Select(view, []string{"growing", "family"}, []string{"TEXT", "TEXT"},
				[][]any{{"{2}", "wf_element_moved[]"}, {"{2,2}", "wf_element_moved[]"}}))

			const q = `SELECT id,array_agg(CASE WHEN id >= $1::int4 THEN a END)
				OVER (PARTITION BY g ORDER BY id ROWS BETWEEN ($2::bigint) PRECEDING AND CURRENT ROW) AS moving
				FROM wf ORDER BY id`
			stmt, err := b.DB.PrepareContext(p.Ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			defer stmt.Close()
			held := fixture.HeldStatement{Executor: b.DB, Statement: stmt, SQL: q}
			for _, tc := range []struct {
				threshold any
				offset    int64
				values    []string
			}{
				{1, 1, []string{"{2}", "{2,2}", "{2,NULL}", "{NULL,8}", "{4}"}},
				{4, 1, []string{"{NULL}", "{NULL,NULL}", "{NULL,NULL}", "{NULL,8}", "{4}"}},
				{nil, 2, []string{"{NULL}", "{NULL,NULL}", "{NULL,NULL,NULL}", "{NULL,NULL,NULL}", "{NULL}"}},
			} {
				rows := make([][]any, len(tc.values))
				for i, value := range tc.values {
					rows[i] = []any{int64(i + 1), value}
				}
				fixture.RunStep(t, p.Ctx, held, b.Recorder,
					selectArrays(q, []string{"id", "moving"}, []string{"INT4", "_INT4"}, rows, tc.threshold, tc.offset))
			}

			run(fixture.Exec(`CREATE VIEW wf_held_array_prefixes AS SELECT id,
				array_agg(a) OVER (ORDER BY id ROWS UNBOUNDED PRECEDING) AS growing FROM wf`, 0))
			const heldViewQuery = "SELECT id,growing FROM wf_held_array_prefixes WHERE id<=2 ORDER BY id"
			viewStmt, err := b.DB.PrepareContext(p.Ctx, heldViewQuery)
			if err != nil {
				t.Fatal(err)
			}
			defer viewStmt.Close()
			heldView := fixture.HeldStatement{Executor: b.DB, Statement: viewStmt, SQL: heldViewQuery}
			checkView := func(secondPrefix string) {
				fixture.RunStep(t, p.Ctx, heldView, b.Recorder, selectArrays(heldViewQuery,
					[]string{"id", "growing"}, []string{"INT4", "_INT4"},
					[][]any{{int64(1), "{2}"}, {int64(2), secondPrefix}}))
			}
			checkView("{2,2}")
			run(fixture.Exec("ALTER TABLE wf RENAME COLUMN a TO moved_a", 0))
			checkView("{2,2}")
			run(fixture.Exec("UPDATE wf SET moved_a=8 WHERE id=2", 1))
			checkView("{2,8}")
		})
	}
}
