package reference_test

import (
	"strings"
	"stuntgres/reference/fixture"
	"testing"
)

// A routine case runs body inside a DO block, a function and a procedure. The
// invocation must fail with state, or succeed when state is empty.
type foreignKeyRoutineCase struct {
	name  string
	setup []string
	// before and then run around the invocation inside one client transaction.
	before, then []string
	body         string
	state        string
	// want and at select the full diagnostic: at is the routine's failing
	// statement, or empty when the check runs at the end of the invocation.
	want  *fixture.Diagnostic
	at    string
	after []fixture.Step
}

const (
	foreignKeyRoutinePair  = "CREATE TABLE a(i int PRIMARY KEY); CREATE TABLE b(i int REFERENCES a);"
	foreignKeyRoutineUsed  = " INSERT INTO a VALUES (1); INSERT INTO b VALUES (1);"
	foreignKeyRoutineBadFK = "ALTER TABLE b ADD FOREIGN KEY(i) REFERENCES a;"
)

var (
	foreignKeyRoutineKeys    = []string{"CREATE TABLE a(i int PRIMARY KEY)", "CREATE TABLE b(i int REFERENCES a)"}
	foreignKeyRoutineUnbound = []string{"CREATE TABLE a(i int PRIMARY KEY)", "CREATE TABLE b(i int)"}
)

func foreignKeyRoutineScenarios(t *testing.T, cases []foreignKeyRoutineCase) {
	t.Helper()
	for _, c := range cases {
		for _, carrier := range []string{"DO", "function", "procedure"} {
			t.Run(c.name+"/"+carrier, func(t *testing.T) {
				foreignKeyRoutineScenario(t, c, carrier)
			})
		}
	}
}

func foreignKeyRoutineScenario(t *testing.T, c foreignKeyRoutineCase, carrier string) {
	t.Helper()
	p := fixture.NewScenario(t)
	for _, backend := range p.Backends() {
		t.Run(backend.Name, func(t *testing.T) {
			conn, err := backend.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, conn, backend.Recorder, s) }
			exec := func(queries []string) {
				for _, q := range queries {
					count := int64(0)
					switch {
					case strings.HasPrefix(q, "INSERT"):
						count = int64(1 + strings.Count(q, "),("))
					case strings.HasPrefix(q, "DELETE"):
						count = 1
					}
					run(fixture.Exec(q, count))
				}
			}
			exec(c.setup)
			body := "$$BEGIN " + c.body + " END$$"
			invoke, routine := "DO "+body, "inline_code_block"
			switch carrier {
			case "function":
				run(fixture.Exec("CREATE FUNCTION fk_routine() RETURNS void LANGUAGE plpgsql AS "+body, 0))
				invoke, routine = "SELECT fk_routine()", "fk_routine()"
			case "procedure":
				run(fixture.Exec("CREATE PROCEDURE fk_routine() LANGUAGE plpgsql AS "+body, 0))
				invoke, routine = "CALL fk_routine()", "fk_routine()"
			}
			block := c.before != nil || c.then != nil
			if block {
				run(fixture.Exec("BEGIN", 0))
				exec(c.before)
			}
			switch {
			case c.want != nil:
				want := *c.want
				if c.at != "" {
					want.Context = "SQL statement \"" + c.at + "\"\nPL/pgSQL function " + routine + " line 1 at SQL statement"
				}
				run(fixture.ErrorDiagnostic(invoke, want))
			case c.state != "":
				run(fixture.Error(invoke, c.state))
			case carrier == "function":
				run(fixture.Select(invoke, []string{"fk_routine"}, []string{"VOID"}, [][]any{{""}}))
			default:
				run(fixture.Exec(invoke, 0))
			}
			if block {
				exec(c.then)
				run(fixture.Exec("COMMIT", 0))
			}
			for _, step := range c.after {
				run(step)
			}
		})
	}
}

// foreignKeyRoutineGone asserts that the failed routine created neither table.
func foreignKeyRoutineGone() []fixture.Step {
	return []fixture.Step{fixture.Error("SELECT i FROM a", "42P01"), fixture.Error("SELECT i FROM b", "42P01")}
}

