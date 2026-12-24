package reference_test

import (
	"database/sql"
	"strconv"
	"testing"

	"stuntgres/reference/fixture"
)

// A referential action runs as the owner of the referencing table, so the
// policies that its triggers meet check invoker views as that owner, not as
// the user of the statement. Only the owner of c has rights on bb; the row
// mark of the view demands them again when a policy is admitted.
func cascadeInvokerSetup(run func(steps ...fixture.Step)) {
	for _, q := range []string{
		"CREATE TABLE p(k INT PRIMARY KEY)",
		"CREATE TABLE c(k INT REFERENCES p ON DELETE CASCADE ON UPDATE CASCADE)",
		"CREATE TABLE lg(a INT)", "CREATE TABLE bb(k INT)", "CREATE TABLE t(k INT)",
	} {
		run(fixture.Exec(q, 0))
	}
	run(
		fixture.Exec("INSERT INTO p VALUES (1),(2)", 2), fixture.Exec("INSERT INTO c VALUES (1),(2)", 2),
		fixture.Exec("INSERT INTO bb VALUES (1),(2)", 2), fixture.Exec("INSERT INTO t VALUES (1),(2),(3)", 3),
	)
	for _, q := range []string{
		"CREATE VIEW iv WITH (security_invoker) AS SELECT k FROM bb FOR SHARE",
		"ALTER TABLE c OWNER TO " + ruleRowsViews,
		"GRANT ALL ON lg,t,iv,p TO " + ruleRowsUser + "," + ruleRowsViews,
		"GRANT ALL ON bb TO " + ruleRowsViews,
		"ALTER TABLE t ENABLE ROW LEVEL SECURITY",
		"CREATE POLICY s ON t USING (k IN (SELECT k FROM iv))",
		"CREATE FUNCTION tf() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN INSERT INTO lg SELECT k FROM t; RETURN NULL; END $$",
		"CREATE TRIGGER tr AFTER DELETE OR UPDATE ON c FOR EACH ROW EXECUTE FUNCTION tf()",
	} {
		run(fixture.Exec(q, 0))
	}
}

func cascadeInvokerLogged(rows ...int64) fixture.Step {
	values := make([][]any, len(rows))
	for i, row := range rows {
		values[i] = []any{row}
	}
	return fixture.Select("SELECT a FROM lg ORDER BY a", []string{"a"}, []string{"INT4"}, values)
}

func TestReferenceRowSecurityCascadeInvokerView(t *testing.T) {
	for _, prepared := range []bool{false, true} {
		t.Run("prepared="+strconv.FormatBool(prepared), func(t *testing.T) {
			ruleRowsRoles(t, prepared, func(_ *testing.T, _ *fixture.Pair, _ *sql.Conn, run func(steps ...fixture.Step)) {
				cascadeInvokerSetup(run)
				for _, q := range []string{"DELETE FROM p WHERE k = 1", "UPDATE p SET k = 9 WHERE k = 1"} {
					run(fixture.Exec("BEGIN", 0), fixture.Exec("SET LOCAL ROLE "+ruleRowsUser, 0), fixture.Exec(q, 1),
						fixture.Exec("RESET ROLE", 0), cascadeInvokerLogged(1, 2), fixture.Exec("ROLLBACK", 0))
				}
				// The other way round: the rights of the user do not help.
				run(fixture.Exec("REVOKE ALL ON bb FROM "+ruleRowsViews, 0), fixture.Exec("GRANT ALL ON bb TO "+ruleRowsUser, 0))
				run(fixture.Exec("BEGIN", 0), fixture.Exec("SET LOCAL ROLE "+ruleRowsUser, 0),
					fixture.Error("DELETE FROM p WHERE k = 1", "42501"), fixture.Exec("ROLLBACK", 0))
			})
		})
	}
}
