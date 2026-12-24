package reference_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

// panicScenario installs the program of panic_boom(integer). On zero it panics
// with the marker in stuntgres and raises 22012 in PostgreSQL. On -1 it fails
// with another panic value and SQLSTATE. Other values it returns.
func panicScenario(t *testing.T, body func(*testing.T, *fixture.Pair, fixture.Backend, any)) {
	t.Helper()
	marker := &struct{ name string }{"statement panic"}
	language := stuntgres.HostLanguageDefinition{
		Provider: "reference-go-panic", ABIVersion: "v1", Name: "go_panic",
		HandlerName: stuntgres.HostName{Schema: "public", Name: "go_panic_handler"},
		Handler: func(ctx context.Context, program stuntgres.HostProgramFunc, args []stuntgres.HostObject) (stuntgres.HostObject, error) {
			return program(ctx, args)
		},
		Conversions: []stuntgres.HostConversionDefinition{{
			ID: "int4", Type: stuntgres.HostInt4, Bootstrap: true,
			FromName: stuntgres.HostName{Schema: "public", Name: "go_panic_from"},
			ToName:   stuntgres.HostName{Schema: "public", Name: "go_panic_to"},
			FromSQL: func(_ context.Context, v stuntgres.HostSQLValue) (stuntgres.HostObject, error) {
				return stuntgres.HostObject{Null: v.Null, Value: v.Int64}, nil
			},
			ToSQL: func(_ context.Context, v stuntgres.HostObject) (stuntgres.HostSQLValue, error) {
				return stuntgres.HostSQLValue{Type: stuntgres.HostInt4, Int64: v.Value.(int64)}, nil
			},
		}},
		Defaults: []stuntgres.HostDefaultDefinition{{Type: stuntgres.HostInt4, FromID: "int4", ToID: "int4"}},
		Programs: []stuntgres.HostProgramDefinition{{
			ID: "boom", Version: "1", Inputs: []stuntgres.HostType{stuntgres.HostInt4}, Result: stuntgres.HostInt4,
			Execute: func(_ context.Context, args []stuntgres.HostObject) (stuntgres.HostObject, error) {
				switch args[0].Value.(int64) {
				case 0:
					panic(marker)
				case -1:
					panic("a later panic")
				}
				return args[0], nil
			},
		}},
	}
	p := fixture.NewScenarioWithDriverConfig(t, func(d *stuntgres.Driver) error { return d.RegisterHostLanguage(language) })
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) { body(t, p, b, marker) })
	}
}

// panicFails runs call, which must fail in panic_boom: with the marker itself in
// stuntgres, with SQLSTATE 22012 in PostgreSQL.
func panicFails(t *testing.T, b fixture.Backend, marker any, call func() error) {
	t.Helper()
	var value any
	var err error
	func() {
		defer func() { value = recover() }()
		err = call()
	}()
	if b.PG {
		fixture.State(t, err, "22012")
	} else if value != marker || err != nil {
		t.Fatalf("panic = %v, error = %v", value, err)
	}
}

