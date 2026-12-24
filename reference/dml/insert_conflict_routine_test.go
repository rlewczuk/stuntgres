package reference_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

// routineUpsertCase runs its steps on one session, over fresh tables.
type routineUpsertCase struct {
	name  string
	steps []fixture.Step
}

// routineUpsertCases runs each case directly and prepared, under a deadline: a
// command that never finishes fails its case.
func routineUpsertCases(t *testing.T, cases []routineUpsertCase) {
	t.Helper()
	for _, c := range cases {
		for _, prepared := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/prepared=%t", c.name, prepared), func(t *testing.T) {
				insertConflictScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
					ctx, cancel := context.WithTimeout(p.Ctx, fixture.Liveness)
					defer cancel()
					session, err := b.DB.Conn(ctx)
					if err != nil {
						t.Fatal(err)
					}
					defer session.Close()
					for _, step := range c.steps {
						step.Prepared = prepared
						if step.State != "" && step.ErrorStage == "" {
							step.ErrorStage = "execute"
						}
						fixture.RunStep(t, ctx, session, b.Recorder, step)
					}
				})
			})
		}
	}
}

// routineUpsertRows selects INT4 columns, named in columns, of ordered rows.
func routineUpsertRows(columns, from string, rows ...[]any) fixture.Step {
	names := strings.Split(columns, ",")
	types := make([]string, len(names))
	for i := range types {
		types[i] = "INT4"
	}
	return fixture.Select("SELECT "+columns+" FROM "+from+" ORDER BY "+columns, names, types, rows)
}

func routineUpsertRow(values ...int64) []any {
	row := make([]any, len(values))
	for i, value := range values {
		row[i] = value
	}
	return row
}

// routineUpsertAdd adds value to the counter of key.
func routineUpsertAdd(key, value string) string {
	return "INSERT INTO b VALUES(" + key + "," + value + ") ON CONFLICT(k) DO UPDATE SET i=b.i+EXCLUDED.i"
}

func routineUpsertDo(declare, body string) fixture.Step {
	return fixture.Exec("DO $$DECLARE "+declare+" BEGIN "+body+" END$$", 0)
}

