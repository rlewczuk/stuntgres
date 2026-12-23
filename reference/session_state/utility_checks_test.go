package reference_test

import (
	"database/sql"
	"strconv"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

// utilityCheck is one backend's actor session and a second session that observes it.
type utilityCheck struct {
	t     *testing.T
	p     *fixture.Pair
	actor *sql.Conn
	peer  *sql.Conn
}

func utilityChecks(t *testing.T, databases, roles []string, body func(*testing.T, *utilityCheck)) {
	t.Helper()
	// Cleanups run in reverse order: the schema, then databases, then roles.
	fixture.RoleReferenceCleanup(t, roles)
	fixture.DatabaseReferenceCleanup(t, &databases)
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			u := &utilityCheck{t: t, p: p}
			for _, target := range []**sql.Conn{&u.actor, &u.peer} {
				conn, err := b.DB.Conn(p.Ctx)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { conn.Close() })
				*target = conn
			}
			body(t, u)
		})
	}
}

func (u *utilityCheck) exec(queries ...string) {
	u.t.Helper()
	for _, q := range queries {
		if _, err := u.actor.ExecContext(u.p.Ctx, q); err != nil {
			u.t.Fatalf("%s: %v", q, err)
		}
	}
}

// outcome is "" for success, else "SQLSTATE message", with the error Context.
func (u *utilityCheck) outcome(q string) (string, string) {
	u.t.Helper()
	_, err := u.actor.ExecContext(u.p.Ctx, q)
	if err == nil {
		return "", ""
	}
	d := fixture.ExtractDiagnostic(u.t, err)
	return d.Code + " " + d.Message, d.Context
}

func (u *utilityCheck) want(q, want string) {
	u.t.Helper()
	if got, _ := u.outcome(q); got != want {
		u.t.Errorf("%s: got %q want %q", q, got, want)
	}
}

func (u *utilityCheck) count(q string) int64 {
	u.t.Helper()
	var n int64
	if err := u.peer.QueryRowContext(u.p.Ctx, q).Scan(&n); err != nil {
		u.t.Fatalf("%s: %v", q, err)
	}
	return n
}

func utilityBlocked(command string) string {
	return "25001 " + command + " cannot run inside a transaction block"
}

func utilityNested(command string) string {
	return "25001 " + command + " cannot be executed from a function"
}

func utilityReadOnly(tag string) string {
	return "25006 cannot execute " + tag + " in a read-only transaction"
}

func utilityDO(body string) string { return "DO $do$BEGIN " + body + "; END$do$" }

const (
	utilityDatabaseCount = "SELECT count(*) FROM pg_database WHERE datname='uc_db'"
	utilityRoleCount     = "SELECT count(*) FROM pg_roles WHERE rolname='uc_new'"
)

func TestReferenceUtilityChecksSpecTable(t *testing.T) {
	utilityChecks(t, []string{"uc_db", "uc_made"}, []string{"uc_new"}, func(t *testing.T, u *utilityCheck) {
		u.exec("CREATE DATABASE uc_db", "BEGIN")
		u.want(utilityDO("DROP DATABASE uc_db"), utilityBlocked("DROP DATABASE"))
		u.exec("ROLLBACK", "BEGIN READ ONLY")
		u.want(utilityDO("CREATE ROLE uc_new"), utilityReadOnly("CREATE ROLE"))
		u.exec("ROLLBACK")
		u.want(utilityDO("CREATE DATABASE uc_made; RAISE division_by_zero"), utilityNested("CREATE DATABASE"))
		u.want(utilityDO("DROP DATABASE uc_db; RAISE division_by_zero"), utilityNested("DROP DATABASE"))
		// DO takes a snapshot, so its body cannot lift read-only mode.
		const late = "25001 transaction read-write mode must be set before any query"
		lift := "SET TRANSACTION READ WRITE; CREATE ROLE uc_new"
		u.exec("SET default_transaction_read_only = on")
		u.want(utilityDO(lift), late)
		u.want(utilityDO("COMMIT; "+strings.ReplaceAll(utilityDO(lift), "$do$", "$in$")), late)
		u.exec("RESET default_transaction_read_only", "BEGIN READ ONLY", utilityDO("NULL"))
		u.want("SET TRANSACTION READ WRITE", late)
		u.exec("ROLLBACK")
		for q, want := range map[string]int64{
			utilityDatabaseCount: 1, utilityRoleCount: 0, "SELECT count(*) FROM pg_database WHERE datname='uc_made'": 0,
		} {
			if got := u.count(q); got != want {
				t.Errorf("%s: got %d want %d", q, got, want)
			}
		}
		u.exec("SELECT 1")
	})
}

