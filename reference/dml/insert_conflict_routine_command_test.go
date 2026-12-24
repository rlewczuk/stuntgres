package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

// A row that the running command, or one nested in it, wrote is an error and
// not a row to update. Errors are caught in the routine, which checks the
// message without the context, and that the command changed nothing.
func TestReferenceInsertConflictRoutineSameCommand(t *testing.T) {
	const (
		twice     = "ON CONFLICT DO UPDATE command cannot affect row a second time"
		triggered = "tuple to be updated was already modified by an operation triggered by the current command"
	)
	table := fixture.Exec("CREATE TABLE b(k int PRIMARY KEY, i int)", 0)
	log := fixture.Exec("CREATE TABLE l(code text, message text)", 0)
	add, row, rows := routineUpsertAdd, routineUpsertRow, routineUpsertRows
	caught := func(before, command string) fixture.Step {
		return routineUpsertDo("", before+" BEGIN "+command+"; INSERT INTO l VALUES('00000',''); EXCEPTION WHEN OTHERS THEN INSERT INTO l VALUES(SQLSTATE,SQLERRM); END;")
	}
	logged := func(code, message string, times int) fixture.Step {
		want := make([][]any, times)
		for i := range want {
			want[i] = []any{code, message}
		}
		return fixture.Select("SELECT code,message FROM l", []string{"code", "message"}, []string{"TEXT", "TEXT"}, want)
	}
	trigger := func(when, body string) []fixture.Step {
		return []fixture.Step{
			fixture.Exec("CREATE FUNCTION f() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN IF pg_trigger_depth()=1 THEN "+body+"; END IF; RETURN NEW; END$$", 0),
			fixture.Exec("CREATE TRIGGER t BEFORE "+when+" EXECUTE FUNCTION f()", 0),
		}
	}
	steps := func(groups ...[]fixture.Step) []fixture.Step {
		all := []fixture.Step{table, log}
		for _, group := range groups {
			all = append(all, group...)
		}
		return all
	}
	const ownKeyUpdate = "INSERT INTO b VALUES(1,9) ON CONFLICT(k) DO UPDATE SET k=11,i=b.i+1"
	routineUpsertCases(t, []routineUpsertCase{
		{"key_proposed_twice", steps([]fixture.Step{
			conflictUpdateDuplicate("INSERT INTO b VALUES(1,1),(1,2) ON CONFLICT(k) DO UPDATE SET i=5"),
			caught("", "INSERT INTO b VALUES(1,1),(1,2) ON CONFLICT(k) DO UPDATE SET i=5"),
			caught("INSERT INTO b VALUES(1,1);", "INSERT INTO b VALUES(1,1),(1,2) ON CONFLICT(k) DO UPDATE SET i=5"),
			caught(add("1", "1")+";", "INSERT INTO b VALUES(2,1),(1,1),(1,2) ON CONFLICT(k) DO UPDATE SET i=5"),
			logged("21000", twice, 3),
			rows("k,i", "b", row(1, 2))})},
		{"key_inserted_by_before_row_trigger", steps(trigger("INSERT ON b FOR EACH ROW", "INSERT INTO b VALUES(NEW.k,50)"), []fixture.Step{
			conflictUpdateDuplicate(add("1", "9")),
			caught("", add("1", "9")),
			logged("21000", twice, 1),
			rows("k,i", "b")})},
		{"key_inserted_by_before_statement_trigger", steps(trigger("INSERT ON b FOR EACH STATEMENT", "INSERT INTO b VALUES(3,50)"), []fixture.Step{
			conflictUpdateDuplicate(add("3", "9")),
			caught("", add("3", "9")),
			logged("21000", twice, 1),
			rows("k,i", "b")})},
		{"key_inserted_by_function_in_values", steps([]fixture.Step{
			fixture.Exec("CREATE FUNCTION f() RETURNS int LANGUAGE plpgsql AS 'BEGIN INSERT INTO b VALUES(1,1); RETURN 1; END'", 0),
			conflictUpdateDuplicate(add("f()", "9")),
			caught("", add("f()", "9")),
			logged("21000", twice, 1),
			rows("k,i", "b")})},
		{"key_inserted_by_cte", steps([]fixture.Step{
			conflictUpdateDuplicate("WITH a AS (INSERT INTO b VALUES(1,1) RETURNING k) INSERT INTO b SELECT k,5 FROM a ON CONFLICT(k) DO UPDATE SET i=9"),
			caught("", "WITH a AS (INSERT INTO b VALUES(1,1) RETURNING k) INSERT INTO b SELECT k,5 FROM a ON CONFLICT(k) DO UPDATE SET i=9"),
			logged("21000", twice, 1),
			rows("k,i", "b")})},
		{"later_row_updated_by_trigger", steps(trigger("UPDATE ON b FOR EACH ROW", "UPDATE b SET i=i+100 WHERE k=NEW.k+1"), []fixture.Step{
			fixture.Exec("INSERT INTO b VALUES(1,1),(2,2)", 2),
			conflictUpdateDuplicate("INSERT INTO b VALUES(1,9),(2,9) ON CONFLICT(k) DO UPDATE SET i=b.i+1"),
			caught("INSERT INTO b VALUES(3,3),(4,4);", "INSERT INTO b VALUES(3,9),(4,9) ON CONFLICT(k) DO UPDATE SET i=b.i+1"),
			logged("21000", twice, 1),
			rows("k,i", "b", row(1, 1), row(2, 2), row(3, 3), row(4, 4))})},
		{"own_row_updated_by_trigger_and_key_changes", steps(trigger("UPDATE ON b FOR EACH ROW", "UPDATE b SET i=i+100 WHERE k=OLD.k"), []fixture.Step{
			fixture.Exec("INSERT INTO b VALUES(1,1)", 1),
			caught("", ownKeyUpdate),
			fixture.Exec("DELETE FROM b", 1),
			caught("INSERT INTO b VALUES(1,1);", ownKeyUpdate),
			logged("27000", triggered, 2),
			rows("k,i", "b", row(1, 1))})},
		{"own_row_updated_by_set_function_and_key_changes", steps([]fixture.Step{
			fixture.Exec("CREATE FUNCTION f() RETURNS int LANGUAGE plpgsql AS 'BEGIN UPDATE b SET i=i+100 WHERE k=1; RETURN 7; END'", 0),
			caught("INSERT INTO b VALUES(1,1);", "INSERT INTO b VALUES(1,9) ON CONFLICT(k) DO UPDATE SET k=11,i=f()"),
			caught("", "INSERT INTO b VALUES(1,9) ON CONFLICT(k) DO UPDATE SET k=11,i=f()"),
			logged("27000", triggered, 2),
			rows("k,i", "b", row(1, 1))})},
		// Each action of a rule is a command of its own.
		{"rule_actions", []fixture.Step{table, log,
			fixture.Exec("CREATE TABLE t(k int, i int)", 0),
			fixture.Exec("CREATE RULE r AS ON INSERT TO t DO ALSO (INSERT INTO b VALUES(NEW.k,1); "+add("NEW.k", "10")+"; "+add("NEW.k", "100")+")", 0),
			fixture.Exec("INSERT INTO t VALUES(1,1),(2,2)", 2),
			rows("k,i", "b", row(1, 111), row(2, 111)),
			caught("DELETE FROM b; "+add("4", "5")+";", "INSERT INTO t VALUES(3,3)"),
			logged("00000", "", 1),
			rows("k,i", "b", row(3, 111), row(4, 5))}},
		{"rule_actions_with_cte", []fixture.Step{table, log,
			fixture.Exec("CREATE TABLE t(k int, i int)", 0),
			fixture.Exec("CREATE RULE r AS ON INSERT TO t DO ALSO (INSERT INTO b VALUES(1,1); WITH a AS ("+add("1", "10")+" RETURNING i) INSERT INTO b SELECT 2,i FROM a; "+
				"WITH a AS (INSERT INTO b VALUES(3,3) RETURNING i) INSERT INTO b SELECT 1,i FROM a ON CONFLICT(k) DO UPDATE SET i=b.i+EXCLUDED.i)", 0),
			fixture.Exec("INSERT INTO t VALUES(1,1)", 1),
			rows("k,i", "b", row(1, 14), row(2, 11), row(3, 3))}},
		{"key_proposed_twice_in_rule_action", []fixture.Step{table, log,
			fixture.Exec("CREATE TABLE t(k int, i int)", 0),
			fixture.Exec("CREATE RULE r AS ON INSERT TO t DO INSTEAD ("+add("1", "10")+"; "+add("1", "10")+"; INSERT INTO b VALUES(1,10),(1,11) ON CONFLICT(k) DO UPDATE SET i=0)", 0),
			conflictUpdateDuplicate("INSERT INTO t VALUES(1,1)"),
			caught("", "INSERT INTO t VALUES(1,1)"),
			logged("21000", twice, 1),
			rows("k,i", "b")}},
	})
}
