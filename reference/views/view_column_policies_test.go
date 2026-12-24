package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

// viewColumnRoles runs body on one connection of every backend, with the
// statements of its run direct and prepared.
func viewColumnRoles(t *testing.T, roles []string, body func(run func(steps ...fixture.Step))) {
	t.Helper()
	for _, prepared := range []bool{false, true} {
		name := "direct"
		if prepared {
			name = "prepared"
		}
		t.Run(name, func(t *testing.T) {
			fixture.RoleReferenceCleanup(t, roles)
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					conn, err := b.DB.Conn(p.Ctx)
					if err != nil {
						t.Fatal(err)
					}
					defer func(conn *sql.Conn) { _ = conn.Close() }(conn)
					body(func(steps ...fixture.Step) {
						t.Helper()
						for _, step := range steps {
							step.Prepared = prepared
							fixture.RunStep(t, p.Ctx, conn, b.Recorder, step)
						}
					})
				})
			}
		})
	}
}

// The WHERE clause of a view reads the table, but the statement does not: the
// SELECT policies apply only to a statement that reads a column itself.
func TestReferenceViewColumnsPolicies(t *testing.T) {
	const user, owner = "view_column_policy_user", "view_column_policy_owner"
	viewColumnRoles(t, []string{user, owner}, func(run func(steps ...fixture.Step)) {
		run(
			fixture.Exec("CREATE ROLE "+user, 0),
			fixture.Exec("CREATE ROLE "+owner, 0),
			fixture.Exec("GRANT USAGE,CREATE ON SCHEMA public TO "+user+","+owner, 0),
			fixture.Exec("CREATE TABLE b(hidden BOOL, k INT PRIMARY KEY, i INT)", 0),
			fixture.Exec("INSERT INTO b VALUES (false,1,1),(true,2,2),(false,-3,3)", 3),
			fixture.Exec("ALTER TABLE b ENABLE ROW LEVEL SECURITY", 0),
			fixture.Exec("CREATE POLICY sel ON b FOR SELECT USING (NOT hidden)", 0),
			fixture.Exec("CREATE POLICY upd ON b FOR UPDATE USING (true)", 0),
			fixture.Exec("CREATE POLICY del ON b FOR DELETE USING (true)", 0),
			fixture.Exec("CREATE VIEW wi WITH (security_invoker) AS SELECT i AS ii, k AS kk FROM b WHERE k > 0", 0),
			fixture.Exec("CREATE VIEW ni WITH (security_invoker) AS SELECT kk AS k3, ii AS i3 FROM wi WHERE ii < 9", 0),
			fixture.Exec("CREATE VIEW w AS SELECT i AS ii, k AS kk FROM b WHERE k > 0", 0),
			fixture.Exec("ALTER VIEW w OWNER TO "+owner, 0),
			fixture.Exec("CREATE VIEW n AS SELECT kk AS k3, ii AS i3 FROM w WHERE ii < 9", 0),
			fixture.Exec("ALTER VIEW n OWNER TO "+owner, 0),
			fixture.Exec("GRANT ALL ON b,wi,ni,w,n TO "+user+","+owner, 0),
		)
		for _, view := range []struct{ name, key, value string }{{"wi", "kk", "ii"}, {"ni", "k3", "i3"}, {"w", "kk", "ii"}, {"n", "k3", "i3"}} {
			for _, statement := range []struct {
				query string
				count int64
			}{
				{"UPDATE " + view.name + " SET " + view.value + " = 5", 2},
				{"DELETE FROM " + view.name, 2},
				{"UPDATE " + view.name + " SET " + view.value + " = " + view.value + " + 1", 1},
				{"UPDATE " + view.name + " SET " + view.value + " = 5 WHERE " + view.key + " < 9", 1},
				{"DELETE FROM " + view.name + " WHERE " + view.key + " < 9", 1},
			} {
				run(
					fixture.Exec("BEGIN", 0),
					fixture.Exec("SET LOCAL ROLE "+user, 0),
					fixture.Exec(statement.query, statement.count),
					fixture.Exec("ROLLBACK", 0),
				)
			}
		}
	})
}

