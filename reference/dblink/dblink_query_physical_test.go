package reference_test

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/lib/pq"
	"stuntgres/reference/fixture"
)

const (
	dblinkQueryRead   = `SELECT id AS remote_id,payload AS remote_payload,flag AS remote_flag FROM public.dbq_rows`
	dblinkQueryPID    = `setval('public.dbq_pid',pg_backend_pid())`
	dblinkQueryDup    = `INSERT INTO public.dbq_rows VALUES ('2','duplicate',false)`
	dblinkQueryReader = "dbq_reader"
	dblinkQuerySecret = "dbq-remote-password"
)

func TestReferenceDblinkQueryResults(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		e := newDblinkQueryEndpoint(s)
		const name = "dbq_named"
		const named = "SELECT * FROM dbc_ext.dblink($1::text,$2::text) AS r(n integer,payload varchar(24),flag boolean) ORDER BY n"
		const namedFlag = "SELECT * FROM dbc_ext.dblink($1::text,$2::text,$3::boolean) AS r(n integer,payload varchar(24),flag boolean) ORDER BY n"
		const unnamed = "SELECT * FROM dbc_ext.dblink($1::text) AS r(n integer,payload varchar(24),flag boolean) ORDER BY n"
		const unnamedFlag = "SELECT * FROM dbc_ext.dblink($1::text,$2::boolean) AS r(n integer,payload varchar(24),flag boolean) ORDER BY n"
		const namedOne = "SELECT * FROM dbc_ext.dblink($1::text,$2::text) AS r(n integer)"
		const namedOneFlag = "SELECT * FROM dbc_ext.dblink($1::text,$2::text,$3::boolean) AS r(n integer)"
		const unnamedOne = "SELECT * FROM dbc_ext.dblink($1::text) AS r(n integer)"
		const unnamedOneFlag = "SELECT * FROM dbc_ext.dblink($1::text,$2::boolean) AS r(n integer)"
		const namedContext = `while executing query on dblink connection named "dbq_named"`
		const unnamedContext = "while executing query on unnamed dblink connection"

		namedPID := e.open(name)
		denied := fixture.Diagnostic{Code: "42501", Message: "permission denied for table dbq_rows", Context: namedContext}
		dblinkQueryError(s, named, denied, name, dblinkQueryRead)
		// The exact same endpoint login and handle can read after an independent grant.
		e.grantRead()
		s.run(dblinkQueryRows(s, named, name, dblinkQueryRead))
		s.run(dblinkQueryRows(s, namedFlag, name, dblinkQueryRead, true))
		defaultPID := e.open("")
		if defaultPID == namedPID {
			s.t.Fatal("named and unnamed calls shared a backend", namedPID)
		}
		s.run(dblinkQueryRows(s, unnamed, dblinkQueryRead))
		s.run(dblinkQueryRows(s, unnamedFlag, dblinkQueryRead, true))
		s.run(fixture.Select(`SELECT n,g,ord
			FROM ROWS FROM (dbc_ext.dblink($1::text) AS (n integer), generate_series(7::int,8::int))
			WITH ORDINALITY AS r(n,g,ord) ORDER BY ord`,
			[]string{"n", "g", "ord"}, []string{"INT4", "INT4", "INT8"},
			[][]any{{int64(31), int64(7), int64(1)}, {nil, int64(8), int64(2)}}, "SELECT 31"))

		s.exec("SET DateStyle TO ISO, MDY")
		const dateQuery = "SELECT d::text AS value,style FROM dbc_ext.dblink($1::text) AS r(d date,style text)"
		const remoteDate = "SELECT DATE '2003-02-01', current_setting('DateStyle')"
		s.run(connectionText("SELECT * FROM dbc_ext.dblink($1::text) AS r(value text)", "SET", "SET DateStyle TO SQL, DMY"))
		date := func(sql, value, style string) {
			s.run(fixture.Select(dateQuery, []string{"value", "style"}, []string{"TEXT", "TEXT"}, [][]any{{value, style}}, sql))
		}
		date(remoteDate, "2003-02-01", "SQL, DMY")
		// The first row of this batch arrives before the new DateStyle status.
		date("SET DateStyle TO SQL, MDY; "+remoteDate, "2003-01-02", "SQL, MDY")
		date(remoteDate, "2003-02-01", "SQL, MDY")
		s.run(connectionSettingText("SELECT current_setting('DateStyle') AS value", "ISO, MDY", s.b.PG))
		s.run(fixture.Select("SELECT * FROM dbc_ext.dblink($1::text) AS r(tag varchar(3))",
			[]string{"tag"}, []string{"VARCHAR"}, [][]any{{"RESET"}}, "RESET DateStyle"))

		s.run(fixture.Select(unnamedOne, []string{"n"}, []string{"INT4"}, nil, "SELECT 1 WHERE false"))
		arity := fixture.Diagnostic{Code: "42804", Message: "remote query result rowtype does not match the specified FROM clause rowtype"}
		dblinkQueryError(s, unnamedOne, arity, "SELECT 1, 2")
		dblinkQueryError(s, unnamedOneFlag, arity, "SELECT 1, 2 WHERE false", false)
		input := fixture.Diagnostic{Code: "22P02", Message: `invalid input syntax for type integer: "bad-int"`}
		dblinkQueryError(s, unnamedOneFlag, input, "SELECT 'bad-int'::text", false)
		dblinkQueryError(s, `SELECT v FROM dbc_ext.dblink($1::text,$2::boolean) AS r(v varchar(3))`,
			fixture.Diagnostic{Code: "22001", Message: "value too long for type character varying(3)"}, "SELECT 'abcd'::text", false)
		s.run(fixture.Select(unnamedOne, []string{"n"}, []string{"INT4"}, [][]any{{int64(7)}}, "SELECT 99; SELECT '7'::text"))
		s.run(fixture.Select(unnamedOne, []string{"n"}, []string{"INT4"}, nil, "SELECT 99; SELECT 7 WHERE false"))
		dblinkQueryError(s, unnamedOne, input, "SELECT 'bad-int'::text; SELECT 7")

		s.exec("CREATE DOMAIN dbc_ext.dbq_required AS integer NOT NULL")
		s.exec("SET search_path TO dbc_ext, public")
		const domain = "SELECT n FROM dbc_ext.dblink($1::text,$2::boolean) AS r(n integer,v dbq_required) LIMIT 1"
		s.run(fixture.Select(domain, []string{"n"}, []string{"INT4"}, [][]any{{int64(1)}}, "SELECT 1,23", false))
		// Neither an unused output column nor an outer LIMIT skips local input validation.
		dblinkQueryError(s, domain, fixture.Diagnostic{
			Code: "23502", Message: "domain dbq_required does not allow null values", Schema: "dbc_ext", DataType: "dbq_required",
		}, "SELECT n,v FROM (VALUES (1,23),(2,NULL::int)) AS r(n,v) ORDER BY n", false)
		s.exec("RESET search_path")

		division := fixture.Diagnostic{Code: "22012", Message: "division by zero", Context: unnamedContext}
		const interrupted = "SELECT CASE WHEN k=1 THEN 7 ELSE 1/(k-k) END FROM generate_series(1,2) k"
		dblinkQueryNotice(s, fixture.Select(unnamedOneFlag, []string{"n"}, []string{"INT4"}, [][]any{{int64(7)}}, interrupted, false), division)
		dblinkQueryError(s, unnamedOneFlag, division, interrupted, true)
		dblinkQueryError(s, unnamedOneFlag, arity, "SELECT 7,8; SELECT 1/(k-k) FROM generate_series(1,1) k", false)

		duplicate := fixture.Diagnostic{Code: "23505", Message: `duplicate key value violates unique constraint "dbq_rows_pkey"`, Detail: "Key (id)=(2) already exists.", Context: namedContext}
		dblinkQueryError(s, namedOne, duplicate, name, dblinkQueryDup)
		dblinkQueryNotice(s, fixture.Select(namedOneFlag, []string{"n"}, []string{"INT4"}, nil, name, dblinkQueryDup, false), duplicate)
		// The failed INSERT sends no descriptor. PostgreSQL retains the preceding tuple set.
		dblinkQueryNotice(s, fixture.Select(namedOneFlag, []string{"n"}, []string{"INT4"}, [][]any{{int64(7)}}, name, "SELECT 7; "+dblinkQueryDup, false), duplicate)
		duplicate.Context = unnamedContext
		dblinkQueryError(s, unnamedOneFlag, duplicate, dblinkQueryDup, true)
		dblinkQueryNotice(s, fixture.Select(unnamedOneFlag, []string{"n"}, []string{"INT4"}, nil, dblinkQueryDup, false), duplicate)
		dblinkQueryError(s, unnamedOne, fixture.Diagnostic{Code: "08006", Message: "could not obtain message string for remote error", Context: unnamedContext}, "/* empty endpoint command */")

		conninfo := e.conninfo()
		before := len(s.provider.Snapshot())
		s.run(dblinkQueryRows(s, namedFlag, conninfo, dblinkQueryRead+" WHERE "+dblinkQueryPID+" > 0", true))
		successPID := e.closedTransient(before)
		before = len(s.provider.Snapshot())
		dblinkQueryError(s, namedOne, duplicate, conninfo, "SELECT "+dblinkQueryPID+"; "+dblinkQueryDup)
		remoteErrorPID := e.closedTransient(before)
		before = len(s.provider.Snapshot())
		dblinkQueryError(s, `SELECT * FROM dbc_ext.dblink($1::text,$2::text,$3::boolean) AS r(pid bigint,n integer)`,
			input, conninfo, "SELECT "+dblinkQueryPID+", 'bad-int'::text", false)
		localErrorPID := e.closedTransient(before)
		if successPID == remoteErrorPID || successPID == localErrorPID || remoteErrorPID == localErrorPID {
			s.t.Fatal("transient calls reused an endpoint backend", successPID, remoteErrorPID, localErrorPID)
		}
		s.list(name)
		s.run(fixture.Select(namedOne, []string{"n"}, []string{"INT4"}, [][]any{{int64(namedPID)}}, name, "SELECT pg_backend_pid()"))
		s.run(fixture.Select(unnamedOne, []string{"n"}, []string{"INT4"}, [][]any{{int64(defaultPID)}}, "SELECT pg_backend_pid()"))

		const insert = `INSERT INTO public.dbq_rows VALUES `
		s.run(connectionText("SELECT * FROM dbc_ext.dblink($1::text,$2::text) AS r(value text)", "INSERT 0 1", name, insert+"('40','command row',true)"))
		dblinkQueryError(s, namedOneFlag, fixture.Diagnostic{
			Code: "42804", Message: "function return row and query-specified return row do not match",
			Detail: "Returned type text at ordinal position 1, but query expects integer.",
		}, name, insert+"('41','descriptor rejected',true)", false)
		e.run(fixture.Select(`SELECT id,payload FROM public.dbq_rows WHERE id IN ('40','41') ORDER BY id`,
			[]string{"id", "payload"}, []string{"TEXT", "TEXT"}, [][]any{{"40", "command row"}, {"41", "descriptor rejected"}}))
		s.disconnect(new(name), namedPID)
		s.disconnect(nil, defaultPID)
		dblinkQueryAlias(s, e)
	}, registerConnectionAlias)
}

