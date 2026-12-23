package reference_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

// The filter runs on the rows that satisfy all index conditions, and on no
// other: the rows that a volatile function sees are those of PostgreSQL.
func TestReferenceIndexScanEffects(t *testing.T) {
	p := fixture.NewScenario(t)
	seen := map[string]string{}
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c := analyzeConn(t, p, b)
			run := func(q string, count int64) {
				t.Helper()
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, count))
			}
			for _, q := range []string{
				"CREATE TABLE look (id integer, a integer, b integer, c text)",
				"CREATE TABLE look_log (id integer)",
				"CREATE FUNCTION look_see(integer) RETURNS boolean LANGUAGE plpgsql VOLATILE AS 'BEGIN INSERT INTO look_log VALUES ($1); RETURN $1 % 2 = 0; END'",
				"CREATE FUNCTION look_fail(integer) RETURNS boolean LANGUAGE plpgsql VOLATILE AS 'BEGIN IF $1 >= 1000 THEN RAISE EXCEPTION ''saw %'', $1; END IF; RETURN true; END'",
			} {
				run(q, 0)
			}
			run("INSERT INTO look SELECT i, nullif(i % 5, 4), nullif(i / 5 % 5, 4), (ARRAY['v', 'w', NULL])[i / 25 % 3 + 1] FROM generate_series(1, 150) AS g(i)", 150)
			run("CREATE INDEX look_keys ON look (a, b DESC, c)", 0)
			run("ANALYZE look", 0)
			indexLookupPrefer(t, p, b, c, true)
			compare := func(t *testing.T, key, value string) {
				t.Helper()
				if other, ok := seen[key]; !ok {
					seen[key] = value
				} else if other != value {
					t.Fatalf("%s\n%s\nthe other server:\n%s", key, value, other)
				}
			}
			// Own rows inside and outside of the ranges.
			own := func() {
				run("INSERT INTO look VALUES (1000, 1, 1, 'v'), (1001, 3, 2, 'w'), (1002, NULL, 2, 'v'), (1003, 1, NULL, NULL), (1004, 9, 9, 'z')", 5)
				run("UPDATE look SET a = 2 WHERE id IN (3, 5, 11)", 3)
				run("DELETE FROM look WHERE id IN (6, 7)", 2)
			}
			for _, tc := range []struct {
				where string
				args  []any
			}{
				{where: "a = 3"},
				{where: "a > 1"},
				{where: "a > 0 AND a < 3"},
				{where: "a > 0 AND a > 1 AND a <= 3"},
				{where: "a = 1 AND a > 0"},
				{where: "a = 1 AND b < 2"},
				{where: "a = 1 AND c = 'v'"}, // Behind a key without a condition.
				{where: "a > 0 AND b = 2"},   // Behind a range.
				{where: "a >= 1 AND b > 1 AND c IS NOT NULL"},
				{where: "a IS NULL"},
				{where: "a IS NOT NULL AND b IS NULL"},
				{where: "a IN (0, 3, NULL, 3)"},
				{where: "a = ANY ($1::integer[]) AND b = 1", args: []any{"{1,2,NULL}"}},
				{where: "a = ANY ($1::integer[])", args: []any{"{}"}},
				{where: "(a, b) >= (1, 2)"}, // The keys have different directions.
				{where: "(a, b) < ($1, $2)", args: []any{int64(2), int64(1)}},
				{where: "(a, b) >= (1, NULL)"},
				{where: "a = 1 AND (b, c) > (1, 'v')"},
				{where: "a = ANY ($1::integer[])", args: []any{nil}},
				// The planner must not see the NULL: PostgreSQL would drop the scan.
				{where: "a > nullif(length(current_setting('port')), length(current_setting('port')))"},
				{where: "a > $1::bigint", args: []any{int64(3000000000)}},
				{where: "a > $1::bigint AND a < 2", args: []any{int64(-3000000000)}},
			} {
				t.Run(tc.where+fmt.Sprint(tc.args), func(t *testing.T) {
					for _, private := range []bool{false, true} {
						for _, filter := range []string{tc.where + " AND look_see(id)", "look_see(id) AND " + tc.where} {
							for _, statement := range []string{
								"SELECT id::text FROM look WHERE " + filter,
								"UPDATE look SET b = 7 WHERE " + filter + " RETURNING id::text",
								"DELETE FROM look WHERE " + filter + " RETURNING id::text",
							} {
								run("BEGIN", 0)
								if private {
									own()
								}
								rows, err := indexLookupStrings(p, c, statement, tc.args...)
								if err != nil {
									t.Fatal(statement, err)
								}
								log, err := indexLookupStrings(p, c, "SELECT id::text FROM look_log ORDER BY id")
								run("ROLLBACK", 0)
								if err != nil {
									t.Fatal(err)
								}
								slices.Sort(rows)
								key := fmt.Sprintf("own rows %t: %s %v", private, statement, tc.args)
								compare(t, key, "returned "+strings.Join(rows, " ")+"\nsaw "+strings.Join(log, " "))
							}
						}
					}
					indexLookupUses(t, p, b, c, "look_keys", "SELECT id FROM look WHERE look_see(id) AND "+tc.where, tc.args...)
				})
			}
			t.Run("rescan", func(t *testing.T) {
				run("BEGIN", 0)
				defer run("ROLLBACK", 0)
				own()
				rows, err := indexLookupStrings(p, c, "SELECT g || ' ' || q.id FROM generate_series(1, 3) AS g, LATERAL (SELECT id FROM look WHERE a > 2 AND look_see(id + 10000 * g)) AS q")
				if err != nil {
					t.Fatal(err)
				}
				log, err := indexLookupStrings(p, c, "SELECT id::text FROM look_log ORDER BY id")
				if err != nil {
					t.Fatal(err)
				}
				slices.Sort(rows)
				compare(t, "rescan", strings.Join(rows, "\n")+"\nsaw "+strings.Join(log, " "))
			})
			// look_fail raises for all rows that the transaction inserted.
			for _, tc := range []struct{ where, message string }{
				{"a = 2", ""},
				{"a > 0 AND a < 3 AND b > 1", ""},
				{"a IN (0, 2)", ""},
				{"a IS NOT NULL AND a < 1", ""},
				{"(a, b) > (0, 1) AND a < 1", ""},
				{"a = 3", "saw 1001"},
				{"a > 3", "saw 1004"},
				{"a IS NULL", "saw 1002"},
				{"a = 1 AND b IS NULL", "saw 1003"},
			} {
				t.Run("failure "+tc.where, func(t *testing.T) {
					for _, statement := range []string{
						"SELECT id::text FROM look WHERE look_fail(id) AND " + tc.where,
						"UPDATE look SET c = 'x' WHERE look_fail(id) AND " + tc.where + " RETURNING id::text",
						"DELETE FROM look WHERE " + tc.where + " AND look_fail(id) RETURNING id::text",
					} {
						run("BEGIN", 0)
						own()
						rows, err := indexLookupStrings(p, c, statement)
						run("ROLLBACK", 0)
						if tc.message == "" {
							if err != nil {
								t.Fatal(statement, err)
							}
							slices.Sort(rows)
							compare(t, statement, strings.Join(rows, " "))
						} else if err == nil {
							t.Fatal(statement, "did not fail", rows)
						} else if got := fixture.ExtractDiagnostic(t, err); got.Code != "P0001" || got.Message != tc.message {
							t.Fatalf("%s: %+v", statement, got)
						}
					}
				})
			}
		})
	}
}