func foreignKeyRoutineRows(table string, values ...int64) fixture.Step {
	return foreignKeyIntRows("SELECT i FROM "+table+" ORDER BY i", "i", values...)
}

func foreignKeyRoutineNull(table string) fixture.Step {
	return fixture.Select("SELECT i FROM "+table, []string{"i"}, []string{"INT4"}, [][]any{{nil}})
}

func TestReferenceForeignKeyRoutineAdded(t *testing.T) {
	child := fixture.ForeignKeyChild("b", "b_i_fkey", `Key (i)=(7) is not present in table "a".`)
	parent := fixture.ForeignKeyParent("a", "b", "b_i_fkey", `Key (i)=(1) is still referenced from table "b".`)
	cases := []foreignKeyRoutineCase{
		{name: "insert", body: foreignKeyRoutinePair + " INSERT INTO b VALUES (7);",
			want: &child, at: "INSERT INTO b VALUES (7)", after: foreignKeyRoutineGone()},
		{name: "execute-insert", state: "23503", after: foreignKeyRoutineGone(),
			body: "EXECUTE 'CREATE TABLE a(i int PRIMARY KEY)'; EXECUTE 'CREATE TABLE b(i int REFERENCES a)'; EXECUTE 'INSERT INTO b VALUES (7)';"},
		{name: "update", state: "23503", after: foreignKeyRoutineGone(),
			body: foreignKeyRoutinePair + foreignKeyRoutineUsed + " UPDATE b SET i=7;"},
		{name: "delete-parent", want: &parent, at: "DELETE FROM a", after: foreignKeyRoutineGone(),
			body: foreignKeyRoutinePair + foreignKeyRoutineUsed + " DELETE FROM a;"},
		{name: "deferred", want: &child, after: foreignKeyRoutineGone(),
			body: "CREATE TABLE a(i int PRIMARY KEY); CREATE TABLE b(i int REFERENCES a DEFERRABLE INITIALLY DEFERRED); INSERT INTO b VALUES (7);"},
		{name: "alter-add", setup: foreignKeyRoutineUnbound, state: "23503",
			body: foreignKeyRoutineBadFK + " INSERT INTO b VALUES (7);",
			// The rolled back constraint accepts the row afterwards.
			after: []fixture.Step{foreignKeyRoutineRows("b"), fixture.Exec("INSERT INTO b VALUES (7)", 1)}},
		{name: "alter-add-new-parent", setup: []string{"CREATE TABLE b(i int)"}, state: "23503",
			body:  "CREATE TABLE a(i int PRIMARY KEY); " + foreignKeyRoutineBadFK + " INSERT INTO b VALUES (7);",
			after: []fixture.Step{fixture.Error("SELECT i FROM a", "42P01"), foreignKeyRoutineRows("b")}},
		{name: "self-reference", state: "23503", after: []fixture.Step{fixture.Error("SELECT i FROM a", "42P01")},
			body: "CREATE TABLE a(i int PRIMARY KEY, p int REFERENCES a); INSERT INTO a VALUES (1,1),(2,1); INSERT INTO a VALUES (3,9);"},
		{name: "not-valid", setup: append(foreignKeyRoutineUnbound[:2:2], "INSERT INTO b VALUES (5)"), state: "23503",
			body:  "ALTER TABLE b ADD FOREIGN KEY(i) REFERENCES a NOT VALID; INSERT INTO b VALUES (7);",
			after: []fixture.Step{foreignKeyRoutineRows("b", 5)}},
		{name: "enforced", state: "23503", after: []fixture.Step{foreignKeyRoutineRows("b")},
			setup: []string{"CREATE TABLE a(i int PRIMARY KEY)", "CREATE TABLE b(i int CONSTRAINT f REFERENCES a NOT ENFORCED)"},
			body:  "ALTER TABLE b ALTER CONSTRAINT f ENFORCED; INSERT INTO b VALUES (7);"},
		{name: "temporal", state: "23503", after: foreignKeyRoutineGone(),
			body: "CREATE TABLE a(i int4range, p daterange, PRIMARY KEY(i, p WITHOUT OVERLAPS)); " +
				"CREATE TABLE b(i int4range, p daterange, FOREIGN KEY(i, PERIOD p) REFERENCES a(i, PERIOD p)); " +
				"INSERT INTO b VALUES ('[1,2)','[2020-01-01,2020-02-01)');"},
	}
	// Only ON DELETE CASCADE is supported between partitioned tables. A routine
	// cannot delete from a partitioned table natively, so only the insert runs.
	cases = append(cases, foreignKeyRoutineCase{name: "partitioned-insert", state: "23503", after: foreignKeyRoutineGone(),
		body: "CREATE TABLE a(k text, i int, PRIMARY KEY(k,i)) PARTITION BY LIST(k); CREATE TABLE a1 PARTITION OF a FOR VALUES IN ('x'); " +
			"CREATE TABLE b(k text, i int, FOREIGN KEY(k,i) REFERENCES a ON DELETE CASCADE) PARTITION BY LIST(k); CREATE TABLE b1 PARTITION OF b FOR VALUES IN ('x'); " +
			"INSERT INTO a VALUES ('x',1); INSERT INTO b VALUES ('x',1); INSERT INTO b VALUES ('x',7);"})

	// Each referential action of a parent delete and update. SET DEFAULT names
	// the missing key 9; a successful action leaves b as listed.
	for _, action := range []struct {
		name, action, state string
		deleted, updated    fixture.Step
	}{
		{name: "no-action", action: "NO ACTION", state: "23503"},
		{name: "restrict", action: "RESTRICT", state: "23001"},
		{name: "cascade", action: "CASCADE", deleted: foreignKeyRoutineRows("b"), updated: foreignKeyRoutineRows("b", 3)},
		{name: "set-null", action: "SET NULL", deleted: foreignKeyRoutineNull("b"), updated: foreignKeyRoutineNull("b")},
		{name: "set-default", action: "SET DEFAULT", state: "23503"},
	} {
		for _, event := range []struct {
			name, event, query string
			rows               fixture.Step
		}{
			{"delete", "ON DELETE", "DELETE FROM a;", action.deleted},
			{"update", "ON UPDATE", "UPDATE a SET i=3;", action.updated},
		} {
			// The NO ACTION delete is the delete-parent case above.
			if action.name == "no-action" && event.name == "delete" {
				continue
			}
			c := foreignKeyRoutineCase{name: event.name + "-" + action.name, state: action.state, after: foreignKeyRoutineGone(),
				body: "CREATE TABLE a(i int PRIMARY KEY); CREATE TABLE b(i int DEFAULT 9 REFERENCES a " + event.event + " " + action.action + ");" +
					foreignKeyRoutineUsed + " " + event.query}
			if action.state == "" {
				c.after = []fixture.Step{event.rows}
			}
			cases = append(cases, c)
		}
	}
	foreignKeyRoutineScenarios(t, cases)
}

