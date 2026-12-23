package reference_test

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

// indexLookupOracle holds the rows of the server tested first, without their
// order, for the same query against the other one.
type indexLookupOracle map[string][]string

// indexLookupPrefer makes the planner read a table through an index, or never.
func indexLookupPrefer(t *testing.T, p *fixture.Pair, b fixture.Backend, c fixture.Executor, index bool) {
	t.Helper()
	for _, q := range []string{fmt.Sprint("SET enable_indexscan = ", index), fmt.Sprint("SET enable_seqscan = ", !index), "SET enable_bitmapscan = off"} {
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
	}
}

// indexLookupUses checks that query reads look through index. PostgreSQL may
// prefer another index with the same leading key.
func indexLookupUses(t *testing.T, p *fixture.Pair, b fixture.Backend, c fixture.Executor, index, query string, args ...any) {
	t.Helper()
	lines := indexLookupPlan(t, p, c, "EXPLAIN (COSTS OFF) "+query, args...)
	if !b.PG {
		indexLookupScan(t, lines, index, "look")
	} else if plan := strings.Join(lines, "\n"); !strings.Contains(plan, "Index Scan using look_") {
		t.Fatal("no index scan", plan)
	}
}

// compare runs query through an index and without one. Both must return the
// same rows, in stuntgres in the same order, and the same rows as PostgreSQL.
func (o indexLookupOracle) compare(t *testing.T, p *fixture.Pair, b fixture.Backend, c fixture.Executor, key, query string, args ...any) []string {
	t.Helper()
	var results [2][]string
	for i, index := range []bool{true, false} {
		indexLookupPrefer(t, p, b, c, index)
		rows, err := c.QueryContext(p.Ctx, query, args...)
		if err != nil {
			t.Fatal(query, err)
		}
		for rows.Next() {
			var row string
			if err := rows.Scan(&row); err != nil {
				t.Fatal(err)
			}
			results[i] = append(results[i], row)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(query, err)
		}
	}
	bag := slices.Sorted(slices.Values(results[1]))
	if b.PG {
		slices.Sort(results[0])
		results[1] = bag
	}
	if !slices.Equal(results[0], results[1]) {
		t.Fatalf("%s %v\nindex on:  %v\nindex off: %v", query, args, results[0], results[1])
	}
	if other, ok := o[key]; !ok {
		o[key] = bag
	} else if !slices.Equal(bag, other) {
		t.Fatalf("%s %v = %v, the other server returned %v", query, args, bag, other)
	}
	return bag
}

