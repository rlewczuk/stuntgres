package reference_test

import (
	"context"
	"database/sql"
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/lib/pq"
	"stuntgres"
	"stuntgres/reference/fixture"
)

const (
	dbeDefault     = "SELECT dbc_ext.dblink_exec($1::text) AS value"
	dbeDefaultFlag = "SELECT dbc_ext.dblink_exec($1::text,$2::boolean) AS value"
	dbeNamed       = "SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value"
	dbeNamedFlag   = "SELECT dbc_ext.dblink_exec($1::text,$2::text,$3::boolean) AS value"
	dbeUnnamed     = "while executing command on unnamed dblink connection"
	dbeCreateTable = "CREATE TABLE public.dbe_endpoint (id integer PRIMARY KEY, value text)"
	dbeInsertFirst = "INSERT INTO dbe_endpoint VALUES (1,'endpoint')"
)

var dbeTupleError = fixture.Diagnostic{Code: "2F003", Message: "statement returning results not allowed"}

func dbeNamedContext(name string) string {
	return `while executing command on dblink connection named "` + name + `"`
}

func dbeDuplicate(id int, context string) fixture.Diagnostic {
	return fixture.Diagnostic{
		Code: "23505", Message: `duplicate key value violates unique constraint "dbe_endpoint_pkey"`,
		Detail: fmt.Sprintf("Key (id)=(%d) already exists.", id), Context: context,
	}
}

func dbeNotices(s *connectionScenario, before int, want ...fixture.Diagnostic) {
	s.t.Helper()
	if got := (*s.notices)[before:]; !slices.Equal(got, want) {
		s.t.Fatalf("command notices got %#v want %#v", got, want)
	}
}

func dbeStatus(s *connectionScenario, q, status string, args ...any) {
	s.t.Helper()
	before := len(*s.notices)
	s.run(connectionText(q, status, args...))
	dbeNotices(s, before)
}

func dbeError(s *connectionScenario, q string, want fixture.Diagnostic, args ...any) {
	s.t.Helper()
	before := len(*s.notices)
	step := fixture.ImplicitError(q, want, args...)
	step.SelectRows, step.ErrorStage = true, "execute"
	s.run(step)
	dbeNotices(s, before)
}

func dbeNotice(s *connectionScenario, q string, want fixture.Diagnostic, args ...any) {
	s.t.Helper()
	before := len(*s.notices)
	s.run(connectionText(q, "ERROR", args...))
	want.Severity, want.SeverityUnlocalized = "NOTICE", "NOTICE"
	dbeNotices(s, before, want)
}

func dbeEndpointTable(s *connectionScenario) {
	s.t.Helper()
	// Run after the caller's pool closes, including when a leaf fails mid-transaction.
	s.t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), fixture.Liveness)
		defer cancel()
		if _, err := fixture.Admin.ExecContext(ctx, "DROP TABLE IF EXISTS public.dbe_ctas, public.dbe_endpoint"); err != nil {
			s.t.Error("endpoint table cleanup", err)
		}
	})
	dbeStatus(s, dbeDefault, "CREATE TABLE", dbeCreateTable)
	dbeEndpointRows(s)
}

type dbeRow struct {
	id    int
	value string
}

func dbeEndpointRows(s *connectionScenario, want ...dbeRow) {
	s.t.Helper()
	rows, err := fixture.Admin.QueryContext(s.p.Ctx, "SELECT id,value FROM public.dbe_endpoint ORDER BY id")
	if err != nil {
		s.t.Fatal(err)
	}
	defer rows.Close()
	var got []dbeRow
	for rows.Next() {
		var row dbeRow
		if err := rows.Scan(&row.id, &row.value); err != nil {
			s.t.Fatal(err)
		}
		got = append(got, row)
	}
	if err := rows.Err(); err != nil {
		s.t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		s.t.Fatalf("committed endpoint rows got %v want %v", got, want)
	}
}