// A rule on the table needs no SELECT right on the columns that only the view's
// WHERE clause reads.
func TestReferenceViewColumnsRuleRights(t *testing.T) {
	const user, owner = "view_column_rule_user", "view_column_rule_owner"
	viewColumnRoles(t, []string{user, owner}, func(run func(steps ...fixture.Step)) {
		run(
			fixture.Exec("CREATE ROLE "+user, 0),
			fixture.Exec("CREATE ROLE "+owner, 0),
			fixture.Exec("GRANT USAGE,CREATE ON SCHEMA public TO "+user+","+owner, 0),
			fixture.Exec("CREATE TABLE b(a INT, k INT PRIMARY KEY, i INT)", 0),
			fixture.Exec("CREATE TABLE lg(o INT)", 0),
			fixture.Exec("CREATE RULE upd AS ON UPDATE TO b DO ALSO INSERT INTO lg VALUES (old.i)", 0),
			fixture.Exec("CREATE RULE del AS ON DELETE TO b DO ALSO INSERT INTO lg VALUES (old.k + 10)", 0),
			fixture.Exec("INSERT INTO b VALUES (NULL,1,7),(1,2,8)", 2),
			fixture.Exec("CREATE VIEW wi WITH (security_invoker) AS SELECT i AS ii, k AS kk FROM b WHERE a IS NULL", 0),
			fixture.Exec("CREATE VIEW w AS SELECT i AS ii, k AS kk FROM b WHERE a IS NULL", 0),
			fixture.Exec("ALTER VIEW w OWNER TO "+owner, 0),
			fixture.Exec("CREATE VIEW ni WITH (security_invoker) AS SELECT kk AS k3, ii FROM wi WHERE kk < 9", 0),
			fixture.Exec("CREATE VIEW n AS SELECT kk AS k3, ii FROM w WHERE kk < 9", 0),
			fixture.Exec("ALTER VIEW n OWNER TO "+owner, 0),
			fixture.Exec("GRANT UPDATE,DELETE,SELECT(i,k) ON b TO "+user+","+owner, 0),
			fixture.Exec("GRANT UPDATE,DELETE ON wi,w,ni,n TO "+user, 0),
			fixture.Exec("GRANT INSERT ON lg TO "+user, 0),
		)
		for _, view := range []string{"wi", "w", "ni", "n"} {
			for _, statement := range []struct {
				query  string
				logged int64
			}{{"UPDATE " + view + " SET ii = 5", 7}, {"DELETE FROM " + view, 11}} {
				run(
					fixture.Exec("BEGIN", 0),
					fixture.Exec("SET LOCAL ROLE "+user, 0),
					fixture.Exec(statement.query, 1),
					fixture.Exec("RESET ROLE", 0),
					fixture.Select("SELECT o FROM lg", []string{"o"}, []string{"INT4"}, [][]any{{statement.logged}}),
					fixture.Exec("ROLLBACK", 0),
				)
			}
		}
	})
}

