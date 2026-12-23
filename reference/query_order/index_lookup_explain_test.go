package reference_test

import (
	"cmp"
	"database/sql"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

var indexLookupActual = regexp.MustCompile(`actual rows=([0-9.]+) loops=1`)

// indexLookupScan returns the plan line that reads table through index.
func indexLookupScan(t *testing.T, lines []string, index, table string) string {
	t.Helper()
	for _, line := range lines {
		if strings.Contains(line+" ", "Index Scan using "+index+" on "+table+" ") {
			return line
		}
	}
	t.Fatalf("no index scan using %s on %s:\n%s", index, table, strings.Join(lines, "\n"))
	return ""
}

func indexLookupPlan(t *testing.T, p *fixture.Pair, c fixture.Executor, query string, args ...any) []string {
	t.Helper()
	rows, err := c.QueryContext(p.Ctx, query, args...)
	if err != nil {
		t.Fatal(query, err)
	}
	return explainPlanRows(t, rows)
}

func indexLookupTables(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, rows int) {
	t.Helper()
	for _, q := range []string{
		"CREATE TABLE look_v%[1]d (id varchar(26) PRIMARY KEY, payload text)",
		"CREATE TABLE look_t%[1]d (id text PRIMARY KEY, payload text)",
		"CREATE TABLE look_i%[1]d (id integer PRIMARY KEY, payload text)",
		"CREATE TABLE look_b%[1]d (id bigint PRIMARY KEY, payload text)",
		"CREATE TABLE look_p%[1]d (a integer, b integer, payload text, PRIMARY KEY (a, b))",
	} {
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(fmt.Sprintf(q, rows), 0))
	}
	for table, values := range map[string]string{"v": "'k' || i, 'x'", "t": "'k' || i, 'x'", "i": "i, 'x'", "b": "i, 'x'", "p": "i, i, 'x'"} {
		name := fmt.Sprintf("look_%s%d", table, rows)
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(fmt.Sprintf("INSERT INTO %s SELECT %s FROM generate_series(1, %d) AS g(i)", name, values, rows), int64(rows)))
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("ANALYZE "+name, 0))
	}
}

func TestReferenceIndexLookupExplain(t *testing.T) {
	const analyze = "(ANALYZE, COSTS OFF, TIMING OFF, SUMMARY OFF, BUFFERS OFF) "
	sizes := []int{1000, 50000}
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c := analyzeConn(t, p, b)
			for _, rows := range sizes {
				indexLookupTables(t, p, b, c, rows)
			}
			for _, tc := range []struct {
				name, table, query string
				args               []any
				actual             string
				within             string // the statement around the query
			}{
				{name: "varchar", table: "v", query: "WHERE id = 'k77'", actual: "1"},
				{name: "varchar parameter", table: "v", query: "WHERE id = $1", args: []any{"k77"}, actual: "1"},
				{name: "text", table: "t", query: "WHERE 'k77' = id", actual: "1"},
				{name: "text parameter", table: "t", query: "WHERE id = $1", args: []any{"k77"}, actual: "1"},
				{name: "integer", table: "i", query: "WHERE id = $1", args: []any{int64(77)}, actual: "1"},
				{name: "bigint", table: "b", query: "WHERE id = $1", args: []any{int64(77)}, actual: "1"},
				{name: "bigint with integer literal", table: "b", query: "WHERE id = 77", actual: "1"},
				{name: "no match", table: "b", query: "WHERE id = -1", actual: "0"},
				{name: "prefix", table: "p", query: "WHERE a = $1", args: []any{int64(77)}, actual: "1"},
				{name: "whole key", table: "p", query: "WHERE b = 77 AND a = 77", actual: "1"},
				{name: "further conjuncts", table: "i", query: "WHERE payload LIKE 'x%' AND id = 77 AND length(payload) < 5", actual: "1"},
				{name: "for update", table: "v", query: "WHERE id = 'k77' FOR UPDATE", actual: "1"},
				{name: "for share", table: "v", query: "WHERE id = 'k77' FOR SHARE", actual: "1"},
				{name: "subquery", table: "i", query: "WHERE id = $1 OFFSET 0", args: []any{int64(77)}, actual: "1", within: "SELECT q.payload FROM (%s) AS q"},
				{name: "cte", table: "i", query: "WHERE id = $1", args: []any{int64(77)}, actual: "1", within: "WITH q AS MATERIALIZED (%s) SELECT payload FROM q"},
			} {
				check := func(t *testing.T, x fixture.Executor) {
					for _, rows := range sizes {
						table := fmt.Sprintf("look_%s%d", tc.table, rows)
						query := fmt.Sprintf(cmp.Or(tc.within, "%s"), "SELECT payload FROM "+table+" "+tc.query)
						indexLookupScan(t, indexLookupPlan(t, p, x, "EXPLAIN (COSTS OFF) "+query, tc.args...), table+"_pkey", table)
						held := analyzeHeld(t, p, x, "EXPLAIN "+analyze+query)
						for range 2 {
							result, err := held.Statement.QueryContext(p.Ctx, tc.args...)
							if err != nil {
								t.Fatal(err)
							}
							line := indexLookupScan(t, explainPlanRows(t, result), table+"_pkey", table)
							match := indexLookupActual.FindStringSubmatch(line)
							if match == nil || strings.TrimSuffix(match[1], ".00") != tc.actual {
								t.Fatalf("%d rows: %s", rows, line)
							}
						}
					}
				}
				t.Run(tc.name, func(t *testing.T) { check(t, c) })
				t.Run(tc.name+" in a transaction", func(t *testing.T) {
					tx, err := c.BeginTx(p.Ctx, nil)
					if err != nil {
						t.Fatal(err)
					}
					defer tx.Rollback()
					check(t, tx)
				})
			}
			for _, setting := range []string{"enable_indexscan", "enable_bitmapscan"} {
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("SET "+setting+" = off", 0))
			}
			for _, options := range []string{"(COSTS OFF) ", analyze} {
				if plan := strings.Join(indexLookupPlan(t, p, c, "EXPLAIN "+options+"SELECT payload FROM look_i1000 WHERE id = 77"), "\n"); strings.Contains(plan, "Index Scan") {
					t.Fatalf("index used with enable_indexscan off:\n%s", plan)
				}
			}
		})
	}
}
