package reference_test

import (
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

// Keys that are expressions find the same rows as a full scan, also for rows
// that the transaction wrote itself and that no index holds yet.
func TestReferenceIndexExpressionRows(t *testing.T) {
	p, oracle := fixture.NewScenario(t), indexLookupOracle{}
	compare := func(key string, reversed bool, ends ...string) []indexScanCase {
		var cases []indexScanCase
		for _, operator := range []string{"<", "<=", "=", ">=", ">"} {
			for _, end := range ends {
				cases = append(cases, indexScanCase{where: key + " " + operator + " " + end})
				if reversed {
					cases = append(cases, indexScanCase{where: end + " " + operator + " " + key})
				}
			}
		}
		return append(cases, indexScanCase{where: key + " IS NULL"}, indexScanCase{where: key + " IS NOT NULL"},
			indexScanCase{where: key + " IN (" + strings.Join(append(ends, "NULL"), ", ") + ")"},
			indexScanCase{where: key + " BETWEEN " + ends[0] + " AND " + ends[len(ends)-1]})
	}
	with := func(cases []indexScanCase, more ...indexScanCase) []indexScanCase { return append(cases, more...) }
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c := analyzeConn(t, p, b)
			run := func(q string, count int64) {
				t.Helper()
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, count))
			}
			run("CREATE TABLE look (id integer, v varchar(9), x text, n integer, j jsonb)", 0)
			run(`INSERT INTO look SELECT i, (ARRAY['Ab', 'aB', 'B', '', NULL])[i % 5 + 1], (ARRAY['V', 'v', 'W', NULL])[i % 4 + 1], nullif(i % 7, 6),
CASE i % 3 WHEN 0 THEN jsonb_build_object('a', i % 6) WHEN 1 THEN '{"b": 1}' END FROM generate_series(1, 80) AS g(i)`, 80)
			for _, tc := range []struct {
				keys  string
				cases []indexScanCase
				other []indexScanCase // Left to the filter.
			}{
				{keys: "lower(v)", cases: with(compare("lower(v)", true, "'a'", "'ab'", "''", "'b'::varchar"),
					indexScanCase{"lower(v) = $1", []any{"ab"}}, indexScanCase{"lower(v) = lower($1)", []any{"AB"}}, indexScanCase{"lower(v) >= $1", []any{nil}},
					indexScanCase{"lower(v) = ANY ($1::text[])", []any{"{ab,b,NULL,b}"}}, indexScanCase{where: "lower(v) = 'ab' AND id > 9"}),
					other: []indexScanCase{{where: "v = 'Ab'"}, {where: "upper(v) = 'AB'"}, {where: "lower(x) = 'v'"}, {where: "lower(v) <> 'ab'"},
						{where: `lower(v) = 'ab' COLLATE "C"`}, {where: "lower(v) = 'ab' OR id = 1"}}},
				{keys: "lower(x) text_pattern_ops", cases: []indexScanCase{{where: "lower(x) = 'v'"}, {where: "'v' = lower(x)"}, {where: "lower(x) IN ('w', 'v')"}, {where: "lower(x) IS NULL"}},
					other: []indexScanCase{{where: "lower(x) > 'v'"}, {where: "lower(x) ~>=~ 'v' AND lower(x) ~<~ 'w'"}}},
				{keys: "(n + 1)", cases: with(compare("n + 1", true, "0", "2", "9", "NULL", "3000000000", "3::smallint"),
					indexScanCase{"n + 1 = $1", []any{int64(3)}}, indexScanCase{"n + 1 > $1 AND n + 1 < $2", []any{int64(1), int64(4)}}),
					other: []indexScanCase{{where: "n = 2"}, {where: "1 + n = 3"}, {where: "n + 2 = 3"}, {where: "n + 1::bigint = 3"}, {where: "n + 1 = 3.0"}}},
				{keys: "(j ->> 'a')", cases: compare("(j ->> 'a')", true, "'0'", "'3'", "'x'"),
					other: []indexScanCase{{where: "j ->> 'b' = '1'"}, {where: "(j -> 'a')::text = '3'"}}},
				{keys: "(x::varchar(1))", cases: compare("x::varchar(1)", true, "'V'", "'v'"), other: []indexScanCase{{where: "x = 'v'"}, {where: "x::varchar = 'v'"}}},
				{keys: "(v || 'z') DESC NULLS LAST", cases: compare("v || 'z'", false, "'Abz'", "'z'", "'bz'")},
				{keys: "lower(v), n", cases: with(compare("lower(v) = 'ab' AND n", false, "1", "4"),
					indexScanCase{where: "(lower(v), n) > ('ab', 2)"}, indexScanCase{where: "(lower(v), n) <= ('b', NULL)"}, indexScanCase{where: "lower(v) IN ('ab', 'b') AND n IN (1, 2)"},
					indexScanCase{where: "lower(v) IS NULL AND n < 3"}, indexScanCase{where: "('ab', 2) > (lower(v), n)"}),
					other: []indexScanCase{{where: "n = 2"}}},
				{keys: "n, lower(v) DESC", cases: with(compare("n = 1 AND lower(v)", false, "'ab'", "'b'"),
					indexScanCase{where: "(n, lower(v)) >= (2, 'ab')"}, indexScanCase{where: "n > 1 AND lower(v) = 'ab'"}, indexScanCase{where: "n IS NULL AND lower(v) IS NULL"}),
					other: []indexScanCase{{where: "lower(v) = 'ab'"}}},
			} {
				t.Run(tc.keys, func(t *testing.T) {
					run("CREATE INDEX look_keys ON look ("+tc.keys+")", 0)
					defer run("DROP INDEX look_keys", 0)
					run("ANALYZE look", 0)
					oracle.scan(t, p, b, c, "", "look_keys", tc.cases)
					oracle.scan(t, p, b, c, "", "", tc.other)
					run("BEGIN", 0)
					defer run("ROLLBACK", 0)
					run(`INSERT INTO look VALUES (100, 'AB', 'V', 2, '{"a": 3}'), (101, NULL, NULL, NULL, NULL), (102, 'q', 'q', 77, '{"a": "x"}')`, 3)
					run("UPDATE look SET v = 'aB', x = 'w', n = 1, j = '{\"a\": 0}' WHERE id IN (3, 4, 40)", 3)
					run("DELETE FROM look WHERE id IN (5, 6)", 2)
					oracle.scan(t, p, b, c, "own", "look_keys", tc.cases)
				})
			}
		})
	}
}

