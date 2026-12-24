package reference_test

import (
	"database/sql"
	"strconv"
	"testing"

	"stuntgres/reference/fixture"
)

// One statement can admit policies as several users: its own, that of a
// SECURITY DEFINER function it calls and that of a referential action it
// starts. A policy checks an invoker view as the user of the statement that
// admitted it, whichever of them runs when a row mark demands the rights again.

// statementUserPolicies are policy conditions on a view over a base table
// that demand the right on the base table of the current user again.
func statementUserPolicies(view string) []string {
	return []string{
		"k IN (SELECT k FROM " + view + "_marked)",
		"k IN (SELECT k FROM " + view + " FOR SHARE)",
		"k IN (SELECT k FROM " + view + ")",
	}
}

// statementUserSetup creates the policy tables p and t. The policy of p reads
// pbase through invoker views, that of t reads tbase.
func statementUserSetup(run func(steps ...fixture.Step)) {
	for _, q := range []string{
		"CREATE TABLE p(k INT PRIMARY KEY)",
		"CREATE TABLE c(k INT REFERENCES p ON DELETE CASCADE ON UPDATE CASCADE)",
		"CREATE TABLE t(k INT)", "CREATE TABLE lg(a INT)", "CREATE TABLE pbase(k INT)", "CREATE TABLE tbase(k INT)",
		"CREATE TABLE fired(a INT)",
	} {
		run(fixture.Exec(q, 0))
	}
	for _, table := range []string{"p", "c", "t", "pbase", "tbase"} {
		run(fixture.Exec("INSERT INTO "+table+" VALUES (1),(2)", 2))
	}
	run(fixture.Exec("INSERT INTO t VALUES (3)", 1), fixture.Exec("INSERT INTO pbase VALUES (9)", 1))
	for _, q := range []string{
		"CREATE VIEW pv WITH (security_invoker) AS SELECT k FROM pbase",
		"CREATE VIEW pv_marked WITH (security_invoker) AS SELECT k FROM pbase FOR SHARE",
		"CREATE VIEW tv WITH (security_invoker) AS SELECT k FROM tbase",
		"CREATE VIEW tv_marked WITH (security_invoker) AS SELECT k FROM tbase FOR SHARE",
		"GRANT ALL ON p,t,lg,fired,pv,pv_marked,tv,tv_marked TO " + ruleRowsUser + "," + ruleRowsViews,
		"ALTER TABLE c OWNER TO " + ruleRowsViews,
		"ALTER TABLE p ENABLE ROW LEVEL SECURITY",
		"ALTER TABLE t ENABLE ROW LEVEL SECURITY",
		"CREATE POLICY s ON p USING (true)",
		"CREATE POLICY s ON t USING (true)",
		"CREATE FUNCTION dr() RETURNS BIGINT LANGUAGE plpgsql SECURITY DEFINER AS $$ BEGIN RETURN (SELECT count(*) FROM t); END $$",
		"ALTER FUNCTION dr() OWNER TO " + ruleRowsViews,
	} {
		run(fixture.Exec(q, 0))
	}
}

// statementUserCase runs steps as the user after the grants, and undoes all.
func statementUserCase(run func(steps ...fixture.Step), grants []string, steps ...fixture.Step) {
	run(fixture.Exec("BEGIN", 0))
	for _, q := range grants {
		run(fixture.Exec(q, 0))
	}
	run(fixture.Exec("SET LOCAL ROLE "+ruleRowsUser, 0))
	run(steps...)
	run(fixture.Exec("ROLLBACK", 0))
}

func statementUserRoles(t *testing.T, body func(run func(steps ...fixture.Step))) {
	for _, prepared := range []bool{false, true} {
		t.Run("prepared="+strconv.FormatBool(prepared), func(t *testing.T) {
			ruleRowsRoles(t, prepared, func(_ *testing.T, _ *fixture.Pair, _ *sql.Conn, run func(steps ...fixture.Step)) {
				statementUserSetup(run)
				body(run)
			})
		})
	}
}

