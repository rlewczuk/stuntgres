package reference_test

import (
	"fmt"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

// Each execution has its own transaction: a statement always considers the rows
// that its transaction wrote before.
func TestReferenceIndexLookupMutationExplain(t *testing.T) {
	const analyze = "EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF, SUMMARY OFF, BUFFERS OFF) "
	sizes := []int{1000, 50000}
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c := analyzeConn(t, p, b)
			for _, rows := range sizes {
				indexLookupTables(t, p, b, c, rows)
			}
			explain := func(t *testing.T, query string, args ...any) []string {
				t.Helper()
				tx, err := c.BeginTx(p.Ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback()
				return indexLookupPlan(t, p, tx, query, args...)
			}
			for _, tc := range []struct {
				name, table, query string // %s is the table.
				args               []any
				actual             string
			}{
				{"update varchar", "v", "UPDATE %s SET payload = 'y' WHERE id = 'k77'", nil, "1"},
				{"update varchar parameter", "v", "UPDATE %s SET payload = 'y' WHERE id = $1", []any{"k77"}, "1"},
				{"update integer parameter", "i", "UPDATE %s SET payload = 'y' WHERE id = $1", []any{int64(77)}, "1"},
				{"update key", "i", "UPDATE %s SET id = -id WHERE id = 77", nil, "1"},
				{"update alias returning", "b", "UPDATE %s AS q SET payload = 'y' WHERE q.id = 77 RETURNING q.payload", nil, "1"},
				{"update subquery", "i", "UPDATE %s SET payload = (SELECT 'z') WHERE id = 77", nil, "1"},
				{"update further conjunct", "i", "UPDATE %s SET payload = 'y' WHERE payload LIKE 'x%%' AND id = 77", nil, "1"},
				{"update no match", "i", "UPDATE %s SET payload = 'y' WHERE id = -1", nil, "0"},
				{"delete varchar", "v", "DELETE FROM %s WHERE id = 'k77'", nil, "1"},
				{"delete varchar parameter", "v", "DELETE FROM %s WHERE id = $1", []any{"k77"}, "1"},
				{"delete integer parameter", "i", "DELETE FROM %s WHERE id = $1", []any{int64(77)}, "1"},
				{"delete returning", "t", "DELETE FROM %s WHERE id = 'k77' RETURNING payload", nil, "1"},
				{"delete whole key", "p", "DELETE FROM %s WHERE b = 77 AND a = 77", nil, "1"},
				{"delete no match", "i", "DELETE FROM %s WHERE id = -1", nil, "0"},
				{"update in a cte", "i", "WITH q AS (UPDATE %s SET payload = 'y' WHERE id = 77 RETURNING payload) SELECT payload FROM q", nil, "1"},
				{"delete in a cte", "i", "WITH q AS (DELETE FROM %s WHERE id = 77 RETURNING payload) SELECT payload FROM q", nil, "1"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					for _, rows := range sizes {
						table := fmt.Sprintf("look_%s%d", tc.table, rows)
						query := fmt.Sprintf(tc.query, table)
						indexLookupScan(t, explain(t, "EXPLAIN (COSTS OFF) "+query, tc.args...), table+"_pkey", table)
						line := indexLookupScan(t, explain(t, analyze+query, tc.args...), table+"_pkey", table)
						if match := indexLookupActual.FindStringSubmatch(line); match == nil || strings.TrimSuffix(match[1], ".00") != tc.actual {
							t.Fatalf("%d rows: %s", rows, line)
						}
					}
				})
			}
			for _, setting := range []string{"enable_indexscan", "enable_bitmapscan"} {
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("SET "+setting+" = off", 0))
			}
			for _, options := range []string{"EXPLAIN (COSTS OFF) ", analyze} {
				for _, query := range []string{"UPDATE look_i1000 SET payload = 'y' WHERE id = 77", "DELETE FROM look_i1000 WHERE id = 77"} {
					if plan := strings.Join(explain(t, options+query), "\n"); strings.Contains(plan, "Index Scan") {
						t.Fatalf("index used with enable_indexscan off:\n%s", plan)
					}
				}
			}
		})
	}
}
