package reference_test

import (
	"fmt"
	"slices"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceIndexLookupTransactions(t *testing.T) {
	const query = "SELECT id || ' ' || n || ' ' || coalesce(note, '-') FROM look WHERE k = "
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
					run(c, "CREATE TABLE look (id integer PRIMARY KEY, k varchar(9), n integer, note text)", 0)
					defer run(c, "DROP TABLE look", 0)
					run(c, "INSERT INTO look SELECT i, 'k' || i % 4, i, NULL FROM generate_series(1, 40) AS g(i)", 40)
					run(c, "CREATE INDEX ON look (k)", 0)
					run(c, "CREATE INDEX ON look (n DESC, id DESC)", 0)
					run(c, "ANALYZE look", 0)

					run(c, "BEGIN ISOLATION LEVEL "+isolation, 0)
					ended := false
					defer func() {
						if !ended { // The open transaction would block the DROP TABLE.
							run(c, "ROLLBACK", 0)
						}
					}()
					step := 0
					check := func() {
						t.Helper()
						step++
						for _, key := range []string{"k0", "k1", "k2", "k3", "new"} {
							oracle.compare(t, p, b, c, fmt.Sprint(isolation, step, key), query+"$1", key)
						}
						for _, id := range []int{1, 2, 3, 4, 5, 6, 100, 101, 102, 200} {
							oracle.compare(t, p, b, c, fmt.Sprint(isolation, step, id), "SELECT id || k || n FROM look WHERE id = $1", id)
						}
						for _, where := range []string{
							"id > 90", "id BETWEEN 3 AND 14", "id <= 6 AND id > 1", "k > 'k2'", "k <= 'k1'", "k IS NULL", "k IS NOT NULL AND id < 9",
							"k IN ('k1', 'new', NULL)", "id = ANY ('{1,2,9,13,100,101,102,200}')", "k = 'k1' AND id >= 6", "(n, id) > (9, 9)", "(n, id) <= (10, 9)",
						} {
							oracle.compare(t, p, b, c, fmt.Sprint(isolation, step, where), "SELECT id || ' ' || n || coalesce(k, '-') FROM look WHERE "+where)
						}
					}
					check()
					run(c, "INSERT INTO look VALUES (100, 'k1', 0, 'own'), (101, 'new', 0, 'own')", 2)
					check()
					run(c, "UPDATE look SET n = n + 1000 WHERE id IN (1, 5, 100)", 3) // The key stays.
					check()
					run(c, "UPDATE look SET k = 'k1', note = 'moved' WHERE id IN (2, 6, 101)", 3)
					check()
					run(c, "UPDATE look SET k = 'k2' WHERE id = 9", 1)
					run(c, "UPDATE look SET k = NULL WHERE id IN (7, 11)", 2)
					run(c, "DELETE FROM look WHERE id IN (13, 14, 100)", 3)
					check()
					run(c, "SAVEPOINT s", 0)
					run(c, "UPDATE look SET k = 'new' WHERE k = 'k1'", 11)
					run(c, "DELETE FROM look WHERE k = 'k2'", 8)
					run(c, "INSERT INTO look VALUES (102, 'k2', 1, 'inner')", 1)
					check()
					run(c, "ROLLBACK TO SAVEPOINT s", 0)
					check()

					run(other, "INSERT INTO look VALUES (200, 'k1', 7, 'other')", 1)
					check()
					run(other, "UPDATE look SET k = 'k1', note = 'other' WHERE id = 20", 1)
					run(other, "DELETE FROM look WHERE id = 21", 1)
					check()
					seen := slices.Contains(oracle.compare(t, p, b, c, isolation+" other", query+"'k1'"), "200 7 other")
					if seen != (isolation == "READ COMMITTED") {
						t.Fatal("row of the other transaction visible:", seen)
					}
					oracle.compare(t, p, b, c, isolation+" locked", query+"'k3' FOR UPDATE")
					run(c, "COMMIT", 0)
					ended = true
					check()
				})
			}
		})
	}
}