func panicExec(t *testing.T, ctx context.Context, c *sql.Conn, queries ...string) {
	t.Helper()
	for _, query := range queries {
		if _, err := c.ExecContext(ctx, query); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
}

// panicPrepared executes a driver statement. database/sql does not release the
// connection of a sql.Stmt when the driver panics, so this bypasses it.
func panicPrepared(ctx context.Context, c *sql.Conn, query string) (err error) {
	var value any
	err = c.Raw(func(raw any) error {
		s, err := raw.(driver.ConnPrepareContext).PrepareContext(ctx, query)
		if err != nil {
			return err
		}
		defer s.Close()
		defer func() { value = recover() }()
		_, err = s.(driver.StmtExecContext).ExecContext(ctx, nil)
		return err
	})
	if value != nil {
		panic(value)
	}
	return err
}

// panicAftermath checks that the failure stored nothing beyond kept, that both
// sessions can write and run DDL, and that no lock and no lease stays held.
func panicAftermath(t *testing.T, ctx context.Context, failed, other *sql.Conn, kept string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, fixture.Liveness)
	defer cancel()
	stored := func(c *sql.Conn, want string) {
		t.Helper()
		var rows string
		var created bool
		if err := c.QueryRowContext(ctx, "SELECT coalesce(string_agg(a::text,',' ORDER BY a),''), to_regclass('panic_new') IS NOT NULL FROM panic_t").Scan(&rows, &created); err != nil {
			t.Fatal(err)
		}
		if rows != want || created {
			t.Fatalf("stored rows %q (want %q), new table %v", rows, want, created)
		}
	}
	pid := fixture.LockPID(t, ctx, failed)
	var locks int
	if err := other.QueryRowContext(ctx, "SELECT count(*) FROM pg_locks WHERE pid=$1", pid).Scan(&locks); err != nil || locks != 0 {
		t.Fatalf("locks of the failed backend: %d, %v", locks, err)
	}
	stored(failed, kept)
	stored(other, kept)
	panicExec(t, ctx, failed, "DROP TABLE IF EXISTS panic_new", "ALTER TABLE panic_t DISABLE TRIGGER USER", "ALTER TABLE panic_t ADD b integer", "INSERT INTO panic_t VALUES(100)")
	panicExec(t, ctx, other, "ALTER TABLE panic_t ADD c integer", "INSERT INTO panic_t VALUES(101)")
	want := strings.TrimPrefix(kept+",100,101", ",")
	stored(failed, want)
	stored(other, want)
	if err := failed.Close(); err != nil {
		t.Fatal(err)
	}
}

func panicTrigger(kind string) []string {
	return []string{
		"CREATE FUNCTION panic_trigger() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN PERFORM panic_boom(NEW.a); RETURN NEW; END$$",
		"CREATE " + kind + " FOR EACH ROW EXECUTE FUNCTION panic_trigger()",
	}
}

func TestReferenceStatementPanic(t *testing.T) {
	const deferred = "CONSTRAINT TRIGGER panic_on AFTER INSERT ON panic_t DEFERRABLE INITIALLY DEFERRED"
	const insert = "INSERT INTO panic_t VALUES(1),(0)"
	statements := []struct {
		name  string
		setup []string
		query string
	}{
		{"expression_cte", nil, "WITH i AS (INSERT INTO panic_t VALUES(1) RETURNING a) SELECT panic_boom(a-1) FROM i"},
		{"expression_select", nil, "INSERT INTO panic_t SELECT panic_boom(2-g) FROM generate_series(1,2) g"},
		{"expression_table_as", nil, "CREATE TABLE panic_new AS SELECT panic_boom(2-g) x FROM generate_series(1,2) g"},
		{"expression_index", []string{"CREATE INDEX ON panic_t(panic_boom(a))"}, insert},
		{"trigger_before", panicTrigger("TRIGGER panic_on BEFORE INSERT ON panic_t"), insert},
		{"trigger_after", panicTrigger("TRIGGER panic_on AFTER INSERT ON panic_t"), insert},
		{"trigger_deferred", panicTrigger(deferred), insert},
	}
	contexts := []struct {
		name     string
		before   []string
		wrap     func(string) string
		prepared bool
		// recover ends the failed explicit transaction, if there is one.
		recover []string
		kept    string
	}{
		{name: "autocommit"},
		{name: "prepared", prepared: true},
		{name: "batch", wrap: func(q string) string { return "INSERT INTO panic_t VALUES(5); " + q + "; SELECT 1" }},
		{name: "transaction", before: []string{"BEGIN", "INSERT INTO panic_t VALUES(5)"}, recover: []string{"COMMIT"}},
		{name: "savepoint", before: []string{"BEGIN", "INSERT INTO panic_t VALUES(5)", "SAVEPOINT s"}, recover: []string{"ROLLBACK TO s", "COMMIT"}, kept: "5"},
	}
	for _, statement := range statements {
		for _, use := range contexts {
			query, before, ended := statement.query, use.before, use.recover
			if statement.name == "trigger_deferred" && before != nil {
				if use.name == "savepoint" {
					continue
				}
				// Only the end of the transaction runs the trigger.
				before, query, ended = append(slices.Clone(before), query), "COMMIT", nil
			}
			if use.wrap != nil {
				query = use.wrap(query)
			}
			t.Run(statement.name+"/"+use.name, func(t *testing.T) {
				panicScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, marker any) {
					c, other := panicSessions(t, p, b)
					panicExec(t, p.Ctx, c, statement.setup...)
					panicExec(t, p.Ctx, c, before...)
					call := func() error {
						_, err := c.ExecContext(p.Ctx, query)
						return err
					}
					if use.prepared {
						call = func() error { return panicPrepared(p.Ctx, c, query) }
					}
					panicFails(t, b, marker, call)
					if ended != nil {
						_, err := c.ExecContext(p.Ctx, "SELECT 1")
						fixture.State(t, err, "25P02")
						panicExec(t, p.Ctx, c, ended...)
					}
					panicAftermath(t, p.Ctx, c, other, use.kept)
				})
			})
		}
	}
}

