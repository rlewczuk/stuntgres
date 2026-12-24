package reference_test

import (
	"database/sql"
	"strconv"
	"testing"

	"stuntgres/reference/fixture"
)

// Policies with a subquery filter the rows of a rule action. b belongs to
// ruleRowsTable; its rows 1 to 3 are visible, ok holds the keys 1 and 2, ok2
// the keys 2 and 3.
func rulePolicySubquery(t *testing.T, setup []string, body func(run func(steps ...fixture.Step))) {
	t.Helper()
	all := ruleRowsUser + "," + ruleRowsTable + "," + ruleRowsViews
	for _, prepared := range []bool{false, true} {
		t.Run("prepared="+strconv.FormatBool(prepared), func(t *testing.T) {
			ruleRowsRoles(t, prepared, func(_ *testing.T, _ *fixture.Pair, _ *sql.Conn, run func(steps ...fixture.Step)) {
				for _, q := range []string{
					"CREATE TABLE b(k INT PRIMARY KEY, i INT)", "CREATE TABLE lg(a INT)",
					"CREATE TABLE ok(k INT)", "CREATE TABLE ok2(k INT)", "CREATE TABLE src(k INT)",
					"CREATE TABLE lp(a INT PRIMARY KEY, n INT)",
				} {
					run(fixture.Exec(q, 0))
				}
				run(
					fixture.Exec("INSERT INTO b VALUES (1,1),(2,2),(3,3)", 3), fixture.Exec("INSERT INTO ok VALUES (1),(2)", 2),
					fixture.Exec("INSERT INTO ok2 VALUES (2),(3)", 2), fixture.Exec("INSERT INTO src VALUES (1),(2),(3)", 3),
				)
				for _, q := range append([]string{
					"ALTER TABLE b OWNER TO " + ruleRowsTable, "ALTER TABLE src OWNER TO " + ruleRowsTable,
					"CREATE VIEW wo AS SELECT k, i FROM b", "ALTER VIEW wo OWNER TO " + ruleRowsViews,
					"CREATE VIEW wi WITH (security_invoker) AS SELECT k, i FROM b",
					"GRANT ALL ON b,lg,ok,ok2,src,lp,wo,wi TO " + all,
					"ALTER TABLE b ENABLE ROW LEVEL SECURITY",
				}, setup...) {
					run(fixture.Exec(q, 0))
				}
				body(run)
			})
		})
	}
}

func TestReferenceRowSecurityRulePolicySubquery(t *testing.T) {
	const (
		same       = "1:1,2:2,3:3"
		selectAll  = "CREATE POLICY s ON b FOR SELECT USING (true)"
		updateOK   = "CREATE POLICY u ON b FOR UPDATE USING (k IN (SELECT k FROM ok))"
		deleteOK2  = "CREATE POLICY d ON b FOR DELETE USING (k IN (SELECT k FROM ok2))"
		insertOK   = "CREATE POLICY n ON b FOR INSERT WITH CHECK (k - 10 IN (SELECT k FROM ok))"
		withUpdate = "WITH x AS (UPDATE b SET i = 9) INSERT INTO lp VALUES (1, 1)"
	)
	instead := []string{
		"CREATE RULE ru AS ON UPDATE TO b DO INSTEAD INSERT INTO lg VALUES (old.k)",
		"CREATE RULE rd AS ON DELETE TO b DO INSTEAD INSERT INTO lg VALUES (old.k)",
	}
	also := []string{
		"CREATE RULE ru AS ON UPDATE TO b DO ALSO INSERT INTO lg VALUES (old.k)",
		"CREATE RULE rd AS ON DELETE TO b DO ALSO INSERT INTO lg VALUES (old.k)",
	}
	conditional := []string{
		"CREATE RULE ru AS ON UPDATE TO b WHERE old.k > 1 DO INSTEAD INSERT INTO lg VALUES (old.k)",
		"CREATE RULE rd AS ON DELETE TO b WHERE old.k > 2 DO INSTEAD INSERT INTO lg VALUES (old.k)",
	}
	permissive := []string{selectAll, updateOK, deleteOK2, insertOK}
	restrictive := []string{
		"CREATE POLICY a ON b USING (true)",
		"CREATE POLICY u ON b AS RESTRICTIVE FOR UPDATE USING (k IN (SELECT k FROM ok))",
		"CREATE POLICY d ON b AS RESTRICTIVE FOR DELETE USING (EXISTS (SELECT 1 FROM ok2 WHERE ok2.k = b.k))",
	}
	type statement struct {
		sql   string
		count int64
		b, lg string
	}
	for _, c := range []struct {
		name       string
		policies   []string
		rules      []string
		statements []statement
	}{
		{"instead", permissive, instead, []statement{
			{"UPDATE b SET i = 9", 0, same, "1,2"},
			{"UPDATE wo SET i = 9", 0, same, "1,2"},
			{"UPDATE wi SET i = 9", 0, same, "1,2"},
			{"DELETE FROM b", 0, same, "1,2,3"},
			{withUpdate, 1, same, "1,2"},
		}},
		{"instead_restrictive", restrictive, instead, []statement{
			{"UPDATE b SET i = 9", 0, same, "1,2"},
			{"UPDATE wo SET i = 9", 0, same, "1,2"},
			{"DELETE FROM b", 0, same, "1,2,3"},
		}},
		{"also", permissive, also, []statement{
			{"UPDATE b SET i = 9", 2, "1:9,2:9,3:3", "1,2"},
			{"UPDATE wo SET i = 9", 2, "1:9,2:9,3:3", "1,2"},
			{"DELETE FROM b", 2, "1:1", "1,2,3"},
		}},
		{"also_restrictive", restrictive, also, []statement{
			{"UPDATE b SET i = 9", 2, "1:9,2:9,3:3", "1,2"},
			{"DELETE FROM b", 2, "1:1", "1,2,3"},
		}},
		{"conditional", permissive, conditional, []statement{
			{"UPDATE b SET i = 9", 1, "1:9,2:2,3:3", "2"},
			{"DELETE FROM b", 1, "1:1,3:3", "3"},
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			rulePolicySubquery(t, append(append([]string{}, c.policies...), c.rules...), func(run func(steps ...fixture.Step)) {
				for _, s := range c.statements {
					ruleInvokerAs(run, ruleRowsUser, fixture.Exec(s.sql, s.count), ruleInvokerState(s.b, s.lg))
				}
			})
		})
	}
}