// The foreign key exists before the routine, which first runs DDL that does
// not concern it.
func TestReferenceForeignKeyRoutineAfterDDL(t *testing.T) {
	setup := append(foreignKeyRoutineKeys[:2:2], "INSERT INTO a VALUES (1)", "INSERT INTO b VALUES (1)",
		"CREATE TABLE z(i int)", "INSERT INTO z VALUES (1)")
	unchanged := []fixture.Step{foreignKeyRoutineRows("a", 1), foreignKeyRoutineRows("b", 1), foreignKeyRoutineRows("z", 1)}
	var cases []foreignKeyRoutineCase
	for _, ddl := range []struct{ name, query string }{
		{"add-column", "ALTER TABLE z ADD COLUMN j int;"},
		{"alter-type", "ALTER TABLE z ALTER i TYPE bigint;"},
		{"drop-table", "DROP TABLE z;"},
		{"create-index", "CREATE INDEX ON z(i);"},
		{"create-temporary", "CREATE TEMP TABLE y(i int PRIMARY KEY);"},
	} {
		for _, write := range []struct{ name, query string }{
			{"child", " INSERT INTO b VALUES (7);"},
			{"parent", " DELETE FROM a;"},
		} {
			cases = append(cases, foreignKeyRoutineCase{name: ddl.name + "-" + write.name, setup: setup,
				body: ddl.query + write.query, state: "23503", after: unchanged})
		}
	}
	// The routine's only command is DDL that runs a function which writes.
	cases = append(cases, foreignKeyRoutineCase{name: "writing-rewrite", state: "23503", after: unchanged,
		setup: append(setup[:len(setup):len(setup)],
			"CREATE FUNCTION w(x int) RETURNS bigint LANGUAGE plpgsql AS 'BEGIN INSERT INTO b VALUES (7); RETURN x; END'"),
		body: "ALTER TABLE z ALTER i TYPE bigint USING w(i);"})
	foreignKeyRoutineScenarios(t, cases)
}

