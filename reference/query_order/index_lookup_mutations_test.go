package reference_test

import (
	"database/sql"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

// indexLookupMutation is what one UPDATE or DELETE did.
type indexLookupMutation struct {
	returned []string
	table    []string
	failure  fixture.Diagnostic
}

// mutate runs statement, which returns one text column, through an index and
// without one, each from the present state, and undoes it. Both must leave the
// same table and return the same rows, in stuntgres in the same order, and so
// must the other server. index names the lookup that must run, if any.
func (o indexLookupOracle) mutate(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, key, index, statement string, args ...any) indexLookupMutation {
	t.Helper()
	run := func(q string) { t.Helper(); fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0)) }
	var results [2]indexLookupMutation
	for i, preferred := range []bool{true, false} {
		indexLookupPrefer(t, p, b, c, preferred)
		run("SAVEPOINT mutation")
		if preferred && index != "" {
			if b.PG {
				indexLookupUses(t, p, b, c, index, statement, args...)
			} else {
				indexLookupScan(t, indexLookupPlan(t, p, c, "EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF, SUMMARY OFF) "+statement, args...), index, "look")
				run("ROLLBACK TO SAVEPOINT mutation")
			}
		}
		result := &results[i]
		var err error
		if result.returned, err = indexLookupStrings(p, c, statement, args...); err != nil {
			result.failure = fixture.ExtractDiagnostic(t, err)
		} else if result.table, err = indexLookupStrings(p, c, "SELECT q::text FROM look AS q ORDER BY id, q::text"); err != nil {
			t.Fatal(err)
		}
		run("ROLLBACK TO SAVEPOINT mutation")
		run("RELEASE SAVEPOINT mutation")
		if b.PG {
			slices.Sort(result.returned)
		}
	}
	if !reflect.DeepEqual(results[0], results[1]) {
		t.Fatalf("%s %v\nindex on:  %+v\nindex off: %+v", statement, args, results[0], results[1])
	}
	result := results[1]
	slices.Sort(result.returned)
	seen := []string{result.failure.Code, result.failure.Message, strings.Join(result.returned, "\n"), strings.Join(result.table, "\n")}
	if other, ok := o[key]; !ok {
		o[key] = seen
	} else if !slices.Equal(seen, other) {
		t.Fatalf("%s %v = %q, the other server %q", statement, args, seen, other)
	}
	return result
}

func indexLookupStrings(p *fixture.Pair, c fixture.Executor, query string, args ...any) ([]string, error) {
	rows, err := c.QueryContext(p.Ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var row sql.NullString
		if err := rows.Scan(&row); err != nil {
			return nil, err
		}
		out = append(out, row.String)
	}
	return out, rows.Err()
}