// A rule's row comes from the inner view, and the outer view's WHERE clause
// reads a column of it that neither the statement nor the rule reads.
func TestReferenceViewColumnsRuleUnderFilter(t *testing.T) {
	for _, rule := range []struct {
		name, how string
		rows      [][]any // The rows of b after an UPDATE and a DELETE.
	}{
		{"also", "DO ALSO", [][]any{{int64(1), int64(5), int64(10)}}},
		{"conditional", "WHERE old.kk > 0 DO ALSO", [][]any{{int64(1), int64(5), int64(10)}}},
		{"instead", "DO INSTEAD", [][]any{{int64(1), int64(5), int64(10)}, {int64(2), int64(6), int64(20)}}},
	} {
		count := int64(1)
		if rule.name == "instead" {
			count = 0
		}
		t.Run(rule.name, func(t *testing.T) {
			viewColumnRun(t,
				fixture.Exec("CREATE TABLE b(k INT PRIMARY KEY, i INT, u INT)", 0),
				fixture.Exec("CREATE TABLE lg(a INT)", 0),
				fixture.Exec("CREATE VIEW rv AS SELECT i AS ii, u+0 AS uu, k AS kk FROM b", 0),
				fixture.Exec("CREATE VIEW n AS SELECT kk AS k3, ii AS i3 FROM rv WHERE uu > 10", 0),
				fixture.Exec("CREATE VIEW nn AS SELECT i3 AS i4, k3 AS k4 FROM n WHERE i3 < 100", 0),
				fixture.Exec("CREATE RULE upd AS ON UPDATE TO rv "+rule.how+" INSERT INTO lg VALUES (old.kk + 10)", 0),
				fixture.Exec("CREATE RULE del AS ON DELETE TO rv "+rule.how+" INSERT INTO lg VALUES (old.kk)", 0),
				fixture.Exec("INSERT INTO b VALUES (1,5,10),(2,6,20)", 2),
				fixture.Exec("UPDATE n SET i3 = 6", count),
				fixture.Exec("UPDATE nn SET i4 = 6", count),
				fixture.Exec("DELETE FROM nn", count),
				fixture.Select("SELECT a FROM lg ORDER BY a", []string{"a"}, []string{"INT4"}, [][]any{{int64(2)}, {int64(12)}, {int64(12)}}),
				fixture.Select("SELECT k,i,u FROM b ORDER BY k", []string{"k", "i", "u"}, []string{"INT4", "INT4", "INT4"}, rule.rows),
			)
		})
	}
}

// Each view of the chain has a rule, and each row that a rule reads is computed
// under the filters of all outer views. The filter column needs no SELECT right.
func TestReferenceViewColumnsRuleChain(t *testing.T) {
	const user, owner = "view_column_chain_user", "view_column_chain_owner"
	viewColumnRoles(t, []string{user, owner}, func(run func(steps ...fixture.Step)) {
		run(
			fixture.Exec("CREATE ROLE "+user, 0),
			fixture.Exec("CREATE ROLE "+owner, 0),
			fixture.Exec("GRANT USAGE,CREATE ON SCHEMA public TO "+user+","+owner, 0),
			fixture.Exec("CREATE TABLE b(k INT PRIMARY KEY, i INT, u INT)", 0),
			fixture.Exec("CREATE TABLE lg(a INT)", 0),
			fixture.Exec("CREATE TABLE lim(x INT)", 0),
			fixture.Exec("INSERT INTO b VALUES (1,5,10),(2,6,20)", 2),
			fixture.Exec("INSERT INTO lim VALUES (15)", 1),
			fixture.Exec("CREATE VIEW r2 AS SELECT u+0 AS u2, i AS i2, k AS k2 FROM b", 0),
			fixture.Exec("CREATE VIEW r1 AS SELECT k2 AS k1, i2 AS i1, u2 AS u1 FROM r2", 0),
			fixture.Exec("CREATE RULE upd AS ON UPDATE TO r2 DO ALSO INSERT INTO lg VALUES (old.k2 + 20)", 0),
			fixture.Exec("CREATE RULE del AS ON DELETE TO r2 DO ALSO INSERT INTO lg VALUES (old.k2 + 40)", 0),
			fixture.Exec("CREATE RULE upd AS ON UPDATE TO r1 DO ALSO INSERT INTO lg VALUES (old.k1 + 10)", 0),
			fixture.Exec("CREATE RULE del AS ON DELETE TO r1 DO ALSO INSERT INTO lg VALUES (old.k1 + 30)", 0),
			fixture.Exec("CREATE VIEW f AS SELECT i1 AS i0, k1 AS k0 FROM r1 WHERE u1 > 15", 0),
			fixture.Exec("CREATE VIEW fi WITH (security_invoker) AS SELECT i1 AS i0, k1 AS k0 FROM r1 WHERE u1 > 15", 0),
			fixture.Exec("CREATE VIEW fs AS SELECT i1 AS i0, k1 AS k0 FROM r1 WHERE EXISTS (SELECT 1 FROM lim WHERE x < r1.u1)", 0),
			fixture.Exec("ALTER VIEW f OWNER TO "+owner, 0),
			fixture.Exec("GRANT UPDATE,DELETE,SELECT(i1,k1) ON r1 TO "+user+","+owner, 0),
			fixture.Exec("GRANT SELECT(k2) ON r2 TO "+user, 0),
			fixture.Exec("GRANT UPDATE,DELETE ON f,fi,fs TO "+user, 0),
		)
		for _, view := range []string{"f", "fi", "fs"} {
			for _, statement := range []struct {
				query  string
				logged [][]any
			}{
				{"UPDATE " + view + " SET i0 = 9", [][]any{{int64(12)}, {int64(22)}}},
				{"DELETE FROM " + view, [][]any{{int64(32)}, {int64(42)}}},
			} {
				run(
					fixture.Exec("BEGIN", 0),
					fixture.Exec("SET LOCAL ROLE "+user, 0),
					fixture.Exec(statement.query, 1),
					fixture.Exec("RESET ROLE", 0),
					fixture.Select("SELECT a FROM lg ORDER BY a", []string{"a"}, []string{"INT4"}, statement.logged),
					fixture.Exec("ROLLBACK", 0),
				)
			}
		}
	})
}