func TestReferenceForeignKeyRoutineValid(t *testing.T) {
	deferred := []string{"CREATE TABLE a(i int PRIMARY KEY)",
		"CREATE TABLE b(i int REFERENCES a DEFERRABLE INITIALLY DEFERRED, n int)"}
	rewrite := []string{"CREATE TABLE a(i int PRIMARY KEY)", "CREATE TABLE b(i int REFERENCES a, n int)",
		"INSERT INTO a VALUES (1),(2)", "INSERT INTO b VALUES (1,1)"}
	earlier := []string{"CREATE TABLE z(i int)", "CREATE TABLE a(i int PRIMARY KEY)",
		"CREATE TABLE b(i int REFERENCES a, n int)", "INSERT INTO a VALUES (1)"}
	cases := []foreignKeyRoutineCase{
		{name: "deferred-repaired", after: []fixture.Step{foreignKeyRoutineRows("b", 7)},
			body: "CREATE TABLE a(i int PRIMARY KEY); CREATE TABLE b(i int REFERENCES a DEFERRABLE INITIALLY DEFERRED); INSERT INTO b VALUES (7); INSERT INTO a VALUES (7);"},
		{name: "deferred-repaired-later", then: []string{"INSERT INTO a VALUES (7)"},
			body:  "CREATE TABLE a(i int PRIMARY KEY); CREATE TABLE b(i int REFERENCES a DEFERRABLE INITIALLY DEFERRED); INSERT INTO b VALUES (7);",
			after: []fixture.Step{foreignKeyRoutineRows("b", 7)}},
		{name: "rewritten-child", setup: append(rewrite[:3:3], "INSERT INTO b VALUES (1,1),(2,2)"),
			body:  "ALTER TABLE b ALTER n TYPE bigint; UPDATE b SET n=n+1; UPDATE b SET i=i; UPDATE b SET i=3-i; DELETE FROM b WHERE i=1; DELETE FROM a WHERE i=1;",
			after: []fixture.Step{foreignKeyRoutineRows("a", 2), foreignKeyRoutineRows("b", 2)}},
		{name: "rewritten-parent", setup: rewrite,
			body: "INSERT INTO a VALUES (3); ALTER TABLE a ALTER i TYPE bigint; INSERT INTO b VALUES (2,2),(3,3); UPDATE b SET n=9; " +
				"INSERT INTO a VALUES (4); UPDATE b SET i=4 WHERE i=3; DELETE FROM a WHERE i=3;",
			after: []fixture.Step{
				fixture.Select("SELECT i FROM a ORDER BY i", []string{"i"}, []string{"INT8"}, [][]any{{int64(1)}, {int64(2)}, {int64(4)}}),
				foreignKeyRoutineRows("b", 1, 2, 4)}},
		{name: "earlier-writes", setup: earlier,
			before: []string{"INSERT INTO a VALUES (2)", "INSERT INTO b VALUES (2,0)", "DELETE FROM a WHERE i=1"},
			body:   "ALTER TABLE z ADD j int; INSERT INTO b VALUES (2,1); UPDATE b SET n=5;",
			then:   []string{"INSERT INTO b VALUES (2,2)"},
			after:  []fixture.Step{foreignKeyRoutineRows("a", 2), foreignKeyRoutineRows("b", 2, 2, 2)}},
		{name: "earlier-child-delete", setup: append(earlier[:4:4], "INSERT INTO b VALUES (1,1)"),
			before: []string{"DELETE FROM b"}, body: "ALTER TABLE z ADD j int; DELETE FROM a;",
			after: []fixture.Step{foreignKeyRoutineRows("a"), foreignKeyRoutineRows("b")}},
		{name: "caught", body: foreignKeyRoutinePair + " BEGIN INSERT INTO b VALUES (7); EXCEPTION WHEN foreign_key_violation THEN INSERT INTO a VALUES (8); INSERT INTO b VALUES (8); END;",
			after: []fixture.Step{foreignKeyRoutineRows("a", 8), foreignKeyRoutineRows("b", 8)}},
		{name: "dropped", setup: foreignKeyRoutineKeys, body: "ALTER TABLE b DROP CONSTRAINT b_i_fkey; INSERT INTO b VALUES (7);",
			after: []fixture.Step{foreignKeyRoutineRows("b", 7)}},
		{name: "rolled-back", setup: foreignKeyRoutineUnbound,
			body:  "BEGIN " + foreignKeyRoutineBadFK + " RAISE division_by_zero; EXCEPTION WHEN division_by_zero THEN NULL; END; INSERT INTO b VALUES (7);",
			after: []fixture.Step{foreignKeyRoutineRows("b", 7)}},
	}
	// A pending deferred check keeps its table's definition and rows in place.
	for _, ddl := range []struct{ name, query string }{
		{"pending-alter-type", "ALTER TABLE b ALTER n TYPE bigint;"},
		{"pending-truncate", "TRUNCATE b;"},
		{"pending-drop", "DROP TABLE b;"},
	} {
		cases = append(cases, foreignKeyRoutineCase{name: ddl.name, setup: deferred, state: "55006",
			body:  "CREATE TABLE z(i int PRIMARY KEY); INSERT INTO b VALUES (7,1); " + ddl.query,
			after: []fixture.Step{foreignKeyRoutineRows("b"), fixture.Error("SELECT i FROM z", "42P01")}})
	}
	foreignKeyRoutineScenarios(t, cases)
}