func TestReferenceIndexLookupMutations(t *testing.T) {
	p, oracle := fixture.NewScenario(t), indexLookupOracle{}
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c := analyzeConn(t, p, b)
			run := func(q string, count int64) {
				t.Helper()
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, count))
			}
			for _, q := range []string{
				"CREATE TABLE look (id integer PRIMARY KEY, k varchar(9), n smallint, note text)",
				"CREATE FUNCTION look_fail(integer) RETURNS integer LANGUAGE plpgsql STABLE AS 'BEGIN RAISE EXCEPTION ''no value for %'', $1; END'",
				"CREATE FUNCTION look_stable(integer) RETURNS integer LANGUAGE plpgsql STABLE AS 'BEGIN RETURN $1; END'",
				"CREATE FUNCTION look_volatile() RETURNS integer LANGUAGE sql VOLATILE AS 'SELECT 3'",
				"CREATE FUNCTION look_sql(text) RETURNS SETOF text LANGUAGE sql AS 'UPDATE look SET note = ''sql'' WHERE k = $1 RETURNING id::text'",
				"CREATE FUNCTION look_plpgsql(integer) RETURNS text LANGUAGE plpgsql AS 'DECLARE changed text; BEGIN UPDATE look SET k = ''fn'' WHERE id = $1; DELETE FROM look WHERE k = ''fn'' RETURNING id::text INTO changed; RETURN changed; END'",
			} {
				run(q, 0)
			}
			run("INSERT INTO look SELECT i, nullif('k' || i % 5, 'k4'), i % 7, NULL FROM generate_series(1, 60) AS g(i)", 60)
			run("CREATE INDEX ON look (k)", 0)
			run("CREATE INDEX ON look (n DESC, id)", 0)
			run("ANALYZE look", 0)
			run("BEGIN", 0)
			defer run("ROLLBACK", 0)
			for _, tc := range []struct {
				statement string
				args      []any
				returned  int
				index     string
				state     string
			}{
				{statement: "UPDATE look SET note = 'x' WHERE id = 7 RETURNING id::text", returned: 1, index: "look_pkey"},
				{statement: "UPDATE look SET note = 'x' WHERE k = $1 RETURNING id::text", args: []any{"k1"}, returned: 12, index: "look_k_idx"},
				{statement: "UPDATE look SET k = 'k2' WHERE k = 'k1' RETURNING id || k", returned: 12, index: "look_k_idx"},
				{statement: "UPDATE look SET id = id + 100, n = 3 WHERE n = 2 RETURNING id::text", returned: 9, index: "look_n_id_idx"},
				{statement: "UPDATE look SET id = -id WHERE id = 7 AND n = 0 RETURNING id::text", returned: 1},
				{statement: "UPDATE look AS q SET note = (SELECT max(k) FROM look) WHERE q.k = 'k3' RETURNING q.id || q.note", returned: 12, index: "look_k_idx"},
				{statement: "UPDATE look SET note = look_volatile() WHERE k = 'k3' RETURNING id || note", returned: 12, index: "look_k_idx"},
				{statement: "DELETE FROM look WHERE id = $1 RETURNING id::text", args: []any{int64(7)}, returned: 1, index: "look_pkey"},
				{statement: "DELETE FROM look WHERE 'k1' = k RETURNING id::text", returned: 12, index: "look_k_idx"},
				{statement: "DELETE FROM look WHERE n = 2 AND id > 20 AND note IS NULL RETURNING id::text", returned: 6, index: "look_n_id_idx"},
				{statement: "DELETE FROM look WHERE k = 'k1' AND id IN (SELECT id + 5 FROM look WHERE k = 'k1') RETURNING id::text", returned: 11, index: "look_k_idx"},
				{statement: "DELETE FROM look WHERE k = 'k1' AND EXISTS (SELECT 1 FROM look o WHERE o.id = look.id + 50) RETURNING id::text", returned: 2, index: "look_k_idx"},
				{statement: "DELETE FROM look WHERE id = -1 RETURNING id::text"},
				{statement: "DELETE FROM look WHERE k = $1 RETURNING id::text", args: []any{nil}},
				{statement: "UPDATE look SET note = 'x' WHERE k = NULL RETURNING id::text"},
				{statement: "UPDATE look SET note = 'x' WHERE id = 3000000000 RETURNING id::text"},
				{statement: "DELETE FROM look WHERE n = 100000 RETURNING id::text"},
				{statement: "UPDATE look SET note = 'x' WHERE id = look_stable(7) RETURNING id::text", returned: 1, index: "look_pkey"},
				{statement: "DELETE FROM look WHERE id = look_stable(7) RETURNING id::text", returned: 1, index: "look_pkey"},
				{statement: "UPDATE look SET note = 'x' WHERE id = look_volatile() RETURNING id::text", returned: 1},
				{statement: "DELETE FROM look WHERE id = 3 AND look_volatile() = 3 RETURNING id::text", returned: 1},
				{statement: "UPDATE look SET note = 'x' WHERE id = 1 / $1::integer RETURNING id::text", args: []any{int64(0)}, state: "22012"},
				{statement: "UPDATE look SET note = 'x' WHERE id = look_fail(7) RETURNING id::text", state: "P0001"},
				{statement: "DELETE FROM look WHERE id = look_fail(7) RETURNING id::text", state: "P0001"},
				{statement: "UPDATE look SET id = 8 WHERE id = 7 RETURNING id::text", state: "23505"},
				{statement: "SELECT look_sql('k1')", returned: 12},
				{statement: "SELECT look_plpgsql(7)", returned: 1},
				{statement: "WITH q AS (UPDATE look SET k = 'new' WHERE k = 'k1' RETURNING id) SELECT id::text FROM q", returned: 12, index: "look_k_idx"},
				{statement: "WITH q AS (DELETE FROM look WHERE id = 7 RETURNING id) UPDATE look SET note = 'x' WHERE k = 'k3' RETURNING id::text", returned: 12, index: "look_k_idx"},
			} {
				t.Run(tc.statement, func(t *testing.T) {
					got := oracle.mutate(t, p, b, c, tc.statement+fmt.Sprint(tc.args), tc.index, tc.statement, tc.args...)
					if len(got.returned) != tc.returned || got.failure.Code != tc.state {
						t.Fatalf("returned %v, %+v; want %d rows, SQLSTATE %q", got.returned, got.failure, tc.returned, tc.state)
					}
				})
			}
		})
	}
}