func TestReferenceIndexLookupRows(t *testing.T) {
	p, oracle := fixture.NewScenario(t), indexLookupOracle{}
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c := analyzeConn(t, p, b)
			for _, q := range []string{
				`CREATE TABLE look (id integer, s smallint, i integer, b bigint, v varchar(10), x text, y text COLLATE "C", c char(6), n numeric, d date)`,
				`CREATE SCHEMA own`,
				`CREATE FUNCTION own.same(text, text) RETURNS boolean LANGUAGE sql IMMUTABLE AS 'SELECT lower($1) OPERATOR(pg_catalog.=) lower($2)'`,
				`CREATE OPERATOR own.= (LEFTARG = text, RIGHTARG = text, FUNCTION = own.same)`,
				`CREATE FUNCTION own.fail(integer) RETURNS integer LANGUAGE plpgsql STABLE AS 'BEGIN RAISE EXCEPTION ''no value for %'', $1; END'`,
			} {
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
			}
			defer fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("DROP SCHEMA own CASCADE", 0))
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(`INSERT INTO look SELECT i, m, m, m, k, k, k, k, m / 2.0, date '2000-01-01' + m
FROM (SELECT i, nullif(i % 7, 6) AS m, (ARRAY['a', 'A', 'a ', 'b', '', NULL])[i % 6 + 1] AS k FROM generate_series(1, 200) AS g(i)) AS r`, 200))
			for _, keys := range []string{"s", "i DESC", "b NULLS FIRST", "v", "x DESC NULLS LAST", "y", `x COLLATE "C"`, "c", "n", "d", "i, x DESC, b"} {
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("CREATE INDEX ON look ("+keys+")", 0))
			}
			for _, tc := range []struct {
				where string
				args  []any
				rows  int
				index string // the index that the lookup must use, if any
			}{
				{where: "i = 3", rows: 29, index: "look_i_idx"},
				{where: "i = 3 AND x = 'a'", rows: 5, index: "look_i_x_b_idx"},
				{where: "i = 3 AND x = 'a' AND b = 3 AND id > 50", rows: 4, index: "look_i_x_b_idx"},
				{where: "i = NULL"},
				{where: "i = $1", args: []any{nil}},
				{where: "i = 3 AND x = $1", args: []any{nil}},
				{where: "i = $1", args: []any{int64(3)}, rows: 29, index: "look_i_idx"},
				{where: "i = 3 AND i = 4"},
				{where: "s = 3", rows: 29, index: "look_s_idx"},
				{where: "s = 100000"},
				{where: "s = $1::bigint", args: []any{int64(-99999999999)}},
				{where: "i = 3000000000"},
				{where: "3::bigint = i", rows: 29, index: "look_i_idx"},
				{where: "b = 3::smallint", rows: 29, index: "look_b_idx"},
				{where: "b = 9223372036854775807"},
				{where: "v = 'a'", rows: 33, index: "look_v_idx"},
				{where: "v = 'a '", rows: 34, index: "look_v_idx"},
				{where: "v = 'a  '"},
				{where: "v = $1", args: []any{"a "}, rows: 34, index: "look_v_idx"},
				{where: "v = 'a '::char(2)", rows: 67},
				{where: "v = ''", rows: 33},
				{where: "v = 'longer than the column'"},
				{where: "c = 'a'", rows: 67, index: "look_c_idx"},
				{where: "c = 'a   '", rows: 67},
				{where: "c = 'a '::text"},
				{where: "x = 'a' COLLATE \"C\"", rows: 33, index: "look_x_idx1"},
				{where: "x COLLATE \"C\" = 'A'", rows: 34},
				{where: "y = 'A'", rows: 34, index: "look_y_idx"},
				{where: "y = 'A' COLLATE \"POSIX\"", rows: 34},
				{where: "x = lower($1)", args: []any{"A"}, rows: 33, index: "look_x_idx"},
				{where: "x OPERATOR(own.=) 'A'", rows: 67},
				{where: "n = 1.50", rows: 29, index: "look_n_idx"},
				{where: "n = 1", rows: 29},
				{where: "d = '2000-01-04'", rows: 29, index: "look_d_idx"},
				{where: "d = timestamp '2000-01-04 00:00'", rows: 29},
				{where: "i = (SELECT 3)", rows: 29},
				{where: "i = 3 AND x IN (SELECT 'b')", rows: 5},
				{where: "i = 3 OR i = 4", rows: 58},
				{where: "i = 3 AND NOT x = 'a'", rows: 19},
			} {
				t.Run(tc.where, func(t *testing.T) {
					if tc.index != "" {
						indexLookupPrefer(t, p, b, c, true)
						indexLookupUses(t, p, b, c, tc.index, "SELECT id::text FROM look WHERE "+tc.where, tc.args...)
					}
					key := tc.where + fmt.Sprint(tc.args)
					got := oracle.compare(t, p, b, c, key, "SELECT id::text FROM look WHERE "+tc.where, tc.args...)
					if len(got) != tc.rows {
						t.Fatalf("%d rows, want %d: %v", len(got), tc.rows, got)
					}
					oracle.compare(t, p, b, c, key+" ordered", "SELECT id::text FROM look WHERE "+tc.where+" ORDER BY id DESC LIMIT 5", tc.args...)
					oracle.compare(t, p, b, c, key+" joined", "SELECT o.id || ':' || q.id FROM look o JOIN (SELECT id FROM look WHERE "+tc.where+") q ON o.id = q.id", tc.args...)
				})
			}
			t.Run("operator found through search_path", func(t *testing.T) {
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("SELECT set_config('look.path', current_setting('search_path'), false)", 1))
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("SELECT set_config('search_path', 'own, pg_catalog, ' || current_setting('search_path'), false)", 1))
				if got := oracle.compare(t, p, b, c, "search_path", "SELECT DISTINCT x FROM look WHERE x = 'A'"); !slices.Equal(got, []string{"A", "a"}) {
					t.Fatal("rows", got)
				}
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("SELECT set_config('search_path', current_setting('look.path'), false)", 1))
			})
			// No skipped row is evaluated: the first conjunct fails where s = 1.
			t.Run("conjunct on skipped rows", func(t *testing.T) {
				indexLookupPrefer(t, p, b, c, true)
				const where = " FROM look WHERE 1 / (s - 1) >= 0 AND i = 3"
				indexLookupUses(t, p, b, c, "look_i_idx", "SELECT id"+where)
				var count int
				if err := c.QueryRowContext(p.Ctx, "SELECT count(*)"+where).Scan(&count); err != nil || count != 29 {
					t.Fatal(count, err)
				}
			})
			for _, tc := range []struct {
				where, state string
				args         []any
			}{
				{"i = 1 / $1::integer", "22012", []any{int64(0)}},
				{"i = $1::text::integer", "22P02", []any{"none"}},
				{"i = own.fail(7)", "P0001", nil},
				{"x = 'a' AND i = own.fail(7)", "P0001", nil},
			} {
				t.Run("error "+tc.where, func(t *testing.T) {
					var got [2]fixture.Diagnostic
					for i, index := range []string{"on", "off"} {
						fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("SET enable_indexscan = "+index, 0))
						rows, err := c.QueryContext(p.Ctx, "SELECT id FROM look WHERE "+tc.where, tc.args...)
						if err == nil {
							for rows.Next() {
							}
							err = rows.Err()
							rows.Close()
						}
						if err == nil {
							t.Fatal("no error")
						}
						got[i] = fixture.ExtractDiagnostic(t, err)
					}
					if got[0].Code != tc.state || !reflect.DeepEqual(got[0], got[1]) {
						t.Fatalf("index on: %+v\nindex off: %+v", got[0], got[1])
					}
				})
			}
			if !b.PG {
				plan := strings.Join(indexLookupPlan(t, p, c, "EXPLAIN SELECT id FROM look WHERE i = 3"), "\n")
				if strings.Contains(plan, "Index Scan") {
					t.Fatal("index used with enable_indexscan off", plan)
				}
			}
		})
	}
}