func dbeEndpointCount(s *connectionScenario, id, want int) {
	s.t.Helper()
	var got int
	if err := fixture.Admin.QueryRowContext(s.p.Ctx, "SELECT count(*) FROM public.dbe_endpoint WHERE id=$1", id).Scan(&got); err != nil || got != want {
		s.t.Fatalf("committed rows for id %d got %d, err %v; want %d", id, got, err, want)
	}
}

func dbeCallerRollback(s *connectionScenario) {
	s.t.Helper()
	s.exec("CREATE TEMP TABLE dbe_endpoint (id integer PRIMARY KEY, value text)")
	fixture.RunStep(s.t, s.p.Ctx, s.c, s.b.Recorder, fixture.Exec("INSERT INTO dbe_endpoint VALUES (900,'caller')", 1))
	dbeEndpointTable(s)
	local := func(rows ...[]any) {
		s.run(fixture.Select("SELECT id,value FROM dbe_endpoint ORDER BY id", []string{"id", "value"}, []string{"INT4", "TEXT"}, rows))
	}
	s.exec("BEGIN")
	fixture.RunStep(s.t, s.p.Ctx, s.c, s.b.Recorder, fixture.Exec("INSERT INTO dbe_endpoint VALUES (901,'local rollback')", 1))
	dbeStatus(s, dbeDefault, "INSERT 0 1", dbeInsertFirst)
	local([]any{int64(900), "caller"}, []any{int64(901), "local rollback"})
	dbeEndpointRows(s, dbeRow{1, "endpoint"})
	s.exec("ROLLBACK")
	local([]any{int64(900), "caller"})
	dbeEndpointRows(s, dbeRow{1, "endpoint"})
}

func dbeRemoteRollback(s *connectionScenario, name string) {
	s.t.Helper()
	s.exec("BEGIN")
	dbeStatus(s, dbeNamed, "BEGIN", name, "BEGIN")
	dbeStatus(s, dbeNamed, "INSERT 0 1", name, "INSERT INTO dbe_endpoint VALUES (4,'remote rollback')")
	dbeEndpointCount(s, 4, 0)
	s.exec("ROLLBACK")
	dbeStatus(s, dbeDefault, "UPDATE 1", "UPDATE dbe_endpoint SET value=value WHERE id=1")
	// The caller's rollback and a command on the default handle did not end the named transaction.
	dbeStatus(s, dbeNamed, "UPDATE 1", name, "UPDATE dbe_endpoint SET value='still pending' WHERE id=4")
	dbeStatus(s, dbeNamed, "ROLLBACK", name, "ROLLBACK")
	dbeEndpointCount(s, 4, 0)
}

func dbeApplication() string {
	return fmt.Sprintf("dbe_exec_%d", connectionSequence.Add(1))
}

func dbeApplicationGone(s *connectionScenario, app string) {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(s.p.Ctx, fixture.Liveness)
	defer cancel()
	for {
		var live bool
		if err := fixture.Admin.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE application_name=$1)", app).Scan(&live); err != nil {
			s.t.Fatal("waiting for one-shot connection to close", app, err)
		}
		if !live {
			return
		}
		runtime.Gosched()
	}
}

func dbeOneShotInsert(s *connectionScenario, selector, app string, id int) {
	s.t.Helper()
	command := fmt.Sprintf("INSERT INTO dbe_endpoint VALUES (%d,current_setting('application_name'))", id)
	dbeStatus(s, dbeNamed, "INSERT 0 1", selector, command)
	var got string
	if err := fixture.Admin.QueryRowContext(s.p.Ctx, "SELECT value FROM public.dbe_endpoint WHERE id=$1", id).Scan(&got); err != nil || got != app {
		s.t.Fatalf("one-shot row for id %d got app %q, err %v; want %q", id, got, err, app)
	}
	dbeApplicationGone(s, app)
}