// TestReferenceStatementPanicControl panics where a control statement, a cursor
// or a nested command finishes, or where a routine has changed session state.
func TestReferenceStatementPanicControl(t *testing.T) {
	deferred := panicTrigger("CONSTRAINT TRIGGER panic_on AFTER INSERT ON panic_t DEFERRABLE INITIALLY DEFERRED")
	begin := []string{"BEGIN", "INSERT INTO panic_t VALUES(1)"}
	const cursor = "CURSOR FOR SELECT panic_boom(2-g) x FROM generate_series(1,2) g"
	for _, test := range []struct {
		name          string
		setup, before []string
		query         string
		recover       []string
		kept          string
	}{
		{name: "prepare_transaction", setup: deferred, before: append(slices.Clone(begin), "INSERT INTO panic_t VALUES(0)"), query: "PREPARE TRANSACTION 'panic_gid'"},
		{name: "commit_chain", setup: deferred, before: append(slices.Clone(begin), "INSERT INTO panic_t VALUES(0)"), query: "COMMIT AND CHAIN"},
		{name: "procedure_commit", setup: append(slices.Clone(deferred), "CREATE PROCEDURE panic_p() LANGUAGE plpgsql AS $$BEGIN INSERT INTO panic_t VALUES(5); COMMIT; INSERT INTO panic_t VALUES(0); COMMIT; INSERT INTO panic_t VALUES(6); END$$"), query: "CALL panic_p()", kept: "5"},
		{name: "procedure_statement", setup: []string{"CREATE PROCEDURE panic_p() LANGUAGE plpgsql AS $$BEGIN INSERT INTO panic_t VALUES(5); COMMIT; INSERT INTO panic_t VALUES(6); PERFORM panic_boom(0); END$$"}, query: "CALL panic_p()", kept: "5"},
		{name: "set_constraints", setup: deferred, before: append(slices.Clone(begin), "INSERT INTO panic_t VALUES(0)"), query: "SET CONSTRAINTS ALL IMMEDIATE", recover: []string{"COMMIT"}},
		{name: "fetch", before: append(slices.Clone(begin), "DECLARE c "+cursor), query: "FETCH 2 FROM c", recover: []string{"COMMIT"}},
		{name: "event_trigger", setup: []string{
			"CREATE FUNCTION panic_event() RETURNS event_trigger LANGUAGE plpgsql AS $$BEGIN IF tg_tag='CREATE TABLE' THEN PERFORM panic_boom(0); END IF; END$$",
			"CREATE EVENT TRIGGER panic_event ON ddl_command_end EXECUTE FUNCTION panic_event()",
		}, before: begin, query: "CREATE TABLE panic_new(x integer)", recover: []string{"DROP EVENT TRIGGER panic_event"}},
		{name: "exception_block", setup: []string{"CREATE FUNCTION panic_f() RETURNS void LANGUAGE plpgsql AS $$BEGIN INSERT INTO panic_t VALUES(2); BEGIN INSERT INTO panic_t VALUES(3); PERFORM panic_boom(0); EXCEPTION WHEN no_data_found THEN NULL; END; END$$"}, before: begin, query: "SELECT panic_f()", recover: []string{"COMMIT"}},
		{name: "exception_savepoint", setup: []string{"CREATE FUNCTION panic_f() RETURNS void LANGUAGE plpgsql AS $$BEGIN INSERT INTO panic_t VALUES(2); BEGIN INSERT INTO panic_t VALUES(3); PERFORM panic_boom(0); EXCEPTION WHEN no_data_found THEN NULL; END; END$$"}, before: append(slices.Clone(begin), "SAVEPOINT s"), query: "SELECT panic_f()", recover: []string{"ROLLBACK TO s", "INSERT INTO panic_t VALUES(7)", "COMMIT"}, kept: "1,7"},
		{name: "definer_settings", setup: []string{
			"CREATE FUNCTION panic_f() RETURNS void LANGUAGE plpgsql SECURITY DEFINER SET work_mem='1MB' AS $$BEGIN SET LOCAL application_name='panic'; PERFORM panic_boom(0); END$$",
		}, before: append(slices.Clone(begin), "SAVEPOINT s"), query: "SELECT panic_f()", recover: []string{"ROLLBACK TO s", "COMMIT"}, kept: "1"},
	} {
		t.Run(test.name, func(t *testing.T) {
			panicScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, marker any) {
				c, other := panicSessions(t, p, b)
				panicExec(t, p.Ctx, c, test.setup...)
				session := func() (state [3]string) {
					t.Helper()
					if err := c.QueryRowContext(p.Ctx, "SELECT current_user, current_setting('work_mem'), current_setting('application_name')").Scan(&state[0], &state[1], &state[2]); err != nil {
						t.Fatal(err)
					}
					return state
				}
				before := session()
				panicExec(t, p.Ctx, c, test.before...)
				panicFails(t, b, marker, func() error {
					_, err := c.ExecContext(p.Ctx, test.query)
					return err
				})
				if test.recover != nil {
					_, err := c.ExecContext(p.Ctx, "SELECT 1")
					fixture.State(t, err, "25P02")
				}
				if test.name == "event_trigger" {
					panicExec(t, p.Ctx, c, "ROLLBACK")
				}
				panicExec(t, p.Ctx, c, test.recover...)
				if after := session(); after != before {
					t.Fatalf("session state %v, want %v", after, before)
				}
				var cursors, prepared int
				if err := c.QueryRowContext(p.Ctx, "SELECT (SELECT count(*) FROM pg_cursors), (SELECT count(*) FROM pg_prepared_xacts)").Scan(&cursors, &prepared); err != nil || cursors != 0 || prepared != 0 {
					t.Fatalf("cursors %d, prepared transactions %d, %v", cursors, prepared, err)
				}
				panicAftermath(t, p.Ctx, c, other, test.kept)
			})
		})
	}
}

