package reference_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

const indexPartialTable = `CREATE TABLE look (id integer PRIMARY KEY, k varchar(26), n integer, deleteat bigint, amount numeric, kind varchar(32), admin boolean, note text)`

// Of 1000 rows, those with id 1 to 10 have the key k1.
const indexPartialRows = `INSERT INTO look SELECT i, 'k' || (i + 9) / 10, i % 10, CASE WHEN i % 5 = 0 THEN i ELSE 0 END, i % 10 + 0.5,
(ARRAY['parent', 'child', NULL])[i % 3 + 1], i % 2 = 0, 'x' FROM generate_series(1, 1000) AS g(i)`

// Each rule that proves a predicate, in each statement.
func TestReferenceIndexPartialExplain(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c := analyzeConn(t, p, b)
			run := func(q string, count int64) {
				t.Helper()
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, count))
			}
			run(indexPartialTable, 0)
			run(indexPartialRows, 1000)
			run("ALTER TABLE look DROP CONSTRAINT look_pkey", 0)
			run("ANALYZE look", 0)
			used := func(query string, args ...any) bool {
				t.Helper()
				for _, explain := range []string{"EXPLAIN (COSTS OFF) ", "EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF, SUMMARY OFF, BUFFERS OFF) "} {
					if strings.Contains(strings.Join(indexLookupPlan(t, p, c, explain+query, args...), "\n"), "look_part") {
						return true
					}
				}
				return false
			}
			for _, tc := range []struct {
				predicate, where, actual string
				args                     []any
			}{
				// The forms of Mattermost.
				{predicate: "deleteat = 0", where: "k = 'k1' AND deleteat = 0", actual: "8"},
				{predicate: "deleteat = 0", where: "k = $1 AND deleteat = 0", actual: "8", args: []any{"k1"}},
				{predicate: "admin = true", where: "k = 'k1' AND admin = true", actual: "5"},
				{predicate: "kind = 'parent'", where: "k = 'k1' AND kind = 'parent'", actual: "3"},

				{predicate: "lower(kind) = 'parent'", where: "k = 'k1' AND lower(kind) = 'parent'", actual: "3"},
				{predicate: "n = 1 OR n = 2", where: "k = 'k1' AND (n = 1 OR n = 2)", actual: "2"},
				{predicate: "n > 5 AND deleteat = 0", where: "k = 'k1' AND deleteat = 0 AND n > 5", actual: "4"},
				{predicate: "n IS NOT NULL", where: "k = 'k1' AND n = 3", actual: "10"},
				{predicate: "n IS NOT NULL", where: "k = 'k1' AND n <> $1", actual: "10", args: []any{int64(3)}},
				{predicate: "k IS NOT NULL", where: "k = $1", actual: "10", args: []any{"k1"}},
				{predicate: "n IS NOT NULL", where: "k = 'k1' AND n IN (3, 4)", actual: "10"},
				{predicate: "n > 3", where: "k = 'k1' AND n > 5", actual: "6"},
				{predicate: "n > 3", where: "k = 'k1' AND 5 <= n", actual: "6"},
				{predicate: "n < 7", where: "k = 'k1' AND n BETWEEN 2 AND 4", actual: "7"},
				{predicate: "amount > 3", where: "k = 'k1' AND amount > 5", actual: "7"},
				{predicate: "deleteat <= 5", where: "k = 'k1' AND deleteat = 0", actual: "9"},
				{predicate: "n IN (1, 2, 3)", where: "k = 'k1' AND n = 2", actual: "3"},
				{predicate: "n IN (1, 2, 3)", where: "k = 'k1' AND n IN (3, 1)", actual: "3"},
				{predicate: "n = 1", where: "k = 'k1' AND n IN (1, NULL)", actual: "1"},
				{predicate: "kind IN ('parent', 'child')", where: "k = 'k1' AND kind = 'child'", actual: "7"},
				{predicate: "n <> 3", where: "k = 'k1' AND n > 5", actual: "9"},
				{predicate: "n <> 3", where: "k = 'k1' AND n IN (4, 5)", actual: "9"},
				{predicate: "kind <> ''", where: "k = 'k1' AND kind = 'child'", actual: "7"},
				{predicate: "admin", where: "k = 'k1' AND admin", actual: "5"},
				{predicate: "admin", where: "k = 'k1' AND admin = true", actual: "5"},
				{predicate: "admin = true", where: "k = 'k1' AND admin", actual: "5"},
				{predicate: "NOT admin", where: "k = 'k1' AND admin = false", actual: "5"},
				{predicate: "admin = false", where: "k = 'k1' AND NOT admin", actual: "5"},
			} {
				t.Run(tc.predicate+" by "+tc.where, func(t *testing.T) {
					run("CREATE INDEX look_part ON look (k) WHERE "+tc.predicate, 0)
					defer run("DROP INDEX look_part", 0)
					indexScanPrefer(t, p, b, c)
					query := "SELECT note FROM look WHERE " + tc.where
					// PostgreSQL removes rows by its filter before it counts them.
					actual := tc.actual
					if b.PG {
						rows, err := indexLookupStrings(p, c, query, tc.args...)
						if err != nil {
							t.Fatal(err)
						}
						actual = fmt.Sprint(len(rows))
					}
					for _, statement := range []string{query, "UPDATE look SET note = 'y' WHERE " + tc.where, "DELETE FROM look WHERE " + tc.where} {
						indexScanActual(t, p, c, "look_part", "look", actual, statement, tc.args...)
					}
					// The filter of this subquery is not folded before it runs.
					if exists := "SELECT 1 WHERE EXISTS (" + query + ")"; !used(exists, tc.args...) {
						t.Fatal("no index scan in", exists)
					}
				})
			}
			for _, tc := range []struct {
				predicate, where string
				args             []any
				native           bool // PostgreSQL uses the index.
			}{
				{predicate: "n > 7", where: "n > 5"},
				{predicate: "n > 7", where: "n >= 7"},
				{predicate: "n < 7", where: "n > 7"},
				{predicate: "n > 7", where: "n IS NULL"},
				{predicate: "n > 7", where: "n > 7 OR id = 1"},
				{predicate: "n = 5", where: "n <> 5"},
				{predicate: "n <> 5", where: "n >= 5"},
				{predicate: "n <> 5", where: "n IN (4, 5)"},
				{predicate: "n <> 5", where: "n IS NULL"},
				{predicate: "n = 1", where: "n IN (1, 2)"},
				{predicate: "n = 1", where: "n::text = '1'"},
				{predicate: "n = 1", where: "n + 0 = 1"},
				{predicate: "deleteat = 0", where: "id > 0"},
				{predicate: "deleteat = 0", where: "deleteat IS NOT NULL"},
				{predicate: "n IS NOT NULL", where: "n IS NOT DISTINCT FROM 1"},
				{predicate: "n IS NOT NULL", where: "n = ALL ('{}')"},
				{predicate: "kind = 'parent'", where: `kind = 'parent' COLLATE "POSIX"`},
				{predicate: `kind > 'a' COLLATE "POSIX"`, where: "kind > 'b'"},
				{predicate: "admin", where: "NOT admin"},
				{predicate: "admin", where: "admin IS NOT NULL"},
				// A parameter proves nothing by its value, as in a generic plan.
				{predicate: "n = 1", where: "n = $1", args: []any{int64(1)}, native: true},
				{predicate: "n > 7", where: "n > $1", args: []any{int64(8)}, native: true},
				{predicate: "look_even(n)", where: "look_even(n)", native: true},
			} {
				t.Run(tc.predicate+" not by "+tc.where, func(t *testing.T) {
					run("CREATE FUNCTION look_even(integer) RETURNS boolean LANGUAGE sql IMMUTABLE AS 'SELECT $1 % 2 = 0'", 0)
					defer run("DROP FUNCTION look_even(integer)", 0)
					run("CREATE INDEX look_part ON look (k) WHERE "+tc.predicate, 0)
					defer run("DROP INDEX look_part", 0)
					for _, forced := range []bool{false, true} {
						indexLookupPrefer(t, p, b, c, forced)
						run("SET enable_indexscan = on", 0)
						for _, statement := range []string{"SELECT note FROM look", "SELECT 1 FROM look", "DELETE FROM look"} {
							run("BEGIN", 0)
							query := statement + " WHERE k = 'k1' AND (" + tc.where + ")"
							if used(query, tc.args...) && !(b.PG && tc.native) {
								t.Error("index used by", query)
							}
							run("ROLLBACK", 0)
						}
					}
				})
			}
		})
	}
}