// Cases that need no check inside the statement that changed the catalog.
func TestReferenceForeignKeyRoutineSeparate(t *testing.T) {
	foreignKeyScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
		tx, err := b.DB.BeginTx(p.Ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		step := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, tx, b.Recorder, s) }
		step(fixture.Exec("CREATE TABLE a(i int PRIMARY KEY)", 0))
		step(fixture.Exec("CREATE TABLE b(i int REFERENCES a)", 0))
		step(fixture.Error("INSERT INTO b VALUES (7)", "23503"))
	})
	// A function cannot COMMIT.
	for _, carrier := range []string{"DO", "procedure"} {
		t.Run("after-commit/"+carrier, func(t *testing.T) {
			foreignKeyRoutineScenario(t, foreignKeyRoutineCase{state: "23503",
				body:  foreignKeyRoutinePair + " COMMIT; INSERT INTO b VALUES (7);",
				after: []fixture.Step{foreignKeyRoutineRows("a"), foreignKeyRoutineRows("b")}}, carrier)
		})
	}
	foreignKeyRoutineScenarios(t, []foreignKeyRoutineCase{{name: "child-only",
		setup: []string{"CREATE TABLE a(i int PRIMARY KEY)"}, state: "23503",
		body:  "CREATE TABLE b(i int REFERENCES a); INSERT INTO b VALUES (7);",
		after: []fixture.Step{foreignKeyRoutineRows("a"), fixture.Error("SELECT i FROM b", "42P01")}}})
}