func dblinkQueryAlias(s *connectionScenario, e *dblinkQueryEndpoint) {
	s.t.Helper()
	const alias = "dbq_remote_alias"
	config, err := pgconn.ParseConfig(e.conninfo())
	if err != nil {
		s.t.Fatal(err)
	}
	handler := "NO HANDLER"
	if !s.b.PG {
		handler = "HANDLER public.dbc_alias_handler"
	}
	s.exec("CREATE FOREIGN DATA WRAPPER dbq_query_remote " + handler + " NO VALIDATOR")
	defer s.exec("DROP FOREIGN DATA WRAPPER dbq_query_remote CASCADE")
	s.exec(fmt.Sprintf("CREATE SERVER %s FOREIGN DATA WRAPPER dbq_query_remote OPTIONS(host %s,port '%d',dbname %s,sslmode 'disable')",
		alias, pq.QuoteLiteral(config.Host), config.Port, pq.QuoteLiteral(config.Database)))
	s.exec("CREATE USER MAPPING FOR CURRENT_USER SERVER " + alias +
		" OPTIONS(user " + pq.QuoteLiteral(config.User) + ",password " + pq.QuoteLiteral(config.Password) + ")")

	named := e.open(alias)
	const byPID = "SELECT * FROM dbc_ext.dblink($1::text,$2::text) AS r(pid integer)"
	opens := s.provider.OpenCalls()
	s.run(fixture.Select(byPID, []string{"pid"}, []string{"INT4"}, [][]any{{int64(named)}}, alias, "SELECT pg_backend_pid()"))
	if s.provider.OpenCalls() != opens {
		s.t.Fatal("named connection lost precedence over the foreign-server alias")
	}
	// A lost session keeps its name, so the alias cannot replace it silently.
	dblinkQueryError(s, "SELECT * FROM dbc_ext.dblink($1::text,$2::text) AS r(done boolean)",
		dblinkQueryLost(`dblink connection named "dbq_remote_alias"`), alias, dblinkQueryTerminate)
	dblinkQueryError(s, byPID, dblinkQueryUnsent, alias, "SELECT pg_backend_pid()")
	if s.provider.OpenCalls() != opens {
		s.t.Fatal("lost named connection fell through to the foreign-server alias")
	}
	s.disconnect(new(alias), named)

	const q = "SELECT * FROM dbc_ext.dblink($1::text,$2::text) AS r(n integer,payload varchar(24),flag boolean) ORDER BY n"
	before := len(s.provider.Snapshot())
	s.run(dblinkQueryRows(s, q, alias, dblinkQueryRead+" WHERE id IN ('2','10','30') AND "+dblinkQueryPID+" > 0"))
	e.closedTransient(before)
	s.list()
}