type utilityCommand struct {
	sql, block, readOnly string
	// state counts rows: initial before the command, applied after it.
	state            string
	initial, applied int64
	restore          string
}

var utilityRouteCommands = []utilityCommand{
	{"DROP DATABASE uc_db", "DROP DATABASE", "DROP DATABASE", utilityDatabaseCount, 1, 0, "CREATE DATABASE uc_db"},
	{"VACUUM uc_t", "VACUUM", "", "SELECT count(*) FROM uc_t", 1, 1, ""},
	{"CREATE INDEX CONCURRENTLY uc_cic ON uc_t (v)", "CREATE INDEX CONCURRENTLY", "CREATE INDEX",
		"SELECT count(*) FROM pg_class WHERE relname='uc_cic'", 0, 1, "DROP INDEX uc_cic"},
	{"CREATE ROLE uc_new", "", "CREATE ROLE", utilityRoleCount, 0, 1, "DROP ROLE uc_new"},
	{"TRUNCATE uc_t", "", "TRUNCATE TABLE", "SELECT count(*) FROM uc_t", 1, 0, "INSERT INTO uc_t VALUES (1)"},
}

type utilityRoute struct {
	name, invoke string // CMD in invoke stands for the command
}

var utilityRoutes = []utilityRoute{
	{"top", "CMD"},
	{"batch_first", "CMD; SELECT 1"},
	{"batch_last", "SELECT 1; CMD"},
	{"do", "DO $do$BEGIN CMD; END$do$"},
	{"nested_do", "DO $do$BEGIN DO $in$BEGIN CMD; END$in$; END$do$"},
	{"execute", "DO $do$BEGIN EXECUTE $q$CMD$q$; END$do$"},
	{"pl_function", "SELECT uc_plf()"},
	{"sql_function", "SELECT uc_sqlf()"},
	{"pl_procedure", "CALL uc_plp()"},
	{"sql_procedure", "CALL uc_sqlp()"},
	{"after_commit", "CALL uc_cp()"},
	{"row_trigger", "INSERT INTO uc_tr VALUES (1)"},
	{"deferred_trigger", "INSERT INTO uc_def VALUES (1)"},
	{"event_trigger", "CREATE TABLE uc_evt (v int)"},
	{"xpath_table", "SELECT * FROM xpath_table('k','d','uc_doc','/a','true; CMD; SELECT 1, ''<a/>''') AS x(id int, a text)"},
}

var utilityModes = []string{"autocommit", "block", "exception", "read_only"}

// want follows PostgreSQL: 25006 first, then 25001, whose text depends on
// whether a transaction block or only a function surrounds the command.
func (c utilityCommand) want(route, mode string) string {
	switch {
	case mode == "read_only" && route == "event_trigger":
		// No command that fires event triggers can run in a read-only transaction.
		return utilityReadOnly("CREATE TABLE")
	case route == "after_commit" && mode != "autocommit":
		return "2D000 invalid transaction termination"
	case mode == "read_only" && c.readOnly != "":
		return utilityReadOnly(c.readOnly)
	case c.block == "" || route == "top" && mode == "autocommit":
		return ""
	// A deferred trigger fires after the block with EXCEPTION has ended.
	case mode != "autocommit" && !(route == "deferred_trigger" && mode == "exception") || strings.HasPrefix(route, "batch_"):
		return utilityBlocked(c.block)
	}
	return utilityNested(c.block)
}

func utilityContext(route, command string) string {
	switch route {
	case "do":
		return "SQL statement \"" + command + "\"\nPL/pgSQL function inline_code_block line 1 at SQL statement"
	case "execute":
		return "SQL statement \"" + command + "\"\nPL/pgSQL function inline_code_block line 1 at EXECUTE"
	case "sql_function":
		return "SQL function \"uc_sqlf\" statement 1"
	}
	return ""
}

