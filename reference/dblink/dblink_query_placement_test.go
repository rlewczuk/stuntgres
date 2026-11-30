package reference_test

import (
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

// A call without column definitions still runs on the endpoint. Only a tuple
// result needs a declared row type; a command returns its own status record.
func TestReferenceDblinkQueryTargetList(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		e := newDblinkQueryEndpoint(s)
		const name = "dq_target"
		const named = "SELECT dbc_ext.dblink($1::text,$2::text)::text AS value"
		const namedFlag = "SELECT dbc_ext.dblink($1::text,$2::text,$3::boolean)::text AS value"
		const untyped = "function returning record called in context that cannot accept type record"
		unshaped := fixture.Diagnostic{Code: "0A000", Message: untyped}
		missing := fixture.Diagnostic{Code: "08003", Message: "connection not available"}
		dblinkQueryError(s, "SELECT dbc_ext.dblink($1::text)", missing, "SELECT 1")
		dblinkQueryError(s, "SELECT dbc_ext.dblink($1::text,$2::boolean)", missing, "SELECT 1", false)
		s.run(fixture.Select("SELECT dbc_ext.dblink($1::text)::text AS value", []string{"value"}, []string{"TEXT"}, nil, nil))

		e.grantRead()
		e.run(fixture.Exec("GRANT CREATE ON SCHEMA public TO "+dblinkQueryReader, 0))
		pid := e.open(name)
		text := func(q string, value any, args ...any) {
			s.run(fixture.Select(q, []string{"value"}, []string{"TEXT"}, [][]any{{value}}, args...))
		}
		insert := func(id string) string { return "INSERT INTO public.dbq_rows VALUES ('" + id + "','target',true)" }
		text(named, `("CREATE TABLE")`, name, "CREATE TABLE public.dq_target(id integer)")
		text(named, `("INSERT 0 1")`, name, insert("t1"))
		text("SELECT pg_typeof(dbc_ext.dblink($1::text,$2::text))::text AS value", "record", name, insert("t2"))
		text(named, `("INSERT 0 1")`, name, insert("t3"))
		dblinkQueryError(s, named, unshaped, name, "SELECT 1")
		dblinkQueryError(s, namedFlag, unshaped, name, "SELECT 1 WHERE false", false)
		// The first statement took effect before the tuple result was rejected.
		dblinkQueryError(s, named, unshaped, name, insert("t4")+"; SELECT 1")
		dblinkQueryError(s, named, unshaped, name, "SELECT 1; "+insert("t5"))

		division := fixture.Diagnostic{Code: "22012", Message: "division by zero", Context: `while executing query on dblink connection named "dq_target"`}
		dblinkQueryError(s, named, division, name, "SELECT 1/0")
		dblinkQueryNotice(s, fixture.Select(namedFlag, []string{"value"}, []string{"TEXT"}, nil, name, "SELECT 1/0", false), division)
		dblinkQueryNotice(s, fixture.Select(namedFlag, []string{"value"}, []string{"TEXT"}, nil, name, "SET application_name=dq; SELECT 1/0", false), division)

		const rows = `SELECT dbc_ext.dblink($1::text,q,false)::text AS value FROM (VALUES (1,$2::text),(2,'SELECT 1/0'),(3,$3::text)) v(i,q) ORDER BY i`
		dblinkQueryNotice(s, fixture.Select(rows, []string{"value"}, []string{"TEXT"},
			[][]any{{`("INSERT 0 1")`}, {`("INSERT 0 1")`}}, name, insert("t6"), insert("t7")), division)
		s.run(fixture.Select("SELECT 1 AS value WHERE EXISTS (SELECT dbc_ext.dblink($1::text,$2::text))",
			[]string{"value"}, []string{"INT4"}, [][]any{{int64(1)}}, name, insert("t8")))

		s.exec("DO $$BEGIN PERFORM dbc_ext.dblink('dq_target','" + strings.ReplaceAll(insert("t9"), "'", "''") + "'); END$$")
		step := fixture.ImplicitError("DO $$BEGIN PERFORM dbc_ext.dblink('dq_target','SELECT 20'); END$$", fixture.Diagnostic{
			Code: "0A000", Message: untyped,
			Context: "SQL statement \"SELECT dbc_ext.dblink('dq_target','SELECT 20')\"\nPL/pgSQL function inline_code_block line 1 at PERFORM",
		})
		step.ErrorStage = "execute"
		s.run(step)

		e.run(fixture.Select("SELECT string_agg(id,',' ORDER BY id) AS ids FROM public.dbq_rows WHERE payload='target'",
			[]string{"ids"}, []string{"TEXT"}, [][]any{{"t1,t2,t3,t4,t5,t6,t7,t8,t9"}}))
		e.run(fixture.Exec("DELETE FROM public.dbq_rows WHERE payload='target'", 9))
		e.run(fixture.Exec("DROP TABLE public.dq_target", 0))

		// An anonymous record column is admitted; its input is not implemented.
		const record = "SELECT a::text AS value FROM dbc_ext.dblink($1::text,$2::text) AS r(a record)"
		text(record, nil, name, "SELECT NULL")
		dblinkQueryError(s, record, fixture.Diagnostic{Code: "0A000", Message: "input of anonymous composite types is not implemented"}, name, "SELECT 1")
		s.disconnect(new(name), pid)
	})
}

const dblinkQueryTerminate = "SELECT pg_terminate_backend(pg_backend_pid())"

var dblinkQueryUnsent = fixture.Diagnostic{Code: "XX000", Message: "could not send query: no connection to the server"}