func TestReferenceDblinkQueryFeatureSmoke(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		e := newDblinkQueryEndpoint(s)
		e.grantRead()
		before := len(s.provider.Snapshot())
		const q = "SELECT * FROM dbc_ext.dblink($1::text,$2::text) AS r(n integer,payload varchar(24),flag boolean) ORDER BY n"
		s.run(dblinkQueryRows(s, q, e.conninfo(), dblinkQueryRead+" WHERE "+dblinkQueryPID+" > 0"))
		e.closedTransient(before)
		s.list()
	})
}

func dblinkQueryRows(s *connectionScenario, q string, args ...any) fixture.Step {
	step := fixture.Select(q, []string{"n", "payload", "flag"}, []string{"INT4", "VARCHAR", "BOOL"}, [][]any{
		{int64(2), "endpoint α", true},
		{int64(10), "", false},
		{int64(30), nil, nil},
	}, args...)
	step.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
		columns, err := rows.ColumnTypes()
		if err != nil || len(columns) != 3 {
			t.Fatal("declared result metadata", columns, err)
		}
		fixture.ScalarAssertMetadata(t, s.b.PG, columns)
		if n, known := columns[1].Length(); !known || n != 24 {
			t.Fatalf("declared payload length=(%d,%t), want (24,true)", n, known)
		}
	}
	return step
}