// A rule's row is read with the rights of the view's owner, also when the user
// has other rights on the table.
func TestReferenceViewColumnsRuleOwnerRights(t *testing.T) {
	const user, owner = "view_column_producer_user", "view_column_producer_owner"
	viewColumnRoles(t, []string{user, owner}, func(run func(steps ...fixture.Step)) {
		run(
			fixture.Exec("CREATE ROLE "+user, 0),
			fixture.Exec("CREATE ROLE "+owner, 0),
			fixture.Exec("GRANT USAGE,CREATE ON SCHEMA public TO "+user+","+owner, 0),
			fixture.Exec("CREATE TABLE b(h INT, k INT PRIMARY KEY, i INT, u INT)", 0),
			fixture.Exec("CREATE TABLE lg(o INT)", 0),
			fixture.Exec("CREATE RULE upd AS ON UPDATE TO b DO ALSO INSERT INTO lg VALUES (old.k)", 0),
			fixture.Exec("INSERT INTO b VALUES (0,1,7,3),(1,2,8,4)", 2),
			fixture.Exec("CREATE VIEW w AS SELECT u AS uu, i AS ii, k AS kk FROM b WHERE h = 0", 0),
			fixture.Exec("CREATE VIEW ni WITH (security_invoker) AS SELECT kk AS k3, ii AS i3, uu AS u3 FROM w", 0),
			fixture.Exec("ALTER VIEW w OWNER TO "+owner, 0),
			fixture.Exec("GRANT SELECT,UPDATE ON b TO "+owner, 0),
			fixture.Exec("GRANT SELECT(h) ON b TO "+user, 0),
			fixture.Exec("GRANT SELECT,UPDATE ON w,ni TO "+user, 0),
		)
		for _, query := range []string{"UPDATE w SET ii = uu + 20", "UPDATE ni SET i3 = u3 + 20"} {
			run(
				fixture.Exec("BEGIN", 0),
				fixture.Exec("SET LOCAL ROLE "+user, 0),
				fixture.Exec(query, 1),
				fixture.Exec("RESET ROLE", 0),
				fixture.Select("SELECT o FROM lg", []string{"o"}, []string{"INT4"}, [][]any{{int64(1)}}),
				fixture.Exec("ROLLBACK", 0),
			)
		}
	})
}