func TestReferenceIndexLookupMutationTransactions(t *testing.T) {
	p, oracle := fixture.NewScenario(t), indexLookupOracle{}
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			for _, isolation := range []string{"READ COMMITTED", "REPEATABLE READ", "SERIALIZABLE"} {
				t.Run(isolation, func(t *testing.T) {
					c, other := analyzeConn(t, p, b), analyzeConn(t, p, b)
					run := func(x fixture.Executor, q string, count int64) {
						t.Helper()
						fixture.RunStep(t, p.Ctx, x, b.Recorder, fixture.Exec(q, count))
					}
					run(c, "CREATE TABLE look (id integer PRIMARY KEY, k varchar(9), n integer)", 0)
					defer run(c, "DROP TABLE look", 0)
					run(c, "INSERT INTO look SELECT i, 'k' || i % 4, i FROM generate_series(1, 40) AS g(i)", 40)
					run(c, "CREATE INDEX ON look (k)", 0)
					run(c, "CREATE INDEX ON look (n, id)", 0)
					run(c, "ANALYZE look", 0)
					run(c, "BEGIN ISOLATION LEVEL "+isolation, 0)
					defer run(c, "ROLLBACK", 0)
					step := 0
					// check compares the statements on the present state. An older
					// snapshot than the last commit falls back to the full scan.
					check := func(index string) {
						t.Helper()
						step++
						for _, key := range []string{"k0", "k1", "k2", "new"} {
							for _, statement := range []string{
								"UPDATE look SET n = -n WHERE k = $1 RETURNING id || ' ' || n",
								"UPDATE look SET k = 'k1' WHERE k = $1 RETURNING id || k",
								"DELETE FROM look WHERE k = $1 RETURNING id || ' ' || n",
							} {
								oracle.mutate(t, p, b, c, fmt.Sprint(isolation, step, key, statement), index, statement, key)
							}
						}
						for _, tc := range []struct{ statement, index string }{
							{"UPDATE look SET n = -n WHERE id BETWEEN 3 AND 14 RETURNING id || ' ' || n", "look_pkey"},
							{"UPDATE look SET id = id + 1000 WHERE id > 36 RETURNING id::text", "look_pkey"},
							{"DELETE FROM look WHERE id = ANY ('{1,2,9,13,100,101,102,200}') RETURNING id || ' ' || n", "look_pkey"},
							{"UPDATE look SET k = 'k1' WHERE k IN ('k2', 'new', NULL) RETURNING id || k", "look_k_idx"},
							{"UPDATE look SET k = 'k4' WHERE k > 'k1' RETURNING id || k", "look_k_idx"},
							{"DELETE FROM look WHERE k IS NULL RETURNING id::text", "look_k_idx"},
							{"DELETE FROM look WHERE (n, id) > (30, 30) RETURNING id || ' ' || n", "look_n_id_idx"},
						} {
							if index == "" {
								tc.index = ""
							}
							oracle.mutate(t, p, b, c, fmt.Sprint(isolation, step, tc.statement), tc.index, tc.statement)
						}
					}
					check("look_k_idx")
					run(c, "INSERT INTO look VALUES (100, 'k1', 0), (101, 'new', 0)", 2)
					check("look_k_idx")
					run(c, "UPDATE look SET n = n + 1000 WHERE id IN (1, 5, 100)", 3) // The key stays.
					run(c, "UPDATE look SET k = 'k1' WHERE id IN (2, 6, 101)", 3)
					run(c, "UPDATE look SET k = 'k2' WHERE id = 9", 1)
					run(c, "UPDATE look SET k = NULL WHERE id IN (3, 7)", 2)
					run(c, "DELETE FROM look WHERE id IN (13, 14, 100)", 3)
					check("look_k_idx")
					run(c, "SAVEPOINT s", 0)
					run(c, "UPDATE look SET k = 'new' WHERE k = 'k1'", 11)
					run(c, "DELETE FROM look WHERE k = 'k2'", 8)
					run(c, "INSERT INTO look VALUES (102, 'k2', 1)", 1)
					check("look_k_idx")
					run(c, "ROLLBACK TO SAVEPOINT s", 0)
					check("look_k_idx")

					run(other, "INSERT INTO look VALUES (200, 'k0', 7)", 1)
					if isolation != "READ COMMITTED" {
						check("")
						return
					}
					check("look_k_idx")
					got := oracle.mutate(t, p, b, c, "other", "look_k_idx", "DELETE FROM look WHERE k = 'k0' RETURNING id::text")
					if !slices.Contains(got.returned, "200") {
						t.Fatal("the row of the other transaction is missing:", got.returned)
					}
				})
			}
		})
	}
}
