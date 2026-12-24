package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

// Each action of a rule sees only the newest version of a row, whether an
// earlier statement of the transaction, an earlier action or a committed
// transaction wrote the one it replaces.
func TestReferenceRuleRowVersions(t *testing.T) {
	ruleRoutes(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, held bool) {
		b.DB.SetMaxOpenConns(1)
		run := func(s ...fixture.Step) { ruleRun(t, p, b, held, s...) }
		exec := func(affected int64, queries ...string) {
			t.Helper()
			for _, q := range queries {
				run(fixture.Exec(q, affected))
			}
		}
		// pairs expects the rows of q, two INT4 columns.
		pairs := func(q, first string, want ...[2]int) {
			t.Helper()
			rows := make([][]any, len(want))
			for i, row := range want {
				rows[i] = []any{int64(row[0]), int64(row[1])}
			}
			run(ruleRows(q, []string{first, "i"}, []string{"INT4", "INT4"}, rows...))
		}
		seen := func(want ...[2]int) {
			t.Helper()
			pairs("SELECT n, i FROM s ORDER BY n, i", "n", want...)
		}
		table := func(want ...[2]int) {
			t.Helper()
			pairs("SELECT k, i FROM b ORDER BY k, i", "k", want...)
		}
		exec(0,
			"CREATE TABLE b(k INT PRIMARY KEY, i INT)",
			"CREATE TABLE t(k INT)",
			"CREATE TABLE s(n INT, i INT)",
			"CREATE TABLE m(k INT PRIMARY KEY, i INT)",
			// One UPDATE and then the read of it.
			"CREATE RULE one AS ON INSERT TO t DO ALSO (UPDATE b SET i = i + 100; INSERT INTO s SELECT 1, i FROM b)",
		)
		exec(0, "BEGIN")
		exec(1, "INSERT INTO b VALUES (1,0)", "INSERT INTO t VALUES (1)")
		exec(0, "COMMIT")
		seen([2]int{1, 100})
		table([2]int{1, 100})

		exec(0, "DROP RULE one ON t")
		exec(1, "DELETE FROM s", "DELETE FROM b", "DELETE FROM t")
		exec(0,
			// A rule that an action fires, with its own actions.
			"CREATE RULE nest AS ON UPDATE TO m DO ALSO (UPDATE b SET i = i + 1; INSERT INTO s SELECT 9, i FROM b)",
			"CREATE RULE r1 AS ON INSERT TO t DO ALSO (UPDATE b SET i = i + 100; UPDATE b SET i = i + 10; UPDATE b SET i = i + 1; INSERT INTO s SELECT 1, i FROM b)",
			"CREATE RULE r2 AS ON UPDATE TO t DO INSTEAD (DELETE FROM b WHERE k = 1; INSERT INTO b VALUES (1,77); INSERT INTO s SELECT 2, i FROM b)",
			"CREATE RULE r3 AS ON DELETE TO t DO ALSO (INSERT INTO b VALUES (1,5),(8,8) ON CONFLICT (k) DO UPDATE SET i = b.i + 1000; INSERT INTO s SELECT 3, i FROM b; UPDATE m SET i = 1; INSERT INTO s SELECT 4, i FROM b)",
		)

		// Rows that committed transactions wrote.
		exec(1, "INSERT INTO m VALUES (1,0)")
		exec(2, "INSERT INTO b VALUES (1,0),(2,0)")
		exec(1, "INSERT INTO t VALUES (1)")
		exec(0, "UPDATE t SET k = 1")
		exec(1, "DELETE FROM t")
		seen([2]int{1, 111}, [2]int{1, 111}, [2]int{2, 77}, [2]int{2, 111}, [2]int{3, 8}, [2]int{3, 111}, [2]int{3, 1077}, [2]int{4, 9}, [2]int{4, 112}, [2]int{4, 1078}, [2]int{9, 9}, [2]int{9, 112}, [2]int{9, 1078})
		exec(13, "DELETE FROM s")

		// Rows that an earlier statement of the transaction wrote.
		exec(0, "BEGIN")
		exec(3, "UPDATE b SET i = 0")
		exec(1, "INSERT INTO t VALUES (1)")
		exec(0, "UPDATE t SET k = 1")
		exec(1, "DELETE FROM t")
		seen([2]int{1, 111}, [2]int{1, 111}, [2]int{1, 111}, [2]int{2, 77}, [2]int{2, 111}, [2]int{2, 111}, [2]int{3, 111}, [2]int{3, 1077}, [2]int{3, 1111}, [2]int{4, 112}, [2]int{4, 1078}, [2]int{4, 1112}, [2]int{9, 112}, [2]int{9, 1078}, [2]int{9, 1112})
		table([2]int{1, 1078}, [2]int{2, 112}, [2]int{8, 1112})
		exec(0, "ROLLBACK")

		// Rows that savepoints of the transaction wrote.
		exec(0, "BEGIN", "SAVEPOINT a")
		exec(1, "INSERT INTO b VALUES (3,0)", "INSERT INTO t VALUES (1)")
		exec(0, "SAVEPOINT c", "UPDATE t SET k = 1")
		exec(1, "DELETE FROM t")
		seen([2]int{1, 111}, [2]int{1, 120}, [2]int{1, 223}, [2]int{1, 1189}, [2]int{2, 77}, [2]int{2, 111}, [2]int{2, 120}, [2]int{2, 223}, [2]int{3, 111}, [2]int{3, 223}, [2]int{3, 1077}, [2]int{3, 1120}, [2]int{4, 112}, [2]int{4, 224}, [2]int{4, 1078}, [2]int{4, 1121}, [2]int{9, 112}, [2]int{9, 224}, [2]int{9, 1078}, [2]int{9, 1121})
		exec(0, "ROLLBACK TO c")
		exec(1, "DELETE FROM t")
		table([2]int{1, 2190}, [2]int{2, 224}, [2]int{3, 112}, [2]int{8, 1121})
		exec(0, "COMMIT")
		table([2]int{1, 2190}, [2]int{2, 224}, [2]int{3, 112}, [2]int{8, 1121})
	})
}