func dblinkQueryLost(connection string) fixture.Diagnostic {
	return fixture.Diagnostic{
		Code: "08006",
		Message: "FATAL:  terminating connection due to administrator command\nserver closed the connection unexpectedly\n" +
			"\tThis probably means the server terminated abnormally\n\tbefore or while processing the request.\ninvalid socket",
		Context: "while executing query on " + connection,
	}
}

// A lost endpoint session keeps its handle until the caller disconnects or
// replaces it. No later query may reach a different connection by that name.
func TestReferenceDblinkQueryTerminated(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		e := newDblinkQueryEndpoint(s)
		const name = "dq_lost"
		const namedFlag = "SELECT * FROM dbc_ext.dblink($1::text,$2::text,$3::boolean) AS r(done boolean)"
		const unnamedFlag = "SELECT * FROM dbc_ext.dblink($1::text,$2::boolean) AS r(done boolean)"
		lost := dblinkQueryLost(`dblink connection named "dq_lost"`)
		opened := func() int { return len(s.provider.Snapshot()) }

		pid := e.open(name)
		before := opened()
		dblinkQueryError(s, namedFlag, lost, name, dblinkQueryTerminate, true)
		connectionGone(s.t, s.p.Ctx, pid)
		dblinkQueryError(s, namedFlag, dblinkQueryUnsent, name, "SELECT true", true)
		dblinkQueryError(s, namedFlag, dblinkQueryUnsent, name, "SELECT true", false)
		dblinkQueryError(s, "SELECT dbc_ext.dblink($1::text,$2::text)", dblinkQueryUnsent, name, "SELECT true")
		s.list(name)
		s.run(connectionError("SELECT dbc_ext.dblink_connect($1::text,$2::text)", "42710", "duplicate connection name", name, e.conninfo()))
		if opened() != before {
			s.t.Fatal("lost handle reopened a connection", before, opened())
		}
		s.disconnect(new(name), pid)
		s.list()

		pid = e.open(name)
		dblinkQueryNotice(s, fixture.Select(namedFlag, []string{"done"}, []string{"BOOL"}, [][]any{{true}}, name, dblinkQueryTerminate, false), lost)
		dblinkQueryError(s, namedFlag, dblinkQueryUnsent, name, "SELECT true", false)
		s.disconnect(new(name), pid)

		// Another backend ends an idle session: the next query finds it lost.
		pid = e.open(name)
		if _, err := fixture.Admin.ExecContext(s.p.Ctx, "SELECT pg_terminate_backend($1)", pid); err != nil {
			s.t.Fatal("terminate idle endpoint", err)
		}
		connectionGone(s.t, s.p.Ctx, pid)
		dblinkQueryError(s, namedFlag, lost, name, "SELECT true", true)
		dblinkQueryError(s, namedFlag, dblinkQueryUnsent, name, "SELECT true", false)
		s.disconnect(new(name), pid)

		lost = dblinkQueryLost("unnamed dblink connection")
		pid = e.open("")
		dblinkQueryError(s, unnamedFlag, lost, dblinkQueryTerminate, true)
		dblinkQueryError(s, unnamedFlag, dblinkQueryUnsent, "SELECT true", false)
		replacement := e.open("")
		s.run(fixture.Select(unnamedFlag, []string{"done"}, []string{"BOOL"}, [][]any{{true}}, "SELECT true", true))
		connectionGone(s.t, s.p.Ctx, pid)
		s.disconnect(nil, replacement)
		dblinkQueryError(s, namedFlag, lost, e.conninfo(), dblinkQueryTerminate, true)
	})
}

func TestReferenceDblinkQueryStoredTargetList(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		e := newDblinkQueryEndpoint(s)
		e.grantRead()
		const name = "dq_stored"
		pid := e.open(name)
		insert := "dbc_ext.dblink('" + name + "'::text,'INSERT INTO public.dbq_rows SELECT ''s''||(count(*)+1)::text,''stored'',true FROM public.dbq_rows'::text)::text"
		s.exec("CREATE VIEW dbc_ext.dq_view AS SELECT " + insert + " AS value")
		s.exec("CREATE TABLE dbc_ext.dq_event(id integer)")
		s.exec("CREATE TABLE dbc_ext.dq_log(value text)")
		s.exec("CREATE RULE dq_rule AS ON INSERT TO dbc_ext.dq_event DO ALSO INSERT INTO dbc_ext.dq_log SELECT " + insert)
		s.exec("CREATE FUNCTION dbc_ext.dq_atomic() RETURNS text LANGUAGE sql BEGIN ATOMIC SELECT " + insert + "; END")
		stored := func(rows int64) {
			status := [][]any{{`("INSERT 0 1")`}}
			s.run(fixture.Select("SELECT value FROM dbc_ext.dq_view", []string{"value"}, []string{"TEXT"}, status))
			s.run(fixture.Exec("INSERT INTO dbc_ext.dq_event VALUES (1)", 1))
			s.run(fixture.Select("SELECT DISTINCT value FROM dbc_ext.dq_log", []string{"value"}, []string{"TEXT"}, status))
			s.run(fixture.Select("SELECT dbc_ext.dq_atomic() AS value", []string{"value"}, []string{"TEXT"}, status))
			e.run(fixture.Select("SELECT count(*) AS n FROM public.dbq_rows WHERE payload='stored'", []string{"n"}, []string{"INT8"}, [][]any{{rows}}))
		}
		stored(3)
		if !s.b.PG {
			dump := fixture.ExtensionDump(s.t, s.p.Ctx, s.p.Native)
			if err := stuntgres.Restore(s.p.Ctx, s.p.Native, strings.NewReader(dump)); err != nil {
				s.t.Fatal("restore stored target-list queries", err)
			}
			s.assertClosed(pid)
			pid = e.open(name)
			stored(6)
		}
		s.disconnect(new(name), pid)
	})
}