// A statement that fails does not evaluate the WHEN of its AFTER STATEMENT
// triggers: it would panic in place of the statement.
func TestReferenceStatementPanicTriggerWhen(t *testing.T) {
	when := func(name, event, table string) string {
		return "CREATE TRIGGER " + name + " AFTER " + event + " ON " + table + " FOR EACH STATEMENT WHEN (panic_later()=1) EXECUTE FUNCTION panic_none()"
	}
	row := func(timing, table string) []string {
		return []string{
			"CREATE FUNCTION panic_row() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN PERFORM panic_boom(0); IF TG_OP='DELETE' THEN RETURN OLD; END IF; RETURN NEW; END$$",
			"CREATE TRIGGER panic_row " + timing + " ON " + table + " FOR EACH ROW EXECUTE FUNCTION panic_row()",
		}
	}
	both := []string{when("panic_insert", "INSERT", "panic_t"), when("panic_update", "UPDATE", "panic_t"), when("panic_delete", "DELETE", "panic_t")}
	for _, test := range []struct {
		name  string
		setup []string
		query string
	}{
		{"insert", both, "INSERT INTO panic_t SELECT panic_boom(3-g) FROM generate_series(2,3) g"},
		{"insert_conflict", append([]string{"CREATE UNIQUE INDEX ON panic_t(a)"}, both...), "INSERT INTO panic_t VALUES(2),(1) ON CONFLICT(a) DO UPDATE SET a=panic_boom(panic_t.a-1)"},
		{"update", both, "UPDATE panic_t SET a=panic_boom(a-1)"},
		{"delete", both, "DELETE FROM panic_t WHERE panic_boom(a-1)=0"},
		{"merge", both, "MERGE INTO panic_t USING generate_series(1,2) g ON a=g WHEN MATCHED THEN UPDATE SET a=panic_boom(a-1) WHEN NOT MATCHED THEN INSERT VALUES(g)"},
		{"merge_delete", both, "MERGE INTO panic_t USING generate_series(1,2) g ON a=g WHEN MATCHED AND panic_boom(a-1)=0 THEN DELETE"},
		{"view", append(row("INSTEAD OF INSERT", "panic_v"), when("panic_insert", "INSERT", "panic_v")), "INSERT INTO panic_v VALUES(2)"},
		{"refint_cascade", append(row("BEFORE DELETE", "panic_t"),
			"CREATE EXTENSION refint",
			"CREATE TRIGGER panic_ref AFTER DELETE ON panic_parent FOR EACH ROW EXECUTE FUNCTION check_foreign_key(1,'cascade','k','panic_t','a')",
			when("panic_delete", "DELETE", "panic_t"),
		), "DELETE FROM panic_parent"},
	} {
		for _, explicit := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/explicit=%t", test.name, explicit), func(t *testing.T) {
				panicScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, marker any) {
					c, other := panicSessions(t, p, b)
					panicExec(t, p.Ctx, c,
						"INSERT INTO panic_t VALUES(1)", "CREATE VIEW panic_v AS SELECT a FROM panic_t",
						"CREATE TABLE panic_parent(k integer PRIMARY KEY)", "INSERT INTO panic_parent VALUES(1)",
						"CREATE FUNCTION panic_later() RETURNS integer LANGUAGE plpgsql AS 'BEGIN RETURN panic_boom(-1); END'",
						"CREATE FUNCTION panic_none() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NULL; END'")
					panicExec(t, p.Ctx, c, test.setup...)
					if explicit {
						panicExec(t, p.Ctx, c, "BEGIN", "SAVEPOINT s")
					}
					panicFails(t, b, marker, func() error {
						_, err := c.ExecContext(p.Ctx, test.query)
						return err
					})
					if explicit {
						_, err := c.ExecContext(p.Ctx, "SELECT 1")
						fixture.State(t, err, "25P02")
						panicExec(t, p.Ctx, c, "ROLLBACK TO s", "COMMIT")
					}
					var parents int
					if err := other.QueryRowContext(p.Ctx, "SELECT count(*) FROM panic_parent").Scan(&parents); err != nil || parents != 1 {
						t.Fatalf("parent rows %d, %v", parents, err)
					}
					panicAftermath(t, p.Ctx, c, other, "1")
				})
			})
		}
	}
}