// A data-modifying WITH query admits the tables of the policies without a rule too.
func TestReferenceRowSecurityWithPolicySubquery(t *testing.T) {
	rulePolicySubquery(t, []string{
		"CREATE POLICY s ON b FOR SELECT USING (true)",
		"CREATE POLICY u ON b FOR UPDATE USING (k IN (SELECT k FROM ok))",
	}, func(run func(steps ...fixture.Step)) {
		ruleInvokerAs(run, ruleRowsUser, fixture.Exec("WITH x AS (UPDATE b SET i = 9) INSERT INTO lp VALUES (1, 1)", 1),
			ruleInvokerState("1:9,2:9,3:3", ""))
	})
}

// Rule actions that write the table whose policies have subqueries, and an
// INSERT ... SELECT replaced by an upsert.
func TestReferenceRowSecurityRulePolicySubqueryWrites(t *testing.T) {
	rulePolicySubquery(t, []string{
		"ALTER TABLE b FORCE ROW LEVEL SECURITY",
		"CREATE POLICY s ON b FOR SELECT USING (k IN (SELECT k FROM ok) OR k > 10)",
		"CREATE POLICY n ON b FOR INSERT WITH CHECK (k - 10 IN (SELECT k FROM ok))",
		"CREATE POLICY u ON b FOR UPDATE USING (k IN (SELECT k FROM ok))",
		"CREATE POLICY d ON b FOR DELETE USING (k IN (SELECT k FROM ok2))",
		"CREATE RULE a1 AS ON INSERT TO src DO ALSO INSERT INTO b VALUES (new.k + 10, 5)",
		"CREATE RULE a2 AS ON UPDATE TO src DO ALSO UPDATE b SET i = i + 50 WHERE k = old.k",
		"CREATE RULE a3 AS ON DELETE TO src DO INSTEAD DELETE FROM b WHERE k = old.k",
		"CREATE RULE a4 AS ON INSERT TO lg DO INSTEAD INSERT INTO lp VALUES (new.a, 1) ON CONFLICT (a) DO UPDATE SET n = lp.n + 1",
	}, func(run func(steps ...fixture.Step)) {
		ruleInvokerAs(run, ruleRowsUser, fixture.Exec("INSERT INTO src VALUES (1)", 1), ruleInvokerState("1:1,2:2,3:3,11:5", ""))
		ruleInvokerAs(run, ruleRowsUser, fixture.Error("INSERT INTO src VALUES (3)", "42501"), fixture.Step{})
		ruleInvokerAs(run, ruleRowsUser, fixture.Exec("UPDATE src SET k = k", 3), ruleInvokerState("1:51,2:52,3:3", ""))
		ruleInvokerAs(run, ruleRowsUser, fixture.Exec("DELETE FROM src", 1), ruleInvokerState("1:1,3:3", ""))
		ruleInvokerAs(run, ruleRowsUser, fixture.Exec("INSERT INTO lg SELECT k FROM b", 2),
			fixture.Select("SELECT string_agg(a || ':' || n, ',' ORDER BY a) AS lp FROM lp", []string{"lp"}, []string{"TEXT"}, [][]any{{"1:1,2:1"}}))
	})
}

// Each action checks the policies against what the actions before it left: the
// first takes row 1 away, the third adds row 3.
func TestReferenceRowSecurityRulePolicySubqueryOrder(t *testing.T) {
	rulePolicySubquery(t, []string{
		"CREATE POLICY s ON b FOR SELECT USING (true)",
		"CREATE POLICY u ON b FOR UPDATE USING (k IN (SELECT k FROM ok))",
		"CREATE RULE r AS ON UPDATE TO b DO INSTEAD (DELETE FROM ok WHERE k = 1; INSERT INTO lg VALUES (old.k); INSERT INTO ok VALUES (3); INSERT INTO lg VALUES (old.k + 100))",
	}, func(run func(steps ...fixture.Step)) {
		ruleInvokerAs(run, ruleRowsUser, fixture.Exec("UPDATE b SET i = 9", 0), ruleInvokerState("1:1,2:2,3:3", "2,102,103"))
		run(fixture.Exec("BEGIN ISOLATION LEVEL REPEATABLE READ", 0), fixture.Exec("SET LOCAL ROLE "+ruleRowsUser, 0),
			fixture.Exec("UPDATE b SET i = 9", 0), fixture.Exec("UPDATE b SET i = 9", 0), fixture.Exec("RESET ROLE", 0),
			ruleInvokerState("1:1,2:2,3:3", "2,2,3,102,102,103,103"), fixture.Exec("ROLLBACK", 0))
	})
}
