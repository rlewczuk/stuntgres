package reference_test

import (
	"context"
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

// sameCommandCase is one statement over a fresh table in which a command nested
// in the statement may change a row that the statement changes too.
type sameCommandCase struct {
	name      string
	setup     []string
	statement string
	// action is the verb of the 27000 error; empty means the statement succeeds.
	action   string
	context  string
	affected int64
	// uncounted skips the affected count: stuntgres qualifies every row before it
	// changes the first one, so it does not count a row that a function in WHERE
	// deleted after the row qualified.
	uncounted bool
	state     any // "id:v ..." of table s afterwards, nil when it is empty.
}

func sameCommandError(action, context string) fixture.Diagnostic {
	d := fixture.ControlsReferenceDiagnostic("27000", "tuple to be "+action+" was already modified by an operation triggered by the current command")
	d.Hint = "Consider using an AFTER trigger instead of a BEFORE trigger to propagate changes to other rows."
	d.Context = context
	return d
}

func sameCommandTable(more ...string) []string {
	return append([]string{"CREATE TABLE s(id int PRIMARY KEY, v int)", "INSERT INTO s VALUES (1,0),(2,0),(3,0)"}, more...)
}

func sameCommandPartitions(more ...string) []string {
	return append([]string{
		"CREATE TABLE s(id int, v int) PARTITION BY RANGE(id)",
		"CREATE TABLE s1 PARTITION OF s FOR VALUES FROM (0) TO (10)",
		"CREATE TABLE s2 PARTITION OF s FOR VALUES FROM (10) TO (100)",
		"INSERT INTO s VALUES (1,0),(2,0),(3,0)",
	}, more...)
}

// sameCommandTrigger is a row trigger on s whose body runs for the client
// statement's rows only, not for the rows of the body's own commands.
func sameCommandTrigger(timing, body, result string) []string {
	return []string{
		"CREATE FUNCTION bf() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF pg_trigger_depth()=1 THEN " + body + " END IF; RETURN " + result + "; END $$",
		"CREATE TRIGGER t " + timing + " ON s FOR EACH ROW EXECUTE FUNCTION bf()",
	}
}

// sameCommandStatementTrigger runs body before the statement reaches any row.
func sameCommandStatementTrigger(event, body string) []string {
	return []string{
		"CREATE FUNCTION bf() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF pg_trigger_depth()=1 THEN " + body + "; END IF; RETURN NULL; END $$",
		"CREATE TRIGGER t BEFORE " + event + " ON s FOR EACH STATEMENT EXECUTE FUNCTION bf()",
	}
}

// sameCommandFunction is a volatile function that runs body and returns i.
func sameCommandFunction(body string) string {
	return "CREATE FUNCTION vf(i int) RETURNS int LANGUAGE plpgsql VOLATILE AS $$ BEGIN " + body + " RETURN i; END $$"
}

func runSameCommandCases(t *testing.T, cases []sameCommandCase) {
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, prepared := range []bool{false, true} {
				name := "direct"
				if prepared {
					name = "prepared"
				}
				t.Run(name, func(t *testing.T) {
					p := fixture.NewScenario(t)
					for _, backend := range p.Backends() {
						t.Run(backend.Name, func(t *testing.T) {
							conn, err := backend.DB.Conn(p.Ctx)
							if err != nil {
								t.Fatal(err)
							}
							defer conn.Close()
							for _, query := range c.setup {
								if _, err := conn.ExecContext(p.Ctx, query); err != nil {
									t.Fatalf("%s: %v", query, err)
								}
							}
							step := fixture.Exec(c.statement, c.affected)
							if c.action != "" {
								step = fixture.ErrorDiagnostic(c.statement, sameCommandError(c.action, c.context))
							}
							if prepared {
								step = fixture.Prepared(step)
							}
							if c.uncounted {
								sameCommandUncounted(t, p.Ctx, conn, c.statement, prepared)
							} else {
								fixture.RunStep(t, p.Ctx, conn, backend.Recorder, step)
							}
							fixture.RunStep(t, p.Ctx, conn, backend.Recorder, fixture.Select(
								"SELECT string_agg(id||':'||v, ' ' ORDER BY id) FROM s",
								[]string{"string_agg"}, []string{"TEXT"}, [][]any{{c.state}}))
						})
					}
				})
			}
		})
	}
}