func TestReferenceRowSecurityStatementUserDefiner(t *testing.T) {
	number := func(q string, n int64) fixture.Step {
		return fixture.Select(q, []string{"n"}, []string{"INT8"}, [][]any{{n}})
	}
	statementUserRoles(t, func(run func(steps ...fixture.Step)) {
		// Each caller runs dr() in a statement of its own and returns 2.
		callers := [][2]string{
			{"c_into", "DECLARE n BIGINT; BEGIN SELECT dr() INTO n; RETURN n; END"},
			{"c_return", "BEGIN RETURN dr(); END"},
			{"c_perform", "BEGIN PERFORM dr(); RETURN 2; END"},
			{"c_insert", "BEGIN INSERT INTO lg SELECT dr(); RETURN (SELECT max(a) FROM lg); END"},
			{"c_update", "BEGIN INSERT INTO lg VALUES (0); UPDATE lg SET a = dr(); RETURN (SELECT max(a) FROM lg); END"},
			{"c_for", "DECLARE r RECORD; BEGIN FOR r IN SELECT dr() AS n LOOP RETURN r.n; END LOOP; RETURN 0; END"},
			{"c_if", "BEGIN IF (SELECT dr()) = 2 THEN RETURN 2; END IF; RETURN 0; END"},
			{"c_trigger", "BEGIN INSERT INTO fired VALUES (1); RETURN (SELECT max(a) FROM lg); END"},
		}
		run(
			fixture.Exec("CREATE FUNCTION tf() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN PERFORM dr(); INSERT INTO lg VALUES (2); RETURN NULL; END $$", 0),
			fixture.Exec("CREATE TRIGGER tr AFTER INSERT ON fired FOR EACH ROW EXECUTE FUNCTION tf()", 0),
		)
		names := []string{"dr"}
		for _, caller := range callers {
			names = append(names, caller[0])
			run(fixture.Exec("CREATE FUNCTION "+caller[0]+"() RETURNS BIGINT LANGUAGE plpgsql AS $$ "+caller[1]+" $$", 0))
		}
		for _, policy := range statementUserPolicies("tv") {
			alter := "ALTER POLICY s ON t USING (" + policy + ")"
			definer := []string{alter, "GRANT ALL ON tbase TO " + ruleRowsViews}
			caller := []string{alter, "GRANT ALL ON tbase TO " + ruleRowsUser}
			for _, name := range names {
				q := "SELECT " + name + "() AS n"
				statementUserCase(run, definer, number(q, 2))
				statementUserCase(run, caller, fixture.Error(q, "42501"))
			}
		}
		// The statement has a policy of its own, for the other user.
		for i, policy := range statementUserPolicies("pv") {
			policies := []string{
				"ALTER POLICY s ON p USING (" + policy + ")",
				"ALTER POLICY s ON t USING (" + statementUserPolicies("tv")[i] + ")",
			}
			both := append([]string{"GRANT ALL ON pbase TO " + ruleRowsUser, "GRANT ALL ON tbase TO " + ruleRowsViews}, policies...)
			swapped := append([]string{"GRANT ALL ON pbase TO " + ruleRowsViews, "GRANT ALL ON tbase TO " + ruleRowsUser}, policies...)
			for _, step := range []fixture.Step{
				fixture.Exec("INSERT INTO lg SELECT dr() FROM p", 2),
				fixture.Exec("UPDATE p SET k = k + 0 WHERE dr() = 2", 2),
				fixture.Exec("DELETE FROM p WHERE dr() = 2", 2),
				number("SELECT sum(dr())::BIGINT AS n FROM p", 4),
			} {
				statementUserCase(run, both, step)
				statementUserCase(run, swapped, fixture.Error(step.Query, "42501"))
			}
		}
	})
}

func TestReferenceRowSecurityStatementUserCascade(t *testing.T) {
	statementUserRoles(t, func(run func(steps ...fixture.Step)) {
		run(
			fixture.Exec("CREATE FUNCTION tf() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN INSERT INTO lg SELECT k FROM t; RETURN NULL; END $$", 0),
			fixture.Exec("CREATE TRIGGER tr AFTER DELETE OR UPDATE ON c FOR EACH ROW EXECUTE FUNCTION tf()", 0),
		)
		for i, policy := range statementUserPolicies("pv") {
			parent := "ALTER POLICY s ON p USING (" + policy + ")"
			child := "ALTER POLICY s ON t USING (" + statementUserPolicies("tv")[i] + ")"
			parentRight, childRight := "GRANT ALL ON pbase TO "+ruleRowsUser, "GRANT ALL ON tbase TO "+ruleRowsViews
			for _, q := range []string{"DELETE FROM p WHERE k = 1", "UPDATE p SET k = 9 WHERE k = 1"} {
				statementUserCase(run, []string{parent, parentRight}, fixture.Exec(q, 1), cascadeInvokerLogged(1, 2, 3))
				statementUserCase(run, []string{parent, child, parentRight, childRight}, fixture.Exec(q, 1), cascadeInvokerLogged(1, 2))
				// The right of the other user does not help either policy.
				statementUserCase(run, []string{parent, child, childRight, "GRANT ALL ON pbase TO " + ruleRowsViews}, fixture.Error(q, "42501"))
				statementUserCase(run, []string{parent, child, parentRight, "GRANT ALL ON tbase TO " + ruleRowsUser}, fixture.Error(q, "42501"))
			}
		}
	})
}