// A cursor that failed stays failed after ROLLBACK TO an earlier savepoint.
func TestReferenceStatementPanicCursor(t *testing.T) {
	panicScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, marker any) {
		c, other := panicSessions(t, p, b)
		for _, hold := range []string{"", "WITH HOLD "} {
			for _, motion := range []string{"FETCH 2 FROM c", "MOVE 2 FROM c"} {
				panicExec(t, p.Ctx, c, "BEGIN", "DECLARE c CURSOR "+hold+"FOR SELECT panic_boom(2-g) x FROM generate_series(1,3) g", "SAVEPOINT s", "INSERT INTO panic_t VALUES(1)")
				panicFails(t, b, marker, func() error {
					_, err := c.ExecContext(p.Ctx, motion)
					return err
				})
				panicExec(t, p.Ctx, c, "ROLLBACK TO s")
				_, err := c.ExecContext(p.Ctx, "FETCH c")
				fixture.AssertDiagnostic(t, err, &fixture.Diagnostic{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "55000", Message: `portal "c" cannot be run`})
				panicExec(t, p.Ctx, c, "ROLLBACK TO s", "CLOSE c", "COMMIT")
			}
		}
		panicAftermath(t, p.Ctx, c, other, "")
	})
}

// COPY returns its panic too, and stores nothing.
func TestReferenceStatementPanicCopy(t *testing.T) {
	panicScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, marker any) {
		for _, test := range []struct {
			name, query string
			setup       []string
		}{
			{"where", "COPY panic_t FROM STDIN WHERE panic_boom(a)=a", nil},
			{"trigger", "COPY panic_t FROM STDIN", panicTrigger("TRIGGER panic_on AFTER INSERT ON panic_t")},
			{"query", "COPY (SELECT panic_boom(2-g) FROM generate_series(1,2) g) TO STDOUT", nil},
		} {
			for _, explicit := range []bool{false, true} {
				_, other := panicSessions(t, p, b)
				c, err := fixture.CopyScenarioPool(t, p, b.PG, "", "").Conn(p.Ctx)
				if err != nil {
					t.Fatal(err)
				}
				panicExec(t, p.Ctx, c, test.setup...)
				if explicit {
					panicExec(t, p.Ctx, c, "BEGIN", "INSERT INTO panic_t VALUES(5)")
				}
				panicFails(t, b, marker, func() (err error) {
					if test.name == "query" {
						_, err = fixture.CopyTo(p.Ctx, c, b.PG, test.query, io.Discard)
					} else {
						_, err = fixture.CopyFrom(p.Ctx, c, b.PG, test.query, strings.NewReader("1\n0\n"))
					}
					return err
				})
				if explicit {
					_, err := c.ExecContext(p.Ctx, "SELECT 1")
					fixture.State(t, err, "25P02")
					panicExec(t, p.Ctx, c, "COMMIT")
				}
				panicAftermath(t, p.Ctx, c, other, "")
				panicExec(t, p.Ctx, other, "DROP TABLE panic_t", "DROP FUNCTION IF EXISTS panic_trigger", "DROP FUNCTION panic_boom")
				if err := other.Close(); err != nil {
					t.Fatal(err)
				}
			}
		}
	})
}