func (u *utilityCheck) routeObjects(command string) {
	body := " AS $f$BEGIN " + command + "; END$f$"
	raw := " AS $f$" + command + "$f$"
	u.exec("CREATE OR REPLACE FUNCTION uc_plf() RETURNS void LANGUAGE plpgsql"+body,
		"CREATE OR REPLACE FUNCTION uc_sqlf() RETURNS void LANGUAGE sql"+raw,
		"CREATE OR REPLACE PROCEDURE uc_plp() LANGUAGE plpgsql"+body,
		"CREATE OR REPLACE PROCEDURE uc_sqlp() LANGUAGE sql"+raw,
		"CREATE OR REPLACE PROCEDURE uc_cp() LANGUAGE plpgsql AS $f$BEGIN COMMIT; "+command+"; END$f$",
		"CREATE OR REPLACE FUNCTION uc_trf() RETURNS trigger LANGUAGE plpgsql AS $f$BEGIN "+command+"; RETURN NEW; END$f$",
		"CREATE OR REPLACE FUNCTION uc_etf() RETURNS event_trigger LANGUAGE plpgsql"+body)
}

func TestReferenceUtilityChecksRoutes(t *testing.T) {
	utilityChecks(t, []string{"uc_db"}, []string{"uc_new"}, func(t *testing.T, u *utilityCheck) {
		u.exec("CREATE DATABASE uc_db", "CREATE EXTENSION xml2",
			"CREATE TABLE uc_t (v int)", "INSERT INTO uc_t VALUES (1)",
			"CREATE TABLE uc_doc (k int, d text)", "INSERT INTO uc_doc VALUES (1, '<a/>')",
			// A read-only transaction can write temporary tables, so it reaches their triggers.
			"CREATE TEMP TABLE uc_tr (v int)", "CREATE TEMP TABLE uc_def (v int)")
		u.routeObjects("SELECT 1")
		u.exec("CREATE TRIGGER uc_trg BEFORE INSERT ON uc_tr FOR EACH ROW EXECUTE FUNCTION uc_trf()",
			"CREATE CONSTRAINT TRIGGER uc_dtrg AFTER INSERT ON uc_def DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION uc_trf()",
			"CREATE EVENT TRIGGER uc_et ON ddl_command_start WHEN TAG IN ('CREATE TABLE') EXECUTE FUNCTION uc_etf()")
		for _, c := range utilityRouteCommands {
			u.routeObjects(c.sql)
			for _, route := range utilityRoutes {
				for _, mode := range utilityModes {
					if mode == "exception" && (route.name == "top" || strings.HasPrefix(route.name, "batch_")) {
						continue
					}
					u.route(c, route, mode)
				}
			}
		}
	})
}

func (u *utilityCheck) route(c utilityCommand, route utilityRoute, mode string) {
	u.t.Helper()
	// A role change in a deferred trigger that fires at a commit is still a
	// publication conflict: GRIND/DEFERRED-TRIGGER-ROLE-CHANGE.
	if c.sql == "CREATE ROLE uc_new" && route.name == "deferred_trigger" && mode != "read_only" {
		return
	}
	label := c.sql + " " + route.name + " " + mode
	invoke := strings.ReplaceAll(route.invoke, "CMD", c.sql)
	block := mode == "block" || mode == "read_only"
	switch mode {
	case "block":
		u.exec("BEGIN")
	case "read_only":
		u.exec("BEGIN READ ONLY")
	case "exception":
		invoke = "DO $exc$BEGIN EXECUTE $inv$" + invoke + "$inv$; EXCEPTION WHEN division_by_zero THEN NULL; END$exc$"
	}
	got, context := u.outcome(invoke)
	// A deferred trigger fires at the end of the block.
	commits := route.name == "deferred_trigger" && block
	if commits && got == "" {
		got, context = u.outcome("COMMIT")
	}
	if block {
		u.exec("ROLLBACK")
	}
	want := c.want(route.name, mode)
	if got != want {
		u.t.Errorf("%s: got %q want %q", label, got, want)
	}
	if expected := utilityContext(route.name, c.sql); expected != "" && mode != "exception" &&
		(strings.HasPrefix(want, "25001") || strings.HasPrefix(want, "25006")) && got == want && context != expected {
		u.t.Errorf("%s: context %q want %q", label, context, expected)
	}
	state := c.initial
	if want == "" && (!block || commits) {
		state = c.applied
	}
	n := u.count(c.state)
	if n != state {
		u.t.Errorf("%s: state %d want %d", label, n, state)
	}
	if n != c.initial {
		u.exec(c.restore)
	}
	if route.name == "event_trigger" {
		u.exec("DROP TABLE IF EXISTS uc_evt")
	}
}