func TestReferenceDblinkExecEffects(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		defaultApp, defaultPID := s.open(nil)
		const name = "port=0"
		namedApp, namedPID := s.open(new(name))
		if namedPID == defaultPID {
			s.t.Fatal("named and default handles share a physical session")
		}
		dbeCallerRollback(s)
		dbeStatus(s, dbeDefaultFlag, "INSERT 0 2", "INSERT INTO dbe_endpoint VALUES (2,'before update'),(3,'delete me')", true)
		// Two unknown string literals choose (text,text), and the published name beats conninfo parsing.
		dbeStatus(s, "SELECT dbc_ext.dblink_exec('port=0','UPDATE dbe_endpoint SET value = ''changed'' WHERE id=2') AS value", "UPDATE 1")
		dbeStatus(s, dbeNamedFlag, "UPDATE 0", name, "UPDATE dbe_endpoint SET value='not inserted' WHERE id=99", false)
		dbeStatus(s, dbeNamedFlag, "DELETE 1", name, "DELETE FROM dbe_endpoint WHERE id=3", true)
		dbeEndpointRows(s, dbeRow{1, "endpoint"}, dbeRow{2, "changed"})
		dbeRemoteRollback(s, name)
		dbeStatus(s, dbeNamed, "BEGIN", name, "BEGIN")
		dbeStatus(s, dbeNamed, "INSERT 0 1", name, "INSERT INTO dbe_endpoint VALUES (4,'remote commit')")
		dbeEndpointCount(s, 4, 0)
		dbeStatus(s, dbeNamed, "COMMIT", name, "COMMIT")

		app := dbeApplication()
		dbeOneShotInsert(s, s.conninfo(app, false), app, 5)
		failedApp := dbeApplication()
		dbeError(s, dbeNamed, fixture.Diagnostic{
			Code: "P0001", Message: "one-shot failure", Detail: failedApp,
			Context: "PL/pgSQL function inline_code_block line 1 at RAISE\n" + dbeUnnamed,
		}, s.conninfo(failedApp, false), "DO $$ BEGIN RAISE EXCEPTION 'one-shot failure' USING DETAIL=current_setting('application_name'); END $$")
		dbeApplicationGone(s, failedApp)
		aliasApp := dbeExecAlias(s)
		dbeEndpointRows(s, dbeRow{1, "endpoint"}, dbeRow{2, "changed"}, dbeRow{4, "remote commit"}, dbeRow{5, app}, dbeRow{6, aliasApp})
		s.run(fixture.Select("SELECT id,value FROM dbe_endpoint ORDER BY id", []string{"id", "value"}, []string{"INT4", "TEXT"}, [][]any{{int64(900), "caller"}}))
		s.list(name)
		if s.pid(defaultApp) != defaultPID || s.pid(namedApp) != namedPID {
			s.t.Fatal("one-shot call replaced an existing connection")
		}
		s.disconnect(new(name), namedPID)
		s.disconnect(nil, defaultPID)
	}, registerConnectionAlias)
}