func TestReferenceIndexPartialRows(t *testing.T) {
	p, oracle := fixture.NewScenario(t), indexLookupOracle{}
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c := analyzeConn(t, p, b)
			run := func(q string, count int64) {
				t.Helper()
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, count))
			}
			run("CREATE TABLE look (id integer, a integer, n integer, k varchar(9), d boolean)", 0)
			run(`INSERT INTO look SELECT i, nullif(i % 5, 4), nullif(i % 8, 7), (ARRAY['a', 'B', 'c', NULL])[i % 4 + 1], nullif(i % 3, 2) = 1
FROM generate_series(1, 120) AS g(i)`, 120)
			keys := []string{"a = 1", "a > 1", "a IN (0, 3, NULL)", "a IS NULL", "a IS NOT NULL", "1 >= a", "a BETWEEN 1 AND 2", "a = 9"}
			for _, tc := range []struct {
				index  string
				keys   []string
				proofs []string // Each implies the predicate.
				misses []string
			}{
				{index: "(a) WHERE n > 3", keys: keys, proofs: []string{"n > 3", "n >= 4 AND n < 6", "n = 5", "n IN (4, 6)", "5 < n", "n > 9"},
					misses: []string{"n > 2", "n >= 3", "n IN (3, 5)", "n IS NULL", "n IS NOT NULL", "n > 3 OR d"}},
				{index: "(a DESC, k) WHERE n IS NOT NULL AND d", keys: append(keys, "a = 1 AND k > 'B'", "(a, k) < (2, 'c')"),
					proofs: []string{"d AND n <> 2", "d = true AND n IS NOT NULL", "n IN (1, NULL, 2) AND d"}, misses: []string{"d", "n = 1", "NOT d AND n = 1", "d IS NOT FALSE AND n = 1"}},
				{index: "(lower(k), a) WHERE NOT d", keys: []string{"lower(k) = 'b'", "lower(k) >= 'b' AND a > 1", "lower(k) IS NULL", "(lower(k), a) > ('a', 2)"},
					proofs: []string{"NOT d", "d = false", "false = d"}, misses: []string{"d", "d IS NOT TRUE", "d IS NULL"}},
				{index: "(a) WHERE k IN ('a', 'c')", keys: keys, proofs: []string{"k = 'a'", "k IN ('c', 'a')", "k = ANY ('{c,NULL}')"}, misses: []string{"k = 'B'", "k IN ('a', 'B')", "k >= 'a'"}},
				{index: "(a) WHERE n <> 3", keys: keys, proofs: []string{"n <> 3", "3 <> n", "n > 3", "n < 3", "n >= 4", "n IN (2, 4, NULL)", "n = 0"},
					misses: []string{"n >= 3", "n <= 3", "n <> 4", "n IN (3, 4)", "n = 3", "n IS NULL"}},
				// Keys that fail for the rows outside the index.
				{index: "((12 / n)) WHERE n <> 0", keys: []string{"12 / n = 2", "12 / n > 3", "12 / n IN (2, 4)"}, proofs: []string{"n <> 0"}},
			} {
				t.Run(tc.index, func(t *testing.T) {
					run("CREATE INDEX look_keys ON look "+tc.index, 0)
					defer run("DROP INDEX look_keys", 0)
					run("ANALYZE look", 0)
					var cases, other []indexScanCase
					for _, key := range tc.keys {
						for _, proof := range tc.proofs {
							cases = append(cases, indexScanCase{where: proof + " AND " + key})
						}
						for _, miss := range tc.misses {
							other = append(other, indexScanCase{where: key + " AND (" + miss + ")"})
						}
					}
					scan := func(key string) {
						t.Helper()
						oracle.scan(t, p, b, c, tc.index+key, "look_keys", cases)
						oracle.scan(t, p, b, c, tc.index+key, "", other)
					}
					scan("")
					run("BEGIN", 0)
					defer run("ROLLBACK", 0)
					run("INSERT INTO look VALUES (200, 1, 5, 'a', true), (201, 1, 0, 'B', false), (202, NULL, NULL, NULL, NULL), (203, 2, 4, 'c', false)", 4)
					run("UPDATE look SET n = 0 WHERE n = 5 AND a = 1", 4)
					run("UPDATE look SET n = 6, d = NOT d WHERE n = 1", 15)
					run("DELETE FROM look WHERE id IN (3, 4, 12)", 3)
					scan("own")
				})
			}
		})
	}
}