func dblinkQueryError(s *connectionScenario, q string, want fixture.Diagnostic, args ...any) {
	s.t.Helper()
	step := fixture.ImplicitError(q, want, args...)
	step.SelectRows, step.ErrorStage = true, "execute"
	start := len(*s.notices)
	s.run(step)
	if got := (*s.notices)[start:]; len(got) != 0 {
		s.t.Fatalf("error was also delivered as notice: %#v", got)
	}
}

func dblinkQueryNotice(s *connectionScenario, step fixture.Step, want fixture.Diagnostic) {
	s.t.Helper()
	start := len(*s.notices)
	s.run(step)
	want.Severity, want.SeverityUnlocalized = "NOTICE", "NOTICE"
	got := fixture.NoticeWitnesses(s.t, s.b.PG, (*s.notices)[start:], want)
	if len(got) != 1 || got[0] != want {
		s.t.Fatalf("query notices got %#v want %#v", got, want)
	}
}

type dblinkQueryEndpoint struct {
	s        *connectionScenario
	database string
	db       *sql.DB
	recorder *fixture.Recorder
}

func newDblinkQueryEndpoint(s *connectionScenario) *dblinkQueryEndpoint {
	s.t.Helper()
	database := fmt.Sprintf("dbq_endpoint_%d", connectionSequence.Add(1))
	fixture.RoleReferenceCleanup(s.t, []string{dblinkQueryReader})
	s.t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), fixture.Liveness)
		defer cancel()
		if _, err := fixture.Admin.ExecContext(ctx, "DROP DATABASE IF EXISTS "+database+" WITH (FORCE)"); err != nil {
			s.t.Error("cleanup query endpoint", err)
		}
	})
	for _, q := range []string{
		"CREATE ROLE " + dblinkQueryReader + " LOGIN PASSWORD '" + dblinkQuerySecret + "'",
		"CREATE DATABASE " + database,
	} {
		if _, err := fixture.Admin.ExecContext(s.p.Ctx, q); err != nil {
			s.t.Fatal("create query endpoint", err)
		}
	}
	db, _, recorder := fixture.DatabaseScenarioPool(s.t, s.p, true, database, "")
	e := &dblinkQueryEndpoint{s: s, database: database, db: db, recorder: recorder}
	e.run(fixture.Exec("CREATE TABLE public.dbq_rows(id text PRIMARY KEY,payload text,flag boolean)", 0))
	e.run(fixture.Exec(`INSERT INTO public.dbq_rows VALUES ('10','',false),('30',NULL,NULL),('2','endpoint α',true)`, 3))
	e.run(fixture.Exec("CREATE SEQUENCE public.dbq_pid", 0))
	e.run(fixture.Exec("GRANT INSERT ON public.dbq_rows TO "+dblinkQueryReader, 0))
	e.run(fixture.Exec("GRANT UPDATE ON SEQUENCE public.dbq_pid TO "+dblinkQueryReader, 0))
	s.run(fixture.Select(`SELECT current_database()::text <> $1::text AS separate,to_regclass('public.dbq_rows') IS NULL AS absent`,
		[]string{"separate", "absent"}, []string{"BOOL", "BOOL"}, [][]any{{true, true}}, database))
	return e
}