func dbeExecAlias(s *connectionScenario) string {
	s.t.Helper()
	app := dbeApplication()
	config, err := pgconn.ParseConfig(s.conninfo(app, true))
	if err != nil {
		s.t.Fatal("parsing fixture endpoint configuration")
	}
	// Stock PostgreSQL uses libpq directly; native needs the registered host binding.
	handler := "NO HANDLER"
	if !s.b.PG {
		handler = "HANDLER public.dbc_alias_handler"
	}
	s.exec("CREATE FOREIGN DATA WRAPPER dbe_exec_remote " + handler + " NO VALIDATOR")
	defer s.exec("DROP FOREIGN DATA WRAPPER dbe_exec_remote CASCADE")
	s.exec("CREATE SERVER dbe_exec_alias FOREIGN DATA WRAPPER dbe_exec_remote OPTIONS (host " + pq.QuoteLiteral(config.Host) + ",port " + pq.QuoteLiteral(strconv.Itoa(int(config.Port))) + ",dbname " + pq.QuoteLiteral(config.Database) + ",sslmode 'disable',application_name " + pq.QuoteLiteral(app) + ")")
	s.exec("CREATE ROLE dbc_reader")
	s.exec("GRANT USAGE ON SCHEMA dbc_ext TO dbc_reader")
	const alias, command = "dbe_exec_alias", "INSERT INTO dbe_endpoint VALUES (6,'must not run')"
	s.exec("SET SESSION AUTHORIZATION dbc_reader")
	defer s.exec("RESET SESSION AUTHORIZATION")
	dbeError(s, dbeNamedFlag, fixture.Diagnostic{Code: "42704", Message: `user mapping not found for user "dbc_reader", server "dbe_exec_alias"`}, alias, command, false)
	s.exec("RESET SESSION AUTHORIZATION")
	s.exec("CREATE USER MAPPING FOR dbc_reader SERVER dbe_exec_alias OPTIONS (user " + pq.QuoteLiteral(config.User) + ")")
	s.exec("SET SESSION AUTHORIZATION dbc_reader")
	dbeError(s, dbeNamedFlag, fixture.Diagnostic{Code: "42501", Message: "permission denied for foreign server dbe_exec_alias"}, alias, command, false)
	s.exec("RESET SESSION AUTHORIZATION")
	s.exec("GRANT USAGE ON FOREIGN SERVER dbe_exec_alias TO dbc_reader")
	s.exec("SET SESSION AUTHORIZATION dbc_reader")
	dbeError(s, dbeNamedFlag, fixture.Diagnostic{
		Code: "2F003", Message: "password or GSSAPI delegated credentials required",
		Detail: "Non-superusers must provide a password in the connection string or send delegated GSSAPI credentials.",
	}, alias, command, false)
	s.exec("RESET SESSION AUTHORIZATION")
	s.exec("ALTER USER MAPPING FOR dbc_reader SERVER dbe_exec_alias OPTIONS (ADD password " + pq.QuoteLiteral(config.Password) + ")")
	s.exec("SET SESSION AUTHORIZATION dbc_reader")
	dbeEndpointCount(s, 6, 0)
	dbeOneShotInsert(s, alias, app, 6)
	return app
}

func TestReferenceDblinkExecResults(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		_, pid := s.open(nil)
		dbeEndpointTable(s)
		for i, fail := range []bool{true, false} {
			for _, command := range []string{"SELECT 1", "SELECT 1 WHERE false", "SELECT FROM (VALUES (1)) AS z(v)"} {
				dbeError(s, dbeDefaultFlag, dbeTupleError, command, fail)
			}
			id := i + 1
			dbeError(s, dbeDefaultFlag, dbeTupleError, fmt.Sprintf("INSERT INTO dbe_endpoint VALUES (%d,'returning') RETURNING id", id), fail)
			dbeEndpointCount(s, id, 1)
		}
		// This returns a command tag starting with SELECT, not a RowDescription.
		dbeStatus(s, dbeDefaultFlag, "SELECT 1", "CREATE TABLE public.dbe_ctas AS SELECT 7 AS value", false)
		var count, value int
		if err := fixture.Admin.QueryRowContext(s.p.Ctx, "SELECT count(*),min(value) FROM public.dbe_ctas").Scan(&count, &value); err != nil || count != 1 || value != 7 {
			s.t.Fatalf("CTAS rows got count=%d value=%d, err %v; want count=1 value=7", count, value, err)
		}
		dbeStatus(s, dbeDefault, "COPY 1", "COPY (SELECT value FROM public.dbe_ctas) TO '/dev/null'")
		dbeStatus(s, dbeDefault, "INSERT 0 1", "SELECT 1; INSERT INTO dbe_endpoint VALUES (3,'last command')")
		dbeError(s, dbeDefault, dbeTupleError, "INSERT INTO dbe_endpoint VALUES (4,'before rows'); SELECT 1")
		dbeError(s, dbeDefault, dbeDuplicate(1, dbeUnnamed), "INSERT INTO dbe_endpoint VALUES (5,'must roll back'); INSERT INTO dbe_endpoint VALUES (1,'collision')")
		dbeEndpointRows(s, dbeRow{1, "returning"}, dbeRow{2, "returning"}, dbeRow{3, "last command"}, dbeRow{4, "before rows"})

		empty := fixture.Diagnostic{Code: "08006", Message: "could not obtain message string for remote error", Context: dbeUnnamed}
		for _, command := range []string{"", " /* only a comment */ "} {
			dbeError(s, dbeDefault, empty, command)
			dbeNotice(s, dbeDefaultFlag, empty, command, false)
		}
		s.disconnect(nil, pid)
	})
}