func TestReferenceUtilityChecksPrecedence(t *testing.T) {
	utilityChecks(t, []string{"uc_db"}, []string{"uc_new"}, func(t *testing.T, u *utilityCheck) {
		u.exec("CREATE DATABASE uc_db", "CREATE TABLE uc_t (v int)",
			"CREATE FUNCTION uc_stable() RETURNS void STABLE LANGUAGE plpgsql AS 'BEGIN DROP DATABASE uc_db; END'")
		for _, tc := range []struct{ begin, sql, want string }{
			{"BEGIN READ ONLY", "TRUNCATE uc_missing", utilityReadOnly("TRUNCATE TABLE")},
			{"BEGIN READ ONLY", utilityDO("TRUNCATE uc_missing"), utilityReadOnly("TRUNCATE TABLE")},
			{"BEGIN READ ONLY", utilityDO("DROP ROLE uc_missing"), utilityReadOnly("DROP ROLE")},
			{"BEGIN READ ONLY", utilityDO("ALTER DATABASE uc_db CONNECTION LIMIT 1 CONNECTION LIMIT 2"), utilityReadOnly("ALTER DATABASE")},
			{"BEGIN READ ONLY", utilityDO("DROP DATABASE uc_missing"), utilityReadOnly("DROP DATABASE")},
			{"BEGIN", utilityDO("DROP DATABASE uc_missing"), utilityBlocked("DROP DATABASE")},
			{"BEGIN", utilityDO("VACUUM uc_missing"), utilityBlocked("VACUUM")},
			{"BEGIN", utilityDO("REINDEX TABLE CONCURRENTLY uc_missing"), utilityBlocked("REINDEX CONCURRENTLY")},
			{"BEGIN", utilityDO("DROP INDEX CONCURRENTLY uc_missing"), utilityBlocked("DROP INDEX CONCURRENTLY")},
			{"BEGIN", utilityDO("VACUUM (bogus) uc_t"), "42601 unrecognized VACUUM option \"bogus\""},
			{"BEGIN", utilityDO("ALTER DATABASE uc_db TABLESPACE pg_default CONNECTION LIMIT 1"),
				"0A000 option \"tablespace\" cannot be specified with other options"},
			{"BEGIN READ ONLY", "SELECT uc_stable()", "0A000 DROP DATABASE is not allowed in a non-volatile function"},
		} {
			u.exec(tc.begin)
			u.want(tc.sql, tc.want)
			u.exec("ROLLBACK")
		}
		u.precedenceRoutes()
		u.exec(utilityDO("BEGIN DROP DATABASE uc_db; EXCEPTION WHEN active_sql_transaction THEN INSERT INTO uc_t VALUES (7); END"))
		if n := u.count("SELECT count(*) FROM uc_t WHERE v=7"); n != 1 {
			t.Errorf("handler rows %d", n)
		}
		// RETURN QUERY EXECUTE refuses a command without rows before it runs it.
		for i, tc := range []struct{ command, tag string }{{"CREATE ROLE uc_new", "CREATE ROLE"}, {"INSERT INTO uc_t VALUES (9)", "INSERT"}} {
			name := "uc_rq" + strconv.Itoa(i)
			u.exec("CREATE FUNCTION " + name + "() RETURNS SETOF int LANGUAGE plpgsql AS $f$BEGIN RETURN QUERY EXECUTE '" + tc.command + "'; END$f$")
			for _, begin := range []string{"BEGIN", "BEGIN READ ONLY"} {
				u.exec(begin)
				u.want("SELECT "+name+"()", "42601 "+tc.tag+" query does not return tuples")
				u.exec("ROLLBACK")
			}
			u.want("SELECT "+name+"()", "42601 "+tc.tag+" query does not return tuples")
		}
		if n := u.count(utilityRoleCount) + u.count("SELECT count(*) FROM uc_t WHERE v=9") + 1 - u.count(utilityDatabaseCount); n != 0 {
			t.Errorf("refused commands left %d changes", n)
		}
	})
}

