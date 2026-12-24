package reference_test

import (
	"database/sql"
	"strconv"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

// A security_invoker view checks the current user of the statement, also
// inside a rule action, which otherwise runs with the rights of the rule's
// owner. b belongs to ruleRowsTable, which owns the rules.

func ruleInvokerSetup(run func(steps ...fixture.Step)) {
	all := strings.Join([]string{ruleRowsUser, ruleRowsTable, ruleRowsViews, ruleRowsBypass}, ",")
	for _, q := range []string{
		"CREATE TABLE b(k INT PRIMARY KEY, i INT)",
		"CREATE TABLE lg(a INT)",
		"CREATE TABLE t(a INT)",
		"ALTER TABLE b OWNER TO " + ruleRowsTable,
		"ALTER TABLE t OWNER TO " + ruleRowsTable,
		"CREATE VIEW wi WITH (security_invoker) AS SELECT k, i FROM b",
		"ALTER VIEW wi OWNER TO " + ruleRowsViews,
		"CREATE VIEW noi AS SELECT k, i FROM wi",
		"ALTER VIEW noi OWNER TO " + ruleRowsTable,
		"CREATE VIEW nob AS SELECT k, i FROM wi",
		"ALTER VIEW nob OWNER TO " + ruleRowsBypass,
		"GRANT ALL ON lg,t,wi,noi,nob TO " + all,
	} {
		run(fixture.Exec(q, 0))
	}
	run(fixture.Exec("INSERT INTO b VALUES (1,1),(2,2),(3,3),(4,4)", 4))
}

var ruleInvokerPolicies = []string{
	"ALTER TABLE b ENABLE ROW LEVEL SECURITY",
	"CREATE POLICY s ON b FOR SELECT USING (k < 4)",
	"CREATE POLICY u ON b FOR UPDATE USING (k < 3) WITH CHECK (k < 3)",
	"CREATE POLICY d ON b FOR DELETE USING (k < 2)",
	"CREATE POLICY n ON b FOR INSERT WITH CHECK (k < 10)",
}

const ruleInvokerStateSQL = `SELECT coalesce((SELECT string_agg(k || ':' || i, ',' ORDER BY k) FROM b), '') AS b,
coalesce((SELECT string_agg(a::text, ',' ORDER BY a) FROM lg), '') AS lg`

func ruleInvokerState(b, lg string) fixture.Step {
	return fixture.Select(ruleInvokerStateSQL, []string{"b", "lg"}, []string{"TEXT", "TEXT"}, [][]any{{b, lg}})
}

func ruleInvokerDenied(q string) fixture.Step {
	return fixture.Error(q, "42501")
}

// ruleInvokerAs runs steps as role in a transaction that it rolls back, so
// each case starts from the same rows. The last step runs as the superuser.
func ruleInvokerAs(run func(steps ...fixture.Step), role string, statement, state fixture.Step) {
	run(fixture.Exec("BEGIN", 0), fixture.Exec("SET LOCAL ROLE "+role, 0))
	run(statement)
	if statement.State == "" {
		run(fixture.Exec("RESET ROLE", 0), state)
	}
	run(fixture.Exec("ROLLBACK", 0))
}

func ruleInvokerBoth(t *testing.T, body func(t *testing.T, run func(steps ...fixture.Step))) {
	for _, prepared := range []bool{false, true} {
		t.Run("prepared="+strconv.FormatBool(prepared), func(t *testing.T) {
			ruleRowsRoles(t, prepared, func(t *testing.T, _ *fixture.Pair, _ *sql.Conn, run func(steps ...fixture.Step)) {
				ruleInvokerSetup(run)
				body(t, run)
			})
		})
	}
}

// Reads through invoker views in an action, its subqueries and its condition.
func TestReferenceRowSecurityRuleInvokerReads(t *testing.T) {
	const same = "1:1,2:2,3:3,4:4"
	// Each rule runs for INSERT INTO t VALUES (1); the last value is lg with
	// the policies of the current user.
	actions := []struct {
		rule   string
		count  int64
		logged string
	}{
		{"DO ALSO INSERT INTO lg SELECT k FROM wi", 1, "0,1,2,3"},
		{"DO ALSO INSERT INTO lg SELECT k FROM noi", 1, "0,1,2,3"},
		{"DO ALSO INSERT INTO lg SELECT k FROM nob", 1, "0,1,2,3"},
		{"DO ALSO INSERT INTO lg VALUES ((SELECT count(*) FROM wi))", 1, "0,3"},
		{"DO ALSO INSERT INTO lg SELECT new.a FROM t WHERE new.a IN (SELECT k FROM wi)", 1, "0,1"},
		{"WHERE new.a IN (SELECT k FROM wi) DO ALSO INSERT INTO lg VALUES (new.a)", 1, "0,1"},
		{"DO ALSO INSERT INTO lg WITH c AS (SELECT k FROM noi) SELECT k FROM c", 1, "0,1,2,3"},
		{"DO ALSO UPDATE lg SET a = x.k FROM noi x WHERE x.k = new.a", 1, "1"},
		{"DO ALSO DELETE FROM lg WHERE a + new.a IN (SELECT k FROM wi)", 1, ""},
	}
	ruleInvokerBoth(t, func(t *testing.T, run func(steps ...fixture.Step)) {
		run(fixture.Exec("INSERT INTO lg VALUES (0)", 1))
		// The rule's owner has the right that the user misses.
		for _, action := range actions {
			run(fixture.Exec("CREATE OR REPLACE RULE r AS ON INSERT TO t "+action.rule, 0))
			ruleInvokerAs(run, ruleRowsUser, ruleInvokerDenied("INSERT INTO t VALUES (1)"), fixture.Step{})
		}
		// The user has the right that the rule's owner misses.
		run(fixture.Exec("GRANT ALL ON b TO "+ruleRowsUser, 0), fixture.Exec("REVOKE ALL ON b FROM "+ruleRowsTable, 0))
		for _, q := range ruleInvokerPolicies {
			run(fixture.Exec(q, 0))
		}
		for _, action := range actions {
			run(fixture.Exec("CREATE OR REPLACE RULE r AS ON INSERT TO t "+action.rule, 0))
			ruleInvokerAs(run, ruleRowsUser, fixture.Exec("INSERT INTO t VALUES (1)", action.count), ruleInvokerState(same, action.logged))
		}
		run(fixture.Exec("DROP RULE r ON t", 0))
		// Any rule on the target of INSERT ... SELECT, and a nested rule.
		run(
			fixture.Exec("CREATE TABLE t2(a INT)", 0),
			fixture.Exec("CREATE TABLE t3(a INT)", 0),
			fixture.Exec("ALTER TABLE t2 OWNER TO "+ruleRowsTable, 0),
			fixture.Exec("ALTER TABLE t3 OWNER TO "+ruleRowsViews, 0),
			fixture.Exec("GRANT ALL ON t2 TO "+ruleRowsUser+","+ruleRowsBypass, 0),
			fixture.Exec("CREATE RULE r AS ON INSERT TO t2 DO ALSO INSERT INTO lg VALUES (new.a + 100)", 0),
			fixture.Exec("CREATE RULE r AS ON INSERT TO t DO ALSO INSERT INTO t3 SELECT new.a", 0),
			fixture.Exec("CREATE RULE r AS ON INSERT TO t3 DO ALSO INSERT INTO lg SELECT k + 10 FROM wi", 0),
			fixture.Exec("GRANT INSERT ON t3 TO "+ruleRowsTable, 0),
		)
		for _, view := range []string{"wi", "noi", "nob"} {
			ruleInvokerAs(run, ruleRowsUser, fixture.Exec("INSERT INTO t2 SELECT k FROM "+view, 3), ruleInvokerState(same, "0,101,102,103"))
		}
		ruleInvokerAs(run, ruleRowsUser, fixture.Exec("INSERT INTO t VALUES (1)", 1), ruleInvokerState(same, "0,11,12,13"))
		// A definer function changes the current user for its statements.
		run(
			fixture.Exec("CREATE FUNCTION fd() RETURNS void LANGUAGE sql SECURITY DEFINER AS 'INSERT INTO t VALUES (1)'", 0),
			fixture.Exec("ALTER FUNCTION fd() OWNER TO "+ruleRowsBypass, 0),
			fixture.Exec("GRANT ALL ON b TO "+ruleRowsBypass, 0),
		)
		run(fixture.Exec("BEGIN", 0), fixture.Exec("SET LOCAL ROLE "+ruleRowsUser, 0),
			fixture.Exec("SELECT fd()", 1),
			fixture.Exec("RESET ROLE", 0), ruleInvokerState(same, "0,11,12,13,14"), fixture.Exec("ROLLBACK", 0))
		// row_security = off applies the guard to the current user.
		run(fixture.Exec("SET row_security = off", 0))
		ruleInvokerAs(run, ruleRowsUser, ruleInvokerDenied("INSERT INTO t VALUES (1)"), fixture.Step{})
		ruleInvokerAs(run, ruleRowsUser, ruleInvokerDenied("INSERT INTO t2 SELECT k FROM noi"), fixture.Step{})
		ruleInvokerAs(run, ruleRowsBypass, fixture.Exec("INSERT INTO t2 SELECT k FROM noi", 4), ruleInvokerState(same, "0,101,102,103,104"))
		run(fixture.Exec("SET row_security = on", 0))
	})
}

// Writes through invoker views in an action: the rights and the policies of b
// are those of the current user.
func TestReferenceRowSecurityRuleInvokerWrites(t *testing.T) {
	const same = "1:1,2:2,3:3,4:4"
	rls := func(message string, q string) fixture.Step {
		return fixture.ImplicitError(q, fixture.Diagnostic{Code: "42501", Message: message})
	}
	const violates = `new row violates row-level security policy for table "b"`
	for _, view := range []string{"wi", "noi"} {
		t.Run(view, func(t *testing.T) {
			// The action runs for INSERT INTO t VALUES (arg).
			actions := []struct {
				action string
				arg    int
				refuse string // the message under the policies, or ""
				b, lg  string
			}{
				{"UPDATE " + view + " SET i = i + 10", 1, "", "1:11,2:12,3:3,4:4", ""},
				{"UPDATE " + view + " SET i = 0 WHERE k = new.a", 1, "", "1:0,2:2,3:3,4:4", ""},
				{"UPDATE " + view + " SET i = 0 WHERE k = new.a", 3, "", same, ""},
				{"DELETE FROM " + view, 1, "", "2:2,3:3,4:4", ""},
				{"INSERT INTO " + view + " VALUES (5,5)", 1, "", same + ",5:5", ""},
				{"INSERT INTO " + view + " VALUES (50,5)", 1, violates, "", ""},
				{"WITH c AS (UPDATE " + view + " SET i = 100 RETURNING k) INSERT INTO lg SELECT k FROM c", 1, "", "1:100,2:100,3:3,4:4", "1,2"},
			}
			// ON CONFLICT is checked for permission only: stuntgres does not
			// support it on a table with row security.
			upsert := "INSERT INTO " + view + " VALUES (new.a, 0) ON CONFLICT (k) DO UPDATE SET i = 77"
			ruleInvokerBoth(t, func(t *testing.T, run func(steps ...fixture.Step)) {
				replace := func(action string) {
					run(fixture.Exec("CREATE OR REPLACE RULE r AS ON INSERT TO t DO ALSO "+action, 0))
				}
				insert := func(arg int) string { return "INSERT INTO t VALUES (" + strconv.Itoa(arg) + ")" }
				for _, a := range actions {
					replace(a.action)
					ruleInvokerAs(run, ruleRowsUser, ruleInvokerDenied(insert(a.arg)), fixture.Step{})
				}
				replace(upsert)
				ruleInvokerAs(run, ruleRowsUser, ruleInvokerDenied(insert(1)), fixture.Step{})
				replace(actions[0].action)
				ruleInvokerAs(run, ruleRowsUser, ruleInvokerDenied("EXPLAIN (COSTS OFF) "+insert(1)), fixture.Step{})
				run(fixture.Exec("GRANT ALL ON b TO "+ruleRowsUser, 0), fixture.Exec("REVOKE ALL ON b FROM "+ruleRowsTable, 0))
				for _, q := range ruleInvokerPolicies {
					run(fixture.Exec(q, 0))
				}
				for _, a := range actions {
					replace(a.action)
					if a.refuse != "" {
						ruleInvokerAs(run, ruleRowsUser, rls(a.refuse, insert(a.arg)), fixture.Step{})
						continue
					}
					ruleInvokerAs(run, ruleRowsUser, fixture.Exec(insert(a.arg), 1), ruleInvokerState(a.b, a.lg))
				}
				// A rule that a rule's action fires.
				run(
					fixture.Exec("CREATE TABLE t2(a INT)", 0),
					fixture.Exec("ALTER TABLE t2 OWNER TO "+ruleRowsViews, 0),
					fixture.Exec("GRANT INSERT ON t2 TO "+ruleRowsTable, 0),
					fixture.Exec("CREATE RULE r AS ON INSERT TO t2 DO ALSO UPDATE "+view+" SET i = i + 10", 0),
				)
				replace("INSERT INTO t2 VALUES (new.a)")
				ruleInvokerAs(run, ruleRowsUser, fixture.Exec(insert(1), 1), ruleInvokerState("1:11,2:12,3:3,4:4", ""))
			})
		})
	}
}

// A rule on an invoker view, written through views of both kinds.
func TestReferenceRowSecurityRuleInvokerViewRules(t *testing.T) {
	ruleInvokerBoth(t, func(t *testing.T, run func(steps ...fixture.Step)) {
		run(fixture.Exec("GRANT ALL ON b TO "+ruleRowsUser, 0))
		for _, q := range ruleInvokerPolicies {
			run(fixture.Exec(q, 0))
		}
		run(
			fixture.Exec("CREATE RULE ru AS ON UPDATE TO wi DO ALSO INSERT INTO lg VALUES (old.k)", 0),
			fixture.Exec("CREATE RULE rd AS ON DELETE TO wi DO ALSO INSERT INTO lg VALUES (old.k + 10)", 0),
		)
		for _, view := range []string{"wi", "noi", "nob"} {
			ruleInvokerAs(run, ruleRowsUser, fixture.Exec("UPDATE "+view+" SET i = 9", 2), ruleInvokerState("1:9,2:9,3:3,4:4", "1,2,3"))
			ruleInvokerAs(run, ruleRowsUser, fixture.Exec("DELETE FROM "+view, 1), ruleInvokerState("2:2,3:3,4:4", "11,12,13"))
		}
		// The rules of a view read it as a subquery, so OLD passes the SELECT
		// policies only. An action on the view reaches those rules too.
		run(fixture.Exec("CREATE RULE r AS ON INSERT TO t DO ALSO UPDATE wi SET i = 9", 0))
		ruleInvokerAs(run, ruleRowsUser, fixture.Exec("INSERT INTO t VALUES (1)", 1), ruleInvokerState("1:9,2:9,3:3,4:4", "1,2,3"))
	})
}

// The current user of the execution decides, not the one of PREPARE, and
// EXPLAIN checks the same rights.
func TestReferenceRowSecurityRuleInvokerPrepared(t *testing.T) {
	ruleRowsRoles(t, false, func(t *testing.T, _ *fixture.Pair, _ *sql.Conn, run func(steps ...fixture.Step)) {
		ruleInvokerSetup(run)
		run(
			fixture.Exec("CREATE RULE r AS ON INSERT TO t DO INSTEAD INSERT INTO lg SELECT k FROM wi", 0),
			fixture.Exec("PREPARE q AS WITH x AS (INSERT INTO t VALUES (1)) SELECT 1", 0),
			fixture.Exec("BEGIN", 0), fixture.Exec("SET LOCAL ROLE "+ruleRowsUser, 0),
			ruleInvokerDenied("EXECUTE q"), fixture.Exec("ROLLBACK", 0),
			fixture.Exec("BEGIN", 0), fixture.Exec("SET LOCAL ROLE "+ruleRowsUser, 0),
			ruleInvokerDenied("EXPLAIN INSERT INTO t VALUES (1)"), fixture.Exec("ROLLBACK", 0),
			fixture.Exec("GRANT ALL ON b TO "+ruleRowsUser, 0),
			fixture.Exec("REVOKE ALL ON b FROM "+ruleRowsTable, 0),
			fixture.Exec("ALTER TABLE b ENABLE ROW LEVEL SECURITY", 0),
			fixture.Exec("CREATE POLICY p ON b USING (k < 3)", 0),
			fixture.Exec("SET ROLE "+ruleRowsUser, 0),
			fixture.Select("EXECUTE q", []string{"?column?"}, []string{"INT4"}, [][]any{{int64(1)}}),
			fixture.Exec("RESET ROLE", 0),
			ruleInvokerState("1:1,2:2,3:3,4:4", "1,2"),
		)
	})
}

// A policy applies with the rights of its role, here the owner of the view
// that reads b, but an invoker view in its subquery checks the current user.
func TestReferenceRowSecurityRuleInvokerPolicyView(t *testing.T) {
	ruleInvokerBoth(t, func(t *testing.T, run func(steps ...fixture.Step)) {
		for _, q := range []string{
			"CREATE TABLE c(k INT)",
			"CREATE VIEW ci WITH (security_invoker) AS SELECT k FROM c",
			"CREATE VIEW v AS SELECT k, i FROM b",
			"ALTER VIEW v OWNER TO " + ruleRowsViews,
			"GRANT ALL ON b,v TO " + ruleRowsViews,
			"GRANT ALL ON ci,v TO " + ruleRowsUser,
			"GRANT SELECT ON ci TO " + ruleRowsViews,
			"ALTER TABLE b ENABLE ROW LEVEL SECURITY",
			"CREATE POLICY s ON b USING (k IN (SELECT k FROM ci))",
			"GRANT SELECT ON c TO " + ruleRowsViews,
		} {
			run(fixture.Exec(q, 0))
		}
		run(fixture.Exec("INSERT INTO c VALUES (1),(2)", 2))
		rows := fixture.Select("SELECT k FROM v ORDER BY k", []string{"k"}, []string{"INT4"}, [][]any{{int64(1)}, {int64(2)}})
		for _, q := range []string{"SELECT k FROM v ORDER BY k", "UPDATE v SET i = 9"} {
			ruleInvokerAs(run, ruleRowsUser, ruleInvokerDenied(q), fixture.Step{})
		}
		run(fixture.Exec("REVOKE SELECT ON c FROM "+ruleRowsViews, 0), fixture.Exec("GRANT SELECT ON c TO "+ruleRowsUser, 0))
		run(fixture.Exec("BEGIN", 0), fixture.Exec("SET LOCAL ROLE "+ruleRowsUser, 0),
			rows, fixture.Exec("UPDATE v SET i = 9", 2), fixture.Exec("ROLLBACK", 0))
	})
}