func TestReferenceDblinkExecDiagnostics(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		_, defaultPID := s.open(nil)
		name := strings.Repeat("n", 63)
		_, namedPID := s.open(&name)
		dbeEndpointTable(s)
		dbeStatus(s, dbeDefault, "INSERT 0 1", dbeInsertFirst)
		dbeError(s, dbeDefault, dbeDuplicate(1, dbeUnnamed), dbeInsertFirst)
		dbeError(s, dbeDefaultFlag, dbeDuplicate(1, dbeUnnamed), dbeInsertFirst, true)
		longLookup := name + "_original_lookup_spelling"
		dbeNotice(s, dbeNamedFlag, dbeDuplicate(1, dbeNamedContext(longLookup)), longLookup, dbeInsertFirst, false)
		s.run(connectionText("SELECT 'caller still usable'::text AS value", "caller still usable"))
		dbeError(s, dbeDefaultFlag, fixture.Diagnostic{Code: "42601", Message: `syntax error at or near "SELCT"`, Context: dbeUnnamed}, "SELCT 1", true)
		dbeError(s, dbeDefault, fixture.Diagnostic{
			Code: "42601", Message: `syntax error at or near "SELCT"`, Context: "PL/pgSQL function inline_code_block line 1 at EXECUTE\n" + dbeUnnamed,
		}, "DO $$ BEGIN EXECUTE 'SELCT 1'; END $$")
		const raised = "DO $$ BEGIN RAISE EXCEPTION 'remote failure' USING ERRCODE='22012', DETAIL='remote detail', HINT='remote hint', SCHEMA='remote_schema', TABLE='remote_table', COLUMN='remote_column', DATATYPE='remote_type', CONSTRAINT='remote_constraint'; END $$"
		projected := fixture.Diagnostic{Code: "22012", Message: "remote failure", Detail: "remote detail", Hint: "remote hint",
			Context: "PL/pgSQL function inline_code_block line 1 at RAISE\n" + dbeNamedContext(longLookup)}
		dbeError(s, dbeNamedFlag, projected, longLookup, raised, true)
		dbeNotice(s, dbeNamedFlag, projected, longLookup, raised, false)

		dbeStatus(s, dbeNamed, "BEGIN", name, "BEGIN")
		dbeNotice(s, dbeNamedFlag, dbeDuplicate(1, dbeNamedContext(name)), name, dbeInsertFirst, false)
		dbeError(s, dbeNamed, fixture.Diagnostic{
			Code: "25P02", Message: "current transaction is aborted, commands ignored until end of transaction block", Context: dbeNamedContext(name),
		}, name, "INSERT INTO dbe_endpoint VALUES (2,'after rollback')")
		dbeEndpointCount(s, 2, 0)
		dbeStatus(s, dbeNamed, "ROLLBACK", name, "ROLLBACK")
		dbeStatus(s, dbeNamed, "INSERT 0 1", name, "INSERT INTO dbe_endpoint VALUES (2,'after rollback')")
		dbeEndpointRows(s, dbeRow{1, "endpoint"}, dbeRow{2, "after rollback"})

		dbeError(s, dbeNamedFlag, fixture.Diagnostic{
			Code: "08001", Message: "could not establish connection", Detail: `missing "=" after "dbname" in connection info string`,
		}, "dbname", "BEGIN", false)
		s.exec("CREATE ROLE dbc_reader")
		s.exec("GRANT USAGE ON SCHEMA dbc_ext TO dbc_reader")
		s.exec("REVOKE EXECUTE ON FUNCTION dbc_ext.dblink_exec(text,text,boolean) FROM PUBLIC")
		s.exec("SET SESSION AUTHORIZATION dbc_reader")
		defer s.exec("RESET SESSION AUTHORIZATION")
		dbeError(s, dbeNamedFlag, fixture.Diagnostic{Code: "42501", Message: "permission denied for function dblink_exec"}, name, "BEGIN", false)
		s.exec("RESET SESSION AUTHORIZATION")
		s.disconnect(&name, namedPID)
		s.disconnect(nil, defaultPID)
	})
}