// The key of an own row fails that the predicate excludes. PostgreSQL does not
// compute it; stuntgres must propose the row, and its filter fails as in a scan.
// PostgreSQL's scan evaluates conjuncts as written if they cost the same and
// none is an equality.
func TestReferenceIndexPartialFailingKey(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c := analyzeConn(t, p, b)
			run := func(q string, count int64) {
				t.Helper()
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, count))
			}
			run("CREATE TABLE look (id integer, n integer)", 0)
			run("INSERT INTO look SELECT i, i FROM generate_series(1, 12) AS g(i)", 12)
			run("CREATE INDEX look_keys ON look ((12 / n)) WHERE n + 0 <> 0", 0)
			run("ANALYZE look", 0)
			for _, preferred := range []bool{true, false} {
				indexLookupPrefer(t, p, b, c, preferred)
				run("BEGIN", 0)
				run("INSERT INTO look VALUES (100, 2), (101, 0)", 2)
				query := "SELECT id::text FROM look WHERE 12 / n > 5 AND n + 0 <> 0"
				if preferred && !b.PG {
					indexLookupScan(t, indexLookupPlan(t, p, c, "EXPLAIN (COSTS OFF) "+query), "look_keys", "look")
				}
				rows, err := indexLookupStrings(p, c, query)
				if b.PG && preferred {
					if slices.Sort(rows); err != nil || !slices.Equal(rows, []string{"1", "100", "2"}) {
						t.Error(rows, err)
					}
				} else if err == nil || fixture.ExtractDiagnostic(t, err).Code != "22012" {
					t.Errorf("index %t: rows %v, error %v, want division by zero", preferred, rows, err)
				}
				run("ROLLBACK", 0)
			}
		})
	}
}