// A command that fails inside another command, or in COPY, queues or runs no more
// triggers: each would panic in place of the command.
func TestReferenceStatementPanicNested(t *testing.T) {
	const (
		tableAs = "CREATE TABLE panic_new AS SELECT panic_boom(2-g) x FROM generate_series(1,2) g"
		insert  = "INSERT INTO panic_t SELECT panic_boom(3-g) FROM generate_series(1,3) g"
		into    = "WITH i AS (INSERT INTO panic_t VALUES(1) RETURNING a) SELECT panic_boom(a-1) INTO v FROM i"
		row     = "CREATE TRIGGER panic_row AFTER INSERT ON panic_t FOR EACH ROW EXECUTE FUNCTION panic_row()"
		event   = "CREATE EVENT TRIGGER panic_event ON ddl_command_end WHEN TAG IN ('CREATE TABLE AS') EXECUTE FUNCTION panic_event()"
	)
	when := func(event, table string) string {
		return "CREATE TRIGGER panic_when AFTER " + event + " ON " + table + " FOR EACH STATEMENT WHEN (panic_later()=1) EXECUTE FUNCTION panic_row()"
	}
	routine := func(language, body string) string {
		if language == "plpgsql" {
			body = "DECLARE v integer; BEGIN " + body + "; END"
		}
		return "CREATE FUNCTION panic_f() RETURNS void LANGUAGE " + language + " AS $$" + body + "$$"
	}
	const call = "SELECT panic_f()"
	for _, test := range []struct {
		name  string
		setup []string
		query string
	}{
		{"copy_when", []string{when("INSERT", "panic_t")}, "COPY panic_t FROM STDIN WHERE panic_boom(a)=a"},
		{"event_top", []string{event}, tableAs},
		{"event_plpgsql", []string{event, routine("plpgsql", tableAs)}, call},
		{"event_execute", []string{event, routine("plpgsql", "EXECUTE '"+tableAs+"'")}, call},
		{"event_sql", []string{event, routine("sql", tableAs)}, call},
		{"row_plpgsql", []string{row, routine("plpgsql", insert)}, call},
		{"row_execute", []string{row, routine("plpgsql", "EXECUTE '"+insert+"'")}, call},
		{"row_into", []string{row, routine("plpgsql", into)}, call},
		{"row_sql", []string{row, routine("sql", insert)}, call},
		{"foreign_key_cascade", []string{
			"CREATE TABLE panic_parent(k integer PRIMARY KEY)", "INSERT INTO panic_parent VALUES(1),(2)",
			"CREATE TABLE panic_child(k integer REFERENCES panic_parent ON DELETE CASCADE)", "INSERT INTO panic_child VALUES(1),(2)",
			"CREATE FUNCTION panic_before() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN PERFORM panic_boom(0); RETURN OLD; END'",
			"CREATE TRIGGER panic_before BEFORE DELETE ON panic_child FOR EACH ROW EXECUTE FUNCTION panic_before()",
			when("DELETE", "panic_child"),
		}, "DELETE FROM panic_parent"},
	} {
		t.Run(test.name, func(t *testing.T) {
			panicScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, marker any) {
				_, other := panicSessions(t, p, b)
				c, err := fixture.CopyScenarioPool(t, p, b.PG, "", "").Conn(p.Ctx)
				if err != nil {
					t.Fatal(err)
				}
				panicExec(t, p.Ctx, c,
					"CREATE FUNCTION panic_later() RETURNS integer LANGUAGE plpgsql AS 'BEGIN RETURN panic_boom(-1); END'",
					"CREATE FUNCTION panic_row() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN PERFORM panic_boom(-1); RETURN NULL; END'",
					"CREATE FUNCTION panic_event() RETURNS event_trigger LANGUAGE plpgsql AS 'BEGIN PERFORM panic_boom(-1); END'")
				panicExec(t, p.Ctx, c, test.setup...)
				panicFails(t, b, marker, func() error {
					if test.name == "copy_when" {
						_, err := fixture.CopyFrom(p.Ctx, c, b.PG, test.query, strings.NewReader("1\n0\n"))
						return err
					}
					_, err := c.ExecContext(p.Ctx, test.query)
					return err
				})
				if test.name == "foreign_key_cascade" {
					var rows int
					if err := other.QueryRowContext(p.Ctx, "SELECT (SELECT count(*) FROM panic_parent)+(SELECT count(*) FROM panic_child)").Scan(&rows); err != nil || rows != 4 {
						t.Fatalf("parent and child rows %d, %v", rows, err)
					}
				}
				panicAftermath(t, p.Ctx, c, other, "")
			})
		})
	}
}