func (e *dblinkQueryEndpoint) run(step fixture.Step) {
	e.s.t.Helper()
	fixture.RunStep(e.s.t, e.s.p.Ctx, e.db, e.recorder, step)
}

func (e *dblinkQueryEndpoint) grantRead() {
	e.s.t.Helper()
	e.run(fixture.Exec("GRANT SELECT ON public.dbq_rows TO "+dblinkQueryReader, 0))
}

func (e *dblinkQueryEndpoint) conninfo() string {
	e.s.t.Helper()
	app := fmt.Sprintf("dbq_query_%d", connectionSequence.Add(1))
	return e.applicationConninfo(app)
}

func (e *dblinkQueryEndpoint) applicationConninfo(app string) string {
	e.s.t.Helper()
	base, err := pgconn.ParseConfig(e.s.conninfo(app, true))
	if err != nil {
		e.s.t.Fatal(err)
	}
	return connectionURI(base.Host, base.Port, dblinkQueryReader, dblinkQuerySecret, e.database, app)
}

func (e *dblinkQueryEndpoint) open(name string) int32 {
	s := e.s
	s.t.Helper()
	app := fmt.Sprintf("dbq_query_%d", connectionSequence.Add(1))
	conninfo := e.applicationConninfo(app)
	if name == "" {
		s.run(connectionText("SELECT dbc_ext.dblink_connect($1::text) AS value", "OK", conninfo))
	} else {
		s.run(connectionText("SELECT dbc_ext.dblink_connect($1::text,$2::text) AS value", "OK", name, conninfo))
	}
	var pid int32
	var user, database string
	if err := fixture.Admin.QueryRowContext(s.p.Ctx, "SELECT pid,usename,datname FROM pg_stat_activity WHERE application_name=$1", app).Scan(&pid, &user, &database); err != nil {
		s.t.Fatal("observe real query backend", err)
	}
	if pid <= 0 || user != dblinkQueryReader || database != e.database {
		s.t.Fatal("wrong query backend", pid, user, database)
	}
	return pid
}

func (e *dblinkQueryEndpoint) closedTransient(before int) int32 {
	s := e.s
	s.t.Helper()
	// setval is visible even after the later remote INSERT rolls back. This
	// proves that the error reached a particular endpoint backend before close.
	var pid int32
	var called bool
	if err := e.db.QueryRowContext(s.p.Ctx, "SELECT last_value,is_called FROM public.dbq_pid").Scan(&pid, &called); err != nil || !called || pid <= 0 {
		s.t.Fatal("transient query did not record its actual remote PID", pid, called, err)
	}
	if !s.b.PG {
		wires := s.provider.Snapshot()
		if len(wires) != before+1 || wires[before].Info().BackendPID != pid {
			s.t.Fatal("transient call did not open exactly one observed provider session", pid, before, len(wires))
		}
		s.assertClosed(pid)
	} else {
		connectionGone(s.t, s.p.Ctx, pid)
	}
	return pid
}