// precedenceRoutes shows for each nested route that a command is checked once,
// before name lookup and before event triggers.
func (u *utilityCheck) precedenceRoutes() {
	u.t.Helper()
	u.exec("CREATE EXTENSION xml2", "CREATE TABLE uc_doc (k int, d text)", "INSERT INTO uc_doc VALUES (1, '<a/>')",
		"CREATE TABLE uc_parent (v int) PARTITION BY RANGE (v)")
	event := func(body string) string {
		return "CREATE OR REPLACE FUNCTION uc_fire() RETURNS event_trigger LANGUAGE plpgsql AS $f$BEGIN " + body + "; END$f$"
	}
	u.exec(event("RAISE 'fired'"), "CREATE EVENT TRIGGER uc_fire ON ddl_command_start WHEN TAG IN ('CREATE TABLE') EXECUTE FUNCTION uc_fire()")
	defer u.exec("DROP EVENT TRIGGER uc_fire")
	each := func(command string, run func(invoke string)) {
		for _, route := range utilityRoutes {
			switch route.name {
			case "sql_function":
				u.exec("CREATE OR REPLACE FUNCTION uc_sqlf() RETURNS void LANGUAGE sql AS $f$" + command + "$f$")
			case "top", "do", "execute", "xpath_table":
			default:
				continue
			}
			run(strings.ReplaceAll(route.invoke, "CMD", command))
		}
	}
	for _, tc := range []struct{ begin, command, want string }{
		{"BEGIN READ ONLY", "TRUNCATE uc_missing", utilityReadOnly("TRUNCATE TABLE")},
		{"BEGIN", "CREATE INDEX CONCURRENTLY ON uc_missing (v)", utilityBlocked("CREATE INDEX CONCURRENTLY")},
		// The trigger would raise its own error.
		{"BEGIN READ ONLY", "CREATE TABLE uc_made (v int)", utilityReadOnly("CREATE TABLE")},
	} {
		each(tc.command, func(invoke string) {
			u.exec(tc.begin)
			u.want(invoke, tc.want)
			u.exec("ROLLBACK")
		})
	}
	// A command that was admitted stays so when its event trigger makes the
	// transaction read-only.
	u.exec(event("PERFORM set_config('transaction_read_only', 'on', true)"))
	for _, command := range []string{"CREATE TABLE uc_made (v int)", "CREATE TABLE uc_made PARTITION OF uc_parent DEFAULT"} {
		each(command, func(invoke string) {
			u.want(invoke, "")
			if n := u.count("SELECT count(*) FROM pg_class WHERE relname='uc_made'"); n != 1 {
				u.t.Errorf("%s: %d tables", invoke, n)
			}
			u.exec("DROP TABLE IF EXISTS uc_made")
		})
	}
}

func TestReferenceUtilityChecksPermissions(t *testing.T) {
	utilityChecks(t, []string{"uc_db", "uc_renamed"}, []string{"uc_low", "uc_new"}, func(t *testing.T, u *utilityCheck) {
		u.exec("CREATE DATABASE uc_db", "CREATE ROLE uc_low", "CREATE TABLE uc_t (v int)", "INSERT INTO uc_t VALUES (1)",
			"GRANT USAGE, CREATE ON SCHEMA public TO uc_low")
		for _, tc := range []struct{ command, denied, undo string }{
			{"CREATE ROLE uc_new", "42501 permission denied to create role", "DROP ROLE uc_new"},
			{"ALTER DATABASE uc_db RENAME TO uc_renamed", "42501 must be owner of database uc_db", "ALTER DATABASE uc_renamed RENAME TO uc_db"},
			{"TRUNCATE uc_t", "42501 permission denied for table uc_t", "INSERT INTO uc_t VALUES (1)"},
		} {
			body := " LANGUAGE sql AS $f$" + tc.command + "$f$"
			u.exec("CREATE OR REPLACE FUNCTION uc_invoker() RETURNS void"+body,
				"DROP FUNCTION IF EXISTS uc_high()", "DROP FUNCTION IF EXISTS uc_low_definer()",
				"CREATE FUNCTION uc_high() RETURNS void SECURITY DEFINER"+body,
				"SET ROLE uc_low",
				"CREATE FUNCTION uc_low_definer() RETURNS void SECURITY DEFINER"+body)
			u.want(tc.command, tc.denied)
			u.want(utilityDO(tc.command), tc.denied)
			u.want("SELECT uc_invoker()", tc.denied)
			u.exec("RESET ROLE")
			u.want("SELECT uc_low_definer()", tc.denied)
			u.exec("SET ROLE uc_low")
			u.want("SELECT uc_high()", "")
			u.exec("RESET ROLE", tc.undo)
		}
	})
}