func TestReferenceInsertConflictRoutine(t *testing.T) {
	table := fixture.Exec("CREATE TABLE b(k int PRIMARY KEY, i int)", 0)
	log := fixture.Exec("CREATE TABLE l(a int, b int, c int)", 0)
	add, row, rows := routineUpsertAdd, routineUpsertRow, routineUpsertRows
	plpgsql := func(signature, body string) fixture.Step {
		return fixture.Exec("CREATE FUNCTION "+signature+" LANGUAGE plpgsql AS $$"+body+"$$", 0)
	}

	three := add("1", "1") + "; " + add("1", "10") + "; " + add("1", "100")
	var cases []routineUpsertCase
	for _, routine := range []struct {
		name  string
		setup []fixture.Step
		call  fixture.Step
	}{
		{"do", nil, routineUpsertDo("", three+";")},
		{"function", []fixture.Step{plpgsql("f() RETURNS void", "BEGIN "+three+"; END")}, fixture.Exec("DO 'BEGIN PERFORM f(); END'", 0)},
		{"sql_function", []fixture.Step{fixture.Exec("CREATE FUNCTION f() RETURNS void LANGUAGE sql AS $$"+three+"$$", 0)}, fixture.Exec("DO 'BEGIN PERFORM f(); END'", 0)},
		{"procedure", []fixture.Step{fixture.Exec("CREATE PROCEDURE f() LANGUAGE plpgsql AS $$BEGIN "+three+"; END$$", 0)}, fixture.Exec("CALL f()", 0)},
	} {
		steps := append([]fixture.Step{table}, routine.setup...)
		insert := fixture.Exec("INSERT INTO b VALUES(1,1000)", 1)
		cases = append(cases,
			routineUpsertCase{routine.name + "/new_row", append(steps[:len(steps):len(steps)],
				routine.call, rows("k,i", "b", row(1, 111)))},
			routineUpsertCase{routine.name + "/committed_row", append(steps[:len(steps):len(steps)],
				insert, routine.call, rows("k,i", "b", row(1, 1111)))},
			routineUpsertCase{routine.name + "/row_of_earlier_statement", append(steps[:len(steps):len(steps)],
				fixture.Exec("BEGIN", 0), insert, routine.call, rows("k,i", "b", row(1, 1111)),
				routine.call, fixture.Exec("COMMIT", 0), rows("k,i", "b", row(1, 1222)))},
		)
	}

	cases = append(cases, []routineUpsertCase{
		{"insert_then_upsert", []fixture.Step{table,
			routineUpsertDo("", "INSERT INTO b VALUES(1,1); INSERT INTO b VALUES(1,5) ON CONFLICT(k) DO UPDATE SET i=EXCLUDED.i;"),
			rows("k,i", "b", row(1, 5))}},
		{"loop_one_key_returning_and_row_count", []fixture.Step{table, log,
			routineUpsertDo("o int; n int; c int;", `FOR x IN 1..4 LOOP
				`+add("1", "x")+` RETURNING old.i,new.i INTO o,n; GET DIAGNOSTICS c=ROW_COUNT;
				INSERT INTO l VALUES(n,o,c); END LOOP;`),
			rows("a,b,c", "l", []any{int64(1), nil, int64(1)}, row(3, 1, 1), row(6, 3, 1), row(10, 6, 1)),
			rows("k,i", "b", row(1, 10))}},
		{"loop_several_keys", []fixture.Step{table,
			routineUpsertDo("", "FOR n IN 1..30 LOOP "+add("n%4", "1")+"; END LOOP;"),
			rows("k,i", "b", row(0, 7), row(1, 8), row(2, 8), row(3, 7))}},
		{"function_called_for_several_rows", []fixture.Step{table,
			plpgsql("f(n int) RETURNS int", "DECLARE r int; BEGIN "+add("1", "n")+" RETURNING i INTO r; RETURN r; END"),
			rows("f", "(SELECT f(n) FROM generate_series(1,3) n) s", row(1), row(3), row(6)),
			rows("k,i", "b", row(1, 6))}},
		{"sql_function_called_for_several_rows", []fixture.Step{table,
			fixture.Exec("CREATE FUNCTION f(n int) RETURNS int LANGUAGE sql AS $$"+add("1", "n")+" RETURNING i$$", 0),
			rows("f", "(SELECT f(n) FROM generate_series(1,3) n) s", row(1), row(3), row(6)),
			rows("k,i", "b", row(1, 6))}},
		{"nested_function", []fixture.Step{table,
			plpgsql("g(n int) RETURNS void", "BEGIN "+add("1", "n")+"; END"),
			plpgsql("f(n int) RETURNS int", "BEGIN PERFORM g(n); "+add("1", "10")+"; PERFORM g(n); RETURN n; END"),
			rows("f", "(SELECT f(n) FROM generate_series(1,3) n) s", row(1), row(2), row(3)),
			rows("k,i", "b", row(1, 42))}},
		{"function_over_rows_of_the_outer_command", []fixture.Step{table,
			plpgsql("f(n int) RETURNS int", "BEGIN "+add("n", "100")+"; RETURN n; END"),
			fixture.Select("INSERT INTO b VALUES(1,1),(2,2) RETURNING f(k)", []string{"f"}, []string{"INT4"}, [][]any{row(1), row(2)}),
			rows("k,i", "b", row(1, 101), row(2, 102))}},
		{"procedure_with_commit_and_rollback", []fixture.Step{table,
			fixture.Exec("CREATE PROCEDURE f() LANGUAGE plpgsql AS $$BEGIN INSERT INTO b VALUES(1,1); "+add("1", "10")+"; COMMIT; "+
				add("1", "100")+"; "+add("1", "1000")+"; ROLLBACK; "+add("1", "10000")+"; "+add("1", "100000")+"; END$$", 0),
			fixture.Exec("CALL f()", 0),
			rows("k,i", "b", row(1, 110011))}},
		{"trigger_counter", []fixture.Step{table,
			fixture.Exec("CREATE TABLE t(id int)", 0),
			plpgsql("f() RETURNS trigger", "BEGIN "+add("1", "1")+"; RETURN NEW; END"),
			fixture.Exec("CREATE TRIGGER t1 BEFORE INSERT ON t FOR EACH ROW EXECUTE FUNCTION f()", 0),
			fixture.Exec("CREATE TRIGGER t2 AFTER INSERT ON t FOR EACH ROW EXECUTE FUNCTION f()", 0),
			fixture.Exec("INSERT INTO t SELECT generate_series(1,5)", 5),
			rows("k,i", "b", row(1, 10)),
			fixture.Exec("INSERT INTO t SELECT generate_series(1,5)", 5),
			rows("k,i", "b", row(1, 20))}},
		{"caught_exception", []fixture.Step{table,
			routineUpsertDo("", "INSERT INTO b VALUES(1,1); BEGIN "+add("1", "10")+"; INSERT INTO b VALUES(2,10); RAISE EXCEPTION 'x'; EXCEPTION WHEN OTHERS THEN NULL; END; "+
				add("1", "100")+"; "+add("2", "100")+"; "+add("2", "100")+";"),
			rows("k,i", "b", row(1, 101), row(2, 200))}},
		{"rollback_to_savepoint", []fixture.Step{table,
			fixture.Exec("BEGIN", 0),
			fixture.Exec("INSERT INTO b VALUES(1,1)", 1),
			fixture.Exec("SAVEPOINT s", 0),
			routineUpsertDo("", add("1", "10")+"; "+add("1", "10")+"; "+add("2", "10")+";"),
			rows("k,i", "b", row(1, 21), row(2, 10)),
			fixture.Exec("ROLLBACK TO s", 0),
			rows("k,i", "b", row(1, 1)),
			routineUpsertDo("", add("1", "100")+"; "+add("1", "100")+"; "+add("2", "1")+"; "+add("2", "1")+";"),
			fixture.Exec("COMMIT", 0),
			rows("k,i", "b", row(1, 201), row(2, 2))}},
		{"update_and_delete_between", []fixture.Step{table,
			fixture.Exec("INSERT INTO b VALUES(1,0)", 1),
			routineUpsertDo("", "FOR n IN 1..3 LOOP "+add("1", "n")+"; IF n=2 THEN DELETE FROM b; END IF; UPDATE b SET i=i+100; END LOOP;"),
			rows("k,i", "b", row(1, 103))}},
		{"open_cursor_keeps_its_row", []fixture.Step{table,
			routineUpsertDo("c CURSOR FOR SELECT i FROM b; x int;",
				"INSERT INTO b VALUES(1,1); OPEN c; "+add("1", "5")+"; FETCH c INTO x; INSERT INTO b VALUES(2,x);"),
			rows("k,i", "b", row(1, 6), row(2, 1))}},
		{"one_command_over_many_rows", []fixture.Step{table,
			routineUpsertDo("", "INSERT INTO b SELECT n,n FROM generate_series(1,200) n; "+
				"INSERT INTO b SELECT n,1 FROM generate_series(100,300) n ON CONFLICT(k) DO UPDATE SET i=b.i+EXCLUDED.i; "+
				"INSERT INTO b SELECT n,1 FROM generate_series(1,300) n ON CONFLICT(k) DO UPDATE SET i=b.i+EXCLUDED.i;"),
			fixture.Select("SELECT count(*),sum(i),count(DISTINCT k) FROM b", []string{"count", "sum", "count"}, []string{"INT8", "INT8", "INT8"}, [][]any{row(300, 20601, 300)})}},
	}...)
	routineUpsertCases(t, cases)
}

// A counter costs the same for each upsert: this many finish well within the
// deadline of a case. The time itself is measured outside the tests.
func TestReferenceInsertConflictRoutineLoop(t *testing.T) {
	insertConflictScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		for _, step := range []fixture.Step{
			fixture.Exec("CREATE TABLE b(k int PRIMARY KEY, i int)", 0),
			routineUpsertDo("", "FOR n IN 1..10000 LOOP "+routineUpsertAdd("1", "1")+"; END LOOP;"),
			routineUpsertRows("k,i", "b", routineUpsertRow(1, 10000)),
		} {
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, step)
		}
	})
}
