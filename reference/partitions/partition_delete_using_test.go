package reference_test

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

// partitionDeleteUsingTable creates a one-level hierarchy {name, name_1, name_2}
// holding the same rows for every strategy: name_1 owns k=1,2 and name_2 owns k=3
// (the HASH remainders were recorded from the oracle).
func partitionDeleteUsingTable(t *testing.T, run func(fixture.Step), strategy, name string) {
	t.Helper()
	bounds := map[string][2]string{
		"RANGE": {"FROM (0) TO (3)", "FROM (3) TO (10)"},
		"LIST":  {"IN (1,2)", "IN (3)"},
		"HASH":  {"WITH (MODULUS 2, REMAINDER 0)", "WITH (MODULUS 2, REMAINDER 1)"},
	}[strategy]
	run(fixture.Exec(fmt.Sprintf("CREATE TABLE %s(id int, k int) PARTITION BY %s(k)", name, strategy), 0))
	for i, bound := range bounds {
		run(fixture.Exec(fmt.Sprintf("CREATE TABLE %s_%d PARTITION OF %s FOR VALUES %s", name, i+1, name, bound), 0))
	}
	run(fixture.Exec("INSERT INTO "+name+" VALUES (1,1),(2,1),(3,1),(4,2),(5,2),(6,3),(7,3)", 7))
}

func TestReferencePartitionDeleteUsing(t *testing.T) {
	p := fixture.NewScenario(t)
	const dedupe = "a.k=b.k AND a.id>b.id"
	ids := func(table string, rows ...int64) fixture.Step {
		want := make([][]any, len(rows))
		for i, id := range rows {
			want[i] = []any{id}
		}
		return fixture.Select("SELECT id FROM "+table+" ORDER BY id", []string{"id"}, []string{"INT4"}, want)
	}
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			run := listCompoundDeleteRun(t, p, b, b.DB)
			strategies := []string{"RANGE", "LIST", "HASH"}
			for i, strategy := range strategies {
				// The separate source uses the next strategy.
				partitionDeleteUsingTable(t, run, strategy, "pd_"+strings.ToLower(strategy))
				partitionDeleteUsingTable(t, run, strategies[(i+1)%3], "ps_"+strings.ToLower(strategy))
			}
			for _, strategy := range strategies {
				root, other := "pd_"+strings.ToLower(strategy), "ps_"+strings.ToLower(strategy)
				for _, tc := range []struct {
					name, sql string
					count     int64
					rows      []int64
				}{
					{"root_self", "FROM " + root + " a USING " + root + " b WHERE " + dedupe, 4, []int64{1, 4, 6}},
					{"leaf_self", "FROM " + root + "_1 a USING " + root + "_1 b WHERE " + dedupe, 3, []int64{1, 4, 6, 7}},
					{"leaf2_self", "FROM " + root + "_2 a USING " + root + "_2 b WHERE " + dedupe, 1, []int64{1, 2, 3, 4, 5, 6}},
					{"root_using_leaf", "FROM " + root + " a USING " + root + "_1 b WHERE " + dedupe, 3, []int64{1, 4, 6, 7}},
					{"leaf_using_root", "FROM " + root + "_2 a USING " + root + " b WHERE " + dedupe, 1, []int64{1, 2, 3, 4, 5, 6}},
					{"other_hierarchy", "FROM " + root + " a USING " + other + " b WHERE " + dedupe, 4, []int64{1, 4, 6}},
					{"none", "FROM " + root + " a USING " + root + " b WHERE " + dedupe + " AND b.k>99", 0, []int64{1, 2, 3, 4, 5, 6, 7}},
				} {
					for _, route := range listCompoundDeleteRoutes {
						t.Run(strategy+"/"+tc.name+"/"+route.name, func(t *testing.T) {
							listCompoundDeleteRollback(t, p, b, func(run func(fixture.Step)) {
								run(listCompoundDeleteStep(route.prepared, tc.count, "DELETE "+tc.sql,
									"DELETE "+tc.sql+" AND b.k>=$1", int64(1)))
								run(ids(root, tc.rows...))
							})
						})
					}
				}
				t.Run(strategy+"/alias", func(t *testing.T) {
					for _, table := range []string{root, root + "_1"} {
						query := "DELETE FROM " + table + " a USING " + table + " b WHERE "
						run(fixture.ErrorDiagnostic(query+table+".k=b.k", fixture.Diagnostic{
							Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42P01",
							Message: `invalid reference to FROM-clause entry for table "` + table + `"`,
							Hint:    `Perhaps you meant to reference the table alias "a".`, Position: strconv.Itoa(len(query) + 1),
						}))
						run(fixture.ErrorDiagnostic("DELETE FROM "+table+" USING "+table+" WHERE "+table+".k=1", fixture.Diagnostic{
							Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42712",
							Message: `table name "` + table + `" specified more than once`,
						}))
					}
					run(ids(root, 1, 2, 3, 4, 5, 6, 7))
				})
			}
		})
	}
}

func TestReferencePartitionDeleteUsingHatchetDedupe(t *testing.T) {
	p := fixture.NewScenario(t)
	const day1, day2 = `"v1_event_20260806"`, `"v1_event_20260807"`
	dedupe := func(leaf string) string {
		return "DELETE FROM " + leaf + " a USING " + leaf + " b WHERE a.external_id=b.external_id AND a.seen_at=b.seen_at AND a.tenant_id=b.tenant_id AND a.id > b.id"
	}
	const ext, tenant, seen = "'11111111-1111-1111-1111-111111111111'", "'22222222-2222-2222-2222-222222222222'", "'2026-08-06 10:00:00+00'"
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			run := listCompoundDeleteRun(t, p, b, b.DB)
			run(fixture.Exec("CREATE TABLE v1_event(id bigint GENERATED ALWAYS AS IDENTITY, seen_at timestamptz NOT NULL, tenant_id uuid NOT NULL, external_id uuid, key text, PRIMARY KEY(tenant_id, seen_at, id)) PARTITION BY RANGE(seen_at)", 0))
			run(fixture.Exec("CREATE TABLE "+day1+" PARTITION OF v1_event FOR VALUES FROM ('2026-08-06 00:00:00+00') TO ('2026-08-07 00:00:00+00')", 0))
			run(fixture.Exec("CREATE TABLE "+day2+" PARTITION OF v1_event FOR VALUES FROM ('2026-08-07 00:00:00+00') TO ('2026-08-08 00:00:00+00')", 0))
			row := func(external, key string) string {
				return "(" + seen + "," + tenant + "," + external + ",'" + key + "')"
			}
			run(fixture.Exec("INSERT INTO v1_event(seen_at,tenant_id,external_id,key) VALUES "+
				row(ext, "a")+","+row(ext, "b")+","+row(ext, "c")+","+row("'33333333-3333-3333-3333-333333333333'", "d"), 4))
			run(fixture.Exec(dedupe(day2), 0))
			run(fixture.Exec(dedupe(day1), 2))
			run(fixture.Select("SELECT key FROM v1_event ORDER BY id", []string{"key"}, []string{"TEXT"}, [][]any{{"a"}, {"d"}}))
			run(fixture.Exec(dedupe(day1), 0))
		})
	}
}