func TestReferenceIndexExpressionExplain(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c := analyzeConn(t, p, b)
			run := func(q string, count int64) {
				t.Helper()
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, count))
			}
			run("CREATE TABLE look (id varchar(26) PRIMARY KEY, n integer, m integer, note text)", 0)
			run("INSERT INTO look SELECT 'K' || i, i, i % 10, 'x' FROM generate_series(1, 1000) AS g(i)", 1000)
			run("CREATE INDEX look_lower ON look (lower(id))", 0)
			run("CREATE INDEX look_sum ON look ((n + 1))", 0)
			run("CREATE INDEX look_mixed ON look (m, (n * 2))", 0)
			run("CREATE FUNCTION look_half(integer) RETURNS integer LANGUAGE sql IMMUTABLE AS 'SELECT $1 / 2'", 0)
			run("CREATE INDEX look_own ON look (look_half(n))", 0)
			run("ANALYZE look", 0)
			indexScanPrefer(t, p, b, c)
			for _, tc := range []struct {
				where, index, actual string
				args                 []any
			}{
				{where: "lower(id) = 'k7'", index: "look_lower", actual: "1"},
				{where: "lower(id) = $1", index: "look_lower", actual: "1", args: []any{"k7"}},
				{where: "lower(id) IN ('k7', 'k8', 'K9')", index: "look_lower", actual: "2"},
				{where: "lower(id) >= 'k998'", index: "look_lower", actual: "2"},
				{where: "n + 1 = 7", index: "look_sum", actual: "1"},
				{where: "n + 1 < $1", index: "look_sum", actual: "8", args: []any{int64(10)}},
				{where: "n + 1 BETWEEN 10 AND 20", index: "look_sum", actual: "11"},
				{where: "m = 3 AND n * 2 = 26", index: "look_mixed", actual: "1"},
				{where: "m = 3 AND n * 2 < 100", index: "look_mixed", actual: "5"},
			} {
				t.Run(tc.where, func(t *testing.T) {
					for _, statement := range []string{"SELECT note FROM look", "UPDATE look SET note = 'y'", "DELETE FROM look"} {
						indexScanActual(t, p, c, tc.index, "look", tc.actual, statement+" WHERE "+tc.where, tc.args...)
					}
				})
			}
			if b.PG {
				return
			}
			t.Run("own rows", func(t *testing.T) {
				run("BEGIN", 0)
				defer run("ROLLBACK", 0)
				run("INSERT INTO look VALUES ('K7b', 6, 3, 'own'), ('K8b', 1, 3, 'own')", 2)
				const query = "EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF, SUMMARY OFF, BUFFERS OFF) SELECT note FROM look WHERE n + 1 = 7"
				line := indexLookupScan(t, indexLookupPlan(t, p, c, query), "look_sum", "look")
				if match := indexLookupActual.FindStringSubmatch(line); match == nil || strings.TrimSuffix(match[1], ".00") != "2" {
					t.Fatal("the filter ran on own rows with another key:", line)
				}
			})
			// PostgreSQL trusts IMMUTABLE. stuntgres does not: the function could call
			// another one that is replaced, or read data.
			t.Run("own function", func(t *testing.T) {
				indexLookupPrefer(t, p, b, c, true)
				if plan := strings.Join(indexLookupPlan(t, p, c, "EXPLAIN (COSTS OFF) SELECT note FROM look WHERE look_half(n) = 7"), "\n"); strings.Contains(plan, "Index Scan") {
					t.Fatal(plan)
				}
			})
		})
	}
}