// The function statistics count a call when it returns, not when it fails.
func TestReferenceStatementPanicFunctionStatistics(t *testing.T) {
	routine := func(language, body string) []string {
		return []string{"CREATE FUNCTION panic_f(v integer) RETURNS integer LANGUAGE " + language + " AS $$" + body + "$$"}
	}
	for _, test := range []struct {
		name         string
		setup        []string
		failed, good string
		function     string
		kept         string
	}{
		{"plpgsql", routine("plpgsql", "BEGIN RETURN panic_boom(v); END"), "SELECT panic_f(0)", "SELECT panic_f(1)", "panic_f", ""},
		{"sql", routine("sql", "SELECT 1; SELECT panic_boom(v)"), "SELECT panic_f(0)", "SELECT panic_f(1)", "panic_f", ""},
		{"trigger", panicTrigger("TRIGGER panic_on BEFORE INSERT ON panic_t"), "INSERT INTO panic_t VALUES(0)", "INSERT INTO panic_t VALUES(1)", "panic_trigger", "1"},
		{"native_trigger", []string{
			"CREATE EXTENSION refint",
			"CREATE TABLE panic_parent(k integer PRIMARY KEY)", "INSERT INTO panic_parent VALUES(0),(1)", "INSERT INTO panic_t VALUES(0),(1)",
			"CREATE FUNCTION panic_before() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN PERFORM panic_boom(OLD.a); RETURN OLD; END'",
			"CREATE TRIGGER panic_before BEFORE DELETE ON panic_t FOR EACH ROW EXECUTE FUNCTION panic_before()",
			"CREATE TRIGGER panic_ref AFTER DELETE ON panic_parent FOR EACH ROW EXECUTE FUNCTION check_foreign_key(1,'cascade','k','panic_t','a')",
		}, "DELETE FROM panic_parent WHERE k=0", "DELETE FROM panic_parent WHERE k=1", "check_foreign_key", "0"},
	} {
		t.Run(test.name, func(t *testing.T) {
			panicScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, marker any) {
				c, other := panicSessions(t, p, b)
				panicExec(t, p.Ctx, c, test.setup...)
				panicExec(t, p.Ctx, c, "SET track_functions='all'")
				calls := func(want int) {
					t.Helper()
					panicExec(t, p.Ctx, c, "SELECT pg_stat_force_next_flush()")
					var got int
					if err := c.QueryRowContext(p.Ctx, "SELECT coalesce(sum(calls),0) FROM pg_stat_user_functions WHERE funcname=$1", test.function).Scan(&got); err != nil || got != want {
						t.Errorf("calls %d, want %d, %v", got, want, err)
					}
				}
				panicFails(t, b, marker, func() error {
					_, err := c.ExecContext(p.Ctx, test.failed)
					return err
				})
				calls(0)
				panicExec(t, p.Ctx, c, test.good)
				calls(1)
				panicAftermath(t, p.Ctx, c, other, test.kept)
			})
		})
	}
}

// panicSessions returns two sessions on a database with panic_t and panic_boom.
func panicSessions(t *testing.T, p *fixture.Pair, b fixture.Backend) (c, other *sql.Conn) {
	t.Helper()
	open := func() *sql.Conn {
		c, err := b.DB.Conn(p.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	c, other = open(), open()
	boom := "CREATE FUNCTION panic_boom(v integer) RETURNS integer IMMUTABLE LANGUAGE go_panic AS 'boom'"
	if b.PG {
		boom = "CREATE FUNCTION panic_boom(v integer) RETURNS integer IMMUTABLE LANGUAGE plpgsql AS $$BEGIN IF v=0 THEN RETURN 1/v; ELSIF v=-1 THEN RAISE SQLSTATE '22003'; END IF; RETURN v; END$$"
	}
	panicExec(t, p.Ctx, c, "CREATE TABLE panic_t(a integer)", boom)
	return c, other
}