// Rows enter and leave the index by changes of the key, of the predicate's
// column and of both, in the same transaction and in others.
func TestReferenceIndexPartialTransactions(t *testing.T) {
	p, oracle := fixture.NewScenario(t), indexLookupOracle{}
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			for _, isolation := range []string{"READ COMMITTED", "REPEATABLE READ"} {
				t.Run(isolation, func(t *testing.T) {
					c, other := analyzeConn(t, p, b), analyzeConn(t, p, b)
					run := func(x fixture.Executor, q string, count int64) {
						t.Helper()
						fixture.RunStep(t, p.Ctx, x, b.Recorder, fixture.Exec(q, count))
					}
					run(c, "CREATE TABLE look (id integer, k varchar(9), deleteat bigint)", 0)
					defer run(c, "DROP TABLE look", 0)
					run(c, "INSERT INTO look SELECT i, 'k' || i % 4, i % 3 FROM generate_series(1, 60) AS g(i)", 60)
					run(c, "CREATE INDEX look_live ON look (k) WHERE deleteat = 0", 0)
					run(c, "CREATE INDEX look_low ON look (lower(k)) WHERE deleteat = 0", 0)
					run(c, "ANALYZE look", 0)
					run(c, "BEGIN ISOLATION LEVEL "+isolation, 0)
					ended := false
					defer func() {
						if !ended { // The open transaction would block the DROP TABLE.
							run(c, "ROLLBACK", 0)
						}
					}()
					step := 0
					check := func() (live []string) {
						t.Helper()
						step++
						for _, key := range []string{"k0", "k1", "k2", "k3", "new"} {
							name := fmt.Sprint(isolation, step, key)
							live = append(live, oracle.compare(t, p, b, c, name, "SELECT id || ' ' || deleteat FROM look WHERE deleteat = 0 AND k = $1", key)...)
							oracle.compare(t, p, b, c, name+"lower", "SELECT id::text FROM look WHERE lower(k) = $1 AND deleteat = 0", key)
							oracle.compare(t, p, b, c, name+"dead", "SELECT id::text FROM look WHERE deleteat > 0 AND k = $1", key)
						}
						oracle.compare(t, p, b, c, fmt.Sprint(isolation, step, "range"), "SELECT id::text FROM look WHERE k >= 'k2' AND deleteat = 0")
						return live
					}
					indexLookupPrefer(t, p, b, c, true)
					if !b.PG {
						indexLookupScan(t, indexLookupPlan(t, p, c, "EXPLAIN SELECT id FROM look WHERE k = 'k1' AND deleteat = 0"), "look_live", "look")
						indexLookupScan(t, indexLookupPlan(t, p, c, "EXPLAIN SELECT id FROM look WHERE lower(k) = 'k1' AND deleteat = 0"), "look_low", "look")
					}
					check()
					run(c, "INSERT INTO look VALUES (100, 'k1', 0), (101, 'new', 5), (102, 'new', 0)", 3)
					check()
					run(c, "UPDATE look SET deleteat = 7 WHERE k = 'k1' AND deleteat = 0 AND id < 30", 2) // Leave.
					run(c, "UPDATE look SET deleteat = 0 WHERE id IN (2, 5, 101)", 3)                     // Enter.
					check()
					run(c, "UPDATE look SET k = 'new' WHERE id IN (6, 7, 100)", 3)
					run(c, "UPDATE look SET k = 'k2', deleteat = 0 WHERE id IN (8, 11)", 2)
					run(c, "UPDATE look SET k = 'k3', deleteat = 1 WHERE id IN (12, 15)", 2)
					run(c, "DELETE FROM look WHERE k = 'k0' AND deleteat = 0 AND id > 40", 2)
					before := check()
					run(c, "SAVEPOINT s", 0)
					run(c, "UPDATE look SET deleteat = 1 - least(deleteat, 1) WHERE id < 40", 39)
					run(c, "UPDATE look SET k = 'k0' WHERE k = 'new' AND deleteat = 0", 4)
					check()
					run(c, "ROLLBACK TO SAVEPOINT s", 0)
					if after := check(); !slices.Equal(before, after) {
						t.Fatalf("after the rollback: %v, before the savepoint: %v", after, before)
					}

					run(other, "UPDATE look SET deleteat = 0 WHERE id = 50", 1)
					run(other, "UPDATE look SET deleteat = 9 WHERE id = 51", 1)
					run(other, "UPDATE look SET k = 'new' WHERE id = 54", 1)
					run(other, "INSERT INTO look VALUES (200, 'k1', 0), (201, 'k1', 1)", 2)
					run(other, "DELETE FROM look WHERE id = 57", 1)
					seen := slices.Contains(check(), "200 0")
					if seen != (isolation == "READ COMMITTED") {
						t.Fatal("row of the other transaction visible:", seen)
					}
					run(c, "COMMIT", 0)
					ended = true
					check()
				})
			}
		})
	}
}