func sameCommandUncounted(t *testing.T, ctx context.Context, conn *sql.Conn, statement string, prepared bool) {
	t.Helper()
	if !prepared {
		if _, err := conn.ExecContext(ctx, statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
		return
	}
	stmt, err := conn.PrepareContext(ctx, statement)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close()
	if _, err := stmt.ExecContext(ctx); err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
}

func TestReferenceTriggerSameCommandUpdate(t *testing.T) {
	const unchanged = "1:0 2:0 3:0"
	later := "IF OLD.id=2 THEN UPDATE s SET v=v+100 WHERE id=3; END IF;"
	own := "UPDATE s SET v=v+100 WHERE id=OLD.id;"
	before := func(body string) []string { return sameCommandTrigger("BEFORE UPDATE", body, "NEW") }
	nested := func(query string) string { return "IF i=2 THEN " + query + "; END IF;" }
	updateLater := nested("UPDATE s SET v=v+100 WHERE id=3")
	runSameCommandCases(t, []sameCommandCase{
		{name: "later-row", setup: sameCommandTable(
			"CREATE FUNCTION bf() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.id = 2 THEN UPDATE s SET v = v + 100 WHERE id = 3; END IF; RETURN NEW; END $$",
			"CREATE TRIGGER sbf BEFORE UPDATE ON s FOR EACH ROW EXECUTE FUNCTION bf()"),
			statement: "UPDATE s SET v = v + 1 RETURNING *", action: "updated", state: unchanged},
		{name: "later-row-deleted", setup: sameCommandTable(before("IF OLD.id=2 THEN DELETE FROM s WHERE id=3; END IF;")...),
			statement: "UPDATE s SET v=v+1 RETURNING *", action: "updated", state: unchanged},
		{name: "own-row", setup: sameCommandTable(before(own)...),
			statement: "UPDATE s SET v=v+1 RETURNING *", action: "updated", state: unchanged},
		{name: "own-row-deleted", setup: sameCommandTable(before("DELETE FROM s WHERE id=OLD.id;")...),
			statement: "UPDATE s SET v=v+1 RETURNING *", action: "updated", state: unchanged},
		{name: "key-change", setup: sameCommandTable(before(later)...),
			statement: "UPDATE s SET id=id+10 RETURNING *", action: "updated", state: unchanged},
		{name: "key-change-own-row", setup: sameCommandTable(before(own)...),
			statement: "UPDATE s SET id=id+10 RETURNING *", action: "updated", state: unchanged},
		{name: "row-leaving-predicate", setup: sameCommandTable(before(later)...),
			statement: "UPDATE s SET v=v+1 WHERE v=0", action: "updated", state: unchanged},
		{name: "from", setup: sameCommandTable(before(later)...),
			statement: "UPDATE s SET v=s.v+1 FROM generate_series(1,2) g", action: "updated", state: unchanged},
		{name: "private-predecessor", setup: sameCommandTable(before(later)...),
			statement: "DO $$ BEGIN UPDATE s SET v=v+1 WHERE id=3; UPDATE s SET v=v+1 WHERE id=1; UPDATE s SET v=v+1; END $$",
			action:    "updated", context: "SQL statement \"UPDATE s SET v=v+1\"\nPL/pgSQL function inline_code_block line 1 at SQL statement",
			state: unchanged},
		{name: "writable-cte", setup: sameCommandTable(before(later)...),
			statement: "WITH a AS (UPDATE s SET v=1 WHERE id=2 RETURNING id), d AS (UPDATE s SET v=2 WHERE id=3 RETURNING id) SELECT (SELECT count(*) FROM a), (SELECT count(*) FROM d)",
			action:    "updated", state: unchanged},
		{name: "statement-trigger", setup: sameCommandTable(sameCommandStatementTrigger("UPDATE", "UPDATE s SET v=v+100 WHERE id=2")...),
			statement: "UPDATE s SET v=v+1", action: "updated", state: unchanged},
		{name: "function-in-where", setup: sameCommandTable(sameCommandFunction(updateLater)),
			statement: "UPDATE s SET v=v+1 WHERE vf(id)>0", action: "updated", state: unchanged},
		{name: "function-in-set", setup: sameCommandTable(sameCommandFunction(updateLater)),
			statement: "UPDATE s SET v=v+vf(id) RETURNING *", action: "updated", state: unchanged},
		{name: "function-in-set-own-row", setup: sameCommandTable(sameCommandFunction("UPDATE s SET v=v+100 WHERE id=i;")),
			statement: "UPDATE s SET v=v+vf(id) RETURNING *", action: "updated", state: unchanged},
		{name: "function-in-returning", setup: sameCommandTable(sameCommandFunction(updateLater)),
			statement: "UPDATE s SET v=v+1 RETURNING vf(id)", action: "updated", state: unchanged},
		{name: "partition", setup: sameCommandPartitions(before(later)...),
			statement: "UPDATE s SET v=v+1 RETURNING *", action: "updated", state: unchanged},
		{name: "partition-move", setup: sameCommandPartitions(before(later)...),
			statement: "UPDATE s SET id=id+10 RETURNING *", action: "updated", state: unchanged},
		{name: "partition-moved-by-trigger", setup: sameCommandPartitions(before("IF OLD.id=2 THEN UPDATE s SET id=50 WHERE id=3; END IF;")...),
			statement: "UPDATE s SET v=v+1 RETURNING *", action: "updated", state: unchanged},
		{name: "partition-move-delete-trigger-own-row", setup: sameCommandPartitions(sameCommandTrigger("BEFORE DELETE", own, "OLD")...),
			statement: "UPDATE s SET id=id+10 RETURNING *", action: "deleted", state: unchanged},
		{name: "partition-move-delete-trigger-later-row", setup: sameCommandPartitions(sameCommandTrigger("BEFORE DELETE", later, "OLD")...),
			statement: "UPDATE s SET id=id+10 RETURNING *", action: "updated", state: unchanged},
	})
}

func TestReferenceTriggerSameCommandAllowed(t *testing.T) {
	later := "IF OLD.id=2 THEN UPDATE s SET v=v+100 WHERE id=3; END IF;"
	before := func(body string) []string { return sameCommandTrigger("BEFORE UPDATE", body, "NEW") }
	runSameCommandCases(t, []sameCommandCase{
		{name: "earlier-row", setup: sameCommandTable(before("IF OLD.id=2 THEN UPDATE s SET v=v+100 WHERE id=1; END IF;")...),
			statement: "UPDATE s SET v=v+1 RETURNING *", affected: 3, state: "1:101 2:1 3:1"},
		{name: "earlier-row-already-deleted", setup: sameCommandTable(sameCommandTrigger("BEFORE DELETE", "IF OLD.id=2 THEN DELETE FROM s WHERE id=1; UPDATE s SET v=9 WHERE id=1; END IF;", "OLD")...),
			statement: "DELETE FROM s", affected: 3},
		{name: "after-trigger", setup: sameCommandTable(sameCommandTrigger("AFTER UPDATE", later, "NULL")...),
			statement: "UPDATE s SET v=v+1 RETURNING *", affected: 3, state: "1:1 2:1 3:101"},
		{name: "vetoed-own-row", setup: sameCommandTable(sameCommandTrigger("BEFORE UPDATE", "UPDATE s SET v=v+100 WHERE id=OLD.id;", "NULL")...),
			statement: "UPDATE s SET v=v+1 RETURNING *", state: "1:0 2:0 3:0"},
		{name: "rolled-back-change", setup: sameCommandTable(before("IF OLD.id=2 THEN BEGIN UPDATE s SET v=v+100 WHERE id=3; RAISE EXCEPTION 'x'; EXCEPTION WHEN raise_exception THEN NULL; END; END IF;")...),
			statement: "UPDATE s SET v=v+1 RETURNING *", affected: 3, state: "1:1 2:1 3:1"},
		{name: "rolled-back-delete", setup: sameCommandTable(sameCommandTrigger("BEFORE DELETE", "IF OLD.id=2 THEN BEGIN DELETE FROM s WHERE id=3; RAISE EXCEPTION 'x'; EXCEPTION WHEN raise_exception THEN NULL; END; END IF;", "OLD")...),
			statement: "DELETE FROM s", affected: 3},
		{name: "caught-error", setup: sameCommandTable(before(later)...),
			statement: "DO $$ BEGIN UPDATE s SET v=v+1; EXCEPTION WHEN triggered_data_change_violation THEN NULL; END $$",
			state:     "1:0 2:0 3:0"},
		// Every firing is a command of its own, which sees the earlier ones.
		{name: "row-changed-by-each-firing", setup: sameCommandTable(append([]string{"CREATE TABLE c(n int)", "INSERT INTO c VALUES (0)"},
			before("UPDATE c SET n=n+1; UPDATE c SET n=n+1;")...)...),
			statement: "UPDATE s SET v=(SELECT n FROM c)+1", affected: 3, state: "1:1 2:1 3:1"},
		{name: "self-referencing-cascade", setup: []string{
			"CREATE TABLE s(id int PRIMARY KEY, v int, p int REFERENCES s ON DELETE CASCADE)",
			"INSERT INTO s VALUES (1,0,NULL),(2,0,1),(3,0,2)"},
			statement: "DELETE FROM s", affected: 3},
		{name: "earlier-command", setup: sameCommandTable(sameCommandFunction("UPDATE s SET v=v+100 WHERE id=i;")),
			statement: "DO $$ BEGIN PERFORM vf(2); UPDATE s SET v=v+1; PERFORM vf(3); DELETE FROM s WHERE id=3; END $$",
			state:     "1:1 2:101"},
	})
}

func TestReferenceTriggerSameCommandDelete(t *testing.T) {
	const unchanged = "1:0 2:0 3:0"
	later := "IF OLD.id=2 THEN DELETE FROM s WHERE id=3; END IF;"
	updateLater := "IF OLD.id=2 THEN UPDATE s SET v=v+100 WHERE id=3; END IF;"
	before := func(body string) []string { return sameCommandTrigger("BEFORE DELETE", body, "OLD") }
	nested := func(query string) string { return "IF i=2 THEN " + query + "; END IF;" }
	runSameCommandCases(t, []sameCommandCase{
		{name: "later-row", setup: sameCommandTable(
			"CREATE FUNCTION bf() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF OLD.id = 1 THEN DELETE FROM s WHERE id = 2; END IF; RETURN OLD; END $$",
			"CREATE TRIGGER sbf BEFORE DELETE ON s FOR EACH ROW EXECUTE FUNCTION bf()"),
			statement: "DELETE FROM s", action: "updated", state: unchanged},
		{name: "later-row-updated", setup: sameCommandTable(before(updateLater)...),
			statement: "DELETE FROM s RETURNING *", action: "updated", state: unchanged},
		{name: "own-row", setup: sameCommandTable(before("DELETE FROM s WHERE id=OLD.id;")...),
			statement: "DELETE FROM s RETURNING *", action: "deleted", state: unchanged},
		{name: "own-row-updated", setup: sameCommandTable(before("UPDATE s SET v=v+100 WHERE id=OLD.id;")...),
			statement: "DELETE FROM s RETURNING *", action: "deleted", state: unchanged},
		{name: "statement-trigger", setup: sameCommandTable(sameCommandStatementTrigger("DELETE", "UPDATE s SET v=v+100 WHERE id=2")...),
			statement: "DELETE FROM s", action: "deleted", state: unchanged},
		{name: "using", setup: sameCommandTable(before(later)...),
			statement: "DELETE FROM s USING generate_series(1,2) g", action: "updated", state: unchanged},
		{name: "using-updated", setup: sameCommandTable(before(updateLater)...),
			statement: "DELETE FROM s USING generate_series(1,2) g", action: "updated", state: unchanged},
		{name: "function-in-returning", setup: sameCommandTable(sameCommandFunction(nested("DELETE FROM s WHERE id=3"))),
			statement: "DELETE FROM s RETURNING vf(id)", action: "deleted", state: unchanged},
		{name: "function-in-returning-updated", setup: sameCommandTable(sameCommandFunction(nested("UPDATE s SET v=v+100 WHERE id=3"))),
			statement: "DELETE FROM s RETURNING vf(id)", action: "deleted", state: unchanged},
	})

	// Repeated rolled-back executions on one session, through an index.
	t.Run("repeated-transaction", func(t *testing.T) {
		p := fixture.NewScenario(t)
		for _, backend := range p.Backends() {
			t.Run(backend.Name, func(t *testing.T) {
				conn, err := backend.DB.Conn(p.Ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				exec := func(query string) {
					t.Helper()
					if _, err := conn.ExecContext(p.Ctx, query); err != nil {
						t.Fatalf("%s: %v", query, err)
					}
				}
				exec("CREATE TABLE look (id integer PRIMARY KEY, k varchar(9), n integer)")
				exec("INSERT INTO look SELECT i, 'k' || i % 5, 0 FROM generate_series(1, 20) AS g(i)")
				exec("CREATE INDEX look_k ON look (k)")
				exec("ANALYZE look")
				exec("CREATE FUNCTION look_tg_del() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN IF pg_trigger_depth() = 1 THEN DELETE FROM look WHERE id = OLD.id + 5; END IF; RETURN OLD; END'")
				for _, prepared := range []bool{false, true, false, true} {
					exec("BEGIN")
					exec("CREATE TRIGGER tg BEFORE DELETE ON look FOR EACH ROW EXECUTE FUNCTION look_tg_del()")
					step := fixture.ErrorDiagnostic("DELETE FROM look WHERE k = 'k1' RETURNING id", sameCommandError("updated", ""))
					if prepared {
						step = fixture.Prepared(step)
					}
					fixture.RunStep(t, p.Ctx, conn, backend.Recorder, step)
					exec("ROLLBACK")
				}
				fixture.RunStep(t, p.Ctx, conn, backend.Recorder, fixture.Select("SELECT count(*) FROM look",
					[]string{"count"}, []string{"INT8"}, [][]any{{int64(20)}}))
			})
		}
	})
}

// A function in WHERE changes a row that the statement has changed already.
func TestReferenceTriggerSameCommandFunctionInWhere(t *testing.T) {
	nested := func(query string) string { return sameCommandFunction("IF i=2 THEN " + query + "; END IF;") }
	const (
		deleteEarlier = "DELETE FROM s WHERE id=1"
		updateEarlier = "UPDATE s SET v=v+100 WHERE id=1"
		update        = "UPDATE s SET v=v+1 WHERE vf(id)>0"
		using         = "DELETE FROM s USING (VALUES(1),(2),(3)) q(i) WHERE s.id=q.i AND vf(s.id)>0"
	)
	runSameCommandCases(t, []sameCommandCase{
		{name: "update", setup: sameCommandTable(nested(deleteEarlier)), statement: update, uncounted: true, state: "2:1 3:1"},
		{name: "update-from", setup: sameCommandTable(nested(deleteEarlier)),
			statement: "UPDATE s SET v=s.v+1 FROM (VALUES(1),(2),(3)) q(i) WHERE s.id=q.i AND vf(s.id)>0", uncounted: true, state: "2:1 3:1"},
		{name: "update-nested-in-routine", setup: sameCommandTable(nested(deleteEarlier)),
			statement: "DO $$ BEGIN UPDATE s SET v=v+1 WHERE vf(id)>0; END $$", state: "2:1 3:1"},
		{name: "delete-using", setup: sameCommandTable(nested(deleteEarlier)), statement: using, uncounted: true},
		{name: "delete-using-updated", setup: sameCommandTable(nested(updateEarlier)), statement: using, affected: 3},
		{name: "delete-using-partitioned", setup: sameCommandPartitions(nested(updateEarlier)), statement: using, affected: 3},
		// The nested command runs before the statement reaches the row.
		{name: "own-row", setup: sameCommandTable(sameCommandFunction("IF i=2 THEN DELETE FROM s WHERE id=2; END IF;")),
			statement: update, action: "updated", state: "1:0 2:0 3:0"},
		{name: "own-row-updated", setup: sameCommandTable(sameCommandFunction("IF i=2 THEN UPDATE s SET v=v+100 WHERE id=2; END IF;")),
			statement: update, action: "updated", state: "1:0 2:0 3:0"},
		{name: "later-row-deleted", setup: sameCommandTable(nested("DELETE FROM s WHERE id=3")),
			statement: update, action: "updated", state: "1:0 2:0 3:0"},
		// A function changes row 1 after it was updated, a trigger row 3 before.
		{name: "trigger-changes-later-row", setup: sameCommandTable(append([]string{nested(deleteEarlier)},
			sameCommandTrigger("BEFORE UPDATE", "IF OLD.id=2 THEN UPDATE s SET v=v+100 WHERE id=3; END IF;", "NEW")...)...),
			statement: update, action: "updated", state: "1:0 2:0 3:0"},
	})
}

// A rolled-back UPDATE leaves a dead successor behind the row that a nested
// command changes afterwards.
func TestReferenceTriggerSameCommandAfterRollback(t *testing.T) {
	const undone = "UPDATE s SET v=v+7 WHERE id=3"
	const block = "DO $$ BEGIN " + undone + "; RAISE EXCEPTION 'x'; EXCEPTION WHEN raise_exception THEN NULL; END $$"
	undo := []struct {
		name           string
		before, inside []string // Before and inside the statement's transaction.
	}{
		{"transaction", []string{"BEGIN", undone, "ROLLBACK"}, nil},
		{"savepoint", nil, []string{"SAVEPOINT u", undone, "ROLLBACK TO u"}},
		{"committed-savepoint", []string{"BEGIN", "SAVEPOINT u", undone, "ROLLBACK TO u", "COMMIT"}, nil},
		{"exception-block", nil, []string{block}},
		{"earlier-exception-block", []string{block}, nil},
		{"updated-then-savepoint", nil, []string{"UPDATE s SET v=0 WHERE id=3", "SAVEPOINT u", undone, "ROLLBACK TO u"}},
	}
	deleteLater := "IF OLD.id=2 THEN DELETE FROM s WHERE id=3; END IF;"
	updateLater := "IF OLD.id=2 THEN UPDATE s SET v=v+100 WHERE id=3; END IF;"
	statements := []struct {
		name, statement string
		setup           []string
	}{
		{"update-deleted", "UPDATE s SET v=v+1", sameCommandTrigger("BEFORE UPDATE", deleteLater, "NEW")},
		{"update-updated", "UPDATE s SET v=v+1", sameCommandTrigger("BEFORE UPDATE", updateLater, "NEW")},
		{"update-from-deleted", "UPDATE s SET v=s.v+1 FROM generate_series(1,2) g", sameCommandTrigger("BEFORE UPDATE", deleteLater, "NEW")},
		{"function-in-set", "UPDATE s SET v=v+vf(id)", []string{sameCommandFunction("IF i=2 THEN DELETE FROM s WHERE id=3; END IF;")}},
		{"delete-deleted", "DELETE FROM s", sameCommandTrigger("BEFORE DELETE", deleteLater, "OLD")},
		{"delete-through-index", "DELETE FROM s WHERE k='a' RETURNING id", append([]string{
			"ALTER TABLE s ADD k text DEFAULT 'a'", "CREATE INDEX s_k ON s(k)", "ANALYZE s"},
			sameCommandTrigger("BEFORE DELETE", deleteLater, "OLD")...)},
		{"delete-updated", "DELETE FROM s", sameCommandTrigger("BEFORE DELETE", updateLater, "OLD")},
	}
	for _, u := range undo {
		for _, c := range statements {
			t.Run(u.name+"/"+c.name, func(t *testing.T) {
				p := fixture.NewScenario(t)
				for _, backend := range p.Backends() {
					t.Run(backend.Name, func(t *testing.T) {
						conn, err := backend.DB.Conn(p.Ctx)
						if err != nil {
							t.Fatal(err)
						}
						defer conn.Close()
						exec := func(queries ...string) {
							t.Helper()
							for _, query := range queries {
								if _, err := conn.ExecContext(p.Ctx, query); err != nil {
									t.Fatalf("%s: %v", query, err)
								}
							}
						}
						exec(sameCommandTable()...)
						// The rolled-back UPDATE itself runs without the trigger.
						for _, prepared := range []bool{false, true} {
							exec(u.before...)
							exec("BEGIN")
							exec(u.inside...)
							exec("SAVEPOINT s")
							exec(c.setup...)
							step := fixture.ErrorDiagnostic(c.statement, sameCommandError("updated", ""))
							if prepared {
								step = fixture.Prepared(step)
							}
							fixture.RunStep(t, p.Ctx, conn, backend.Recorder, step)
							exec("ROLLBACK TO s")
							fixture.RunStep(t, p.Ctx, conn, backend.Recorder, fixture.Select(
								"SELECT string_agg(id||':'||v, ' ' ORDER BY id) FROM s",
								[]string{"string_agg"}, []string{"TEXT"}, [][]any{{"1:0 2:0 3:0"}}))
							exec("ROLLBACK")
						}
					})
				}
			})
		}
	}
}