func TestReferenceDblinkExecFeatureSmoke(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		_, defaultPID := s.open(nil)
		const name = "smoke"
		_, namedPID := s.open(new(name))
		dbeCallerRollback(s)
		dbeRemoteRollback(s, name)
		dbeError(s, dbeDefault, dbeTupleError, "SELECT 1")
		dbeError(s, dbeDefault, dbeDuplicate(1, dbeUnnamed), dbeInsertFirst)
		dbeNotice(s, dbeDefaultFlag, dbeDuplicate(1, dbeUnnamed), dbeInsertFirst, false)
		app := dbeApplication()
		dbeOneShotInsert(s, s.conninfo(app, false), app, 2)
		dbeEndpointRows(s, dbeRow{1, "endpoint"}, dbeRow{2, app})
		s.list(name)
		s.disconnect(new(name), namedPID)
		if s.b.PG {
			s.disconnect(nil, defaultPID)
			return
		}

		// Native control phase: local SQL survives, physical endpoint state does not.
		s.exec("CREATE TABLE dbc_marker(v integer, command text)")
		fixture.RunStep(s.t, s.p.Ctx, s.c, s.b.Recorder, fixture.Exec("INSERT INTO dbc_marker VALUES (37,NULL)", 1))
		s.exec("CREATE VIEW dbc_ext.dbe_saved_exec AS SELECT dbc_ext.dblink_exec(command,false) AS value FROM dbc_marker")
		s.exec("ALTER FUNCTION dbc_ext.dblink_exec(text,boolean) RENAME TO dbe_saved_command")
		dbeStatus(s, dbeDefault, "BEGIN", "BEGIN")
		dbeStatus(s, dbeDefault, "INSERT 0 1", "INSERT INTO dbe_endpoint VALUES (3,'uncommitted')")
		dbeEndpointCount(s, 3, 0)
		before := s.activity()
		dump := fixture.ExtensionDump(s.t, s.p.Ctx, s.p.Native)
		s.unchangedActivity(before)
		if err := stuntgres.Restore(s.p.Ctx, s.p.Native, strings.NewReader(dump)); err != nil {
			s.t.Fatal(err)
		}
		s.assertClosed(defaultPID)
		s.list()
		s.run(fixture.Select("SELECT v FROM dbc_marker", []string{"v"}, []string{"INT4"}, [][]any{{int64(37)}}))
		s.run(fixture.Select("SELECT id,value FROM pg_temp.dbe_endpoint ORDER BY id", []string{"id", "value"}, []string{"INT4", "TEXT"}, [][]any{{int64(900), "caller"}}))
		view := fixture.Select("SELECT value FROM dbc_ext.dbe_saved_exec", []string{"value"}, []string{"TEXT"}, [][]any{{nil}})
		view.CheckMetadata = func(t *testing.T, rows *sql.Rows) { connectionTextMetadata(t, rows, true) }
		s.run(view)
		dbeError(s, "SELECT dbc_ext.dbe_saved_command('BEGIN',false) AS value", fixture.Diagnostic{Code: "08003", Message: "connection not available"})
		if len(s.provider.Snapshot()) != len(before) {
			s.t.Fatal("restoring local SQL opened a transport")
		}
		dbeEndpointRows(s, dbeRow{1, "endpoint"}, dbeRow{2, app})
	})
}
