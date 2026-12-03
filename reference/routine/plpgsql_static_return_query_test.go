package reference_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"unicode/utf8"

	"stuntgres/reference/fixture"
)

func TestReferencePLpgSQLStaticReturnQuery(t *testing.T) {
	fixture.EnumReferenceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		r := staticReturnQueryScenario{ctx: p.Ctx, conn: c, recorder: b.Recorder}
		t.Run("scalar", r.scalar)
		t.Run("append_status", r.appendStatus)
		t.Run("composite", func(t *testing.T) { r.composite(t, b.PG) })
		t.Run("definition_and_reach", r.definitionAndReach)
		t.Run("shape", r.shape)
		t.Run("destination", r.destination)
		t.Run("utility_admission", func(t *testing.T) { r.utilityAdmission(t, b.DB) })
		t.Run("sql_delimiter", r.sqlDelimiter)
	})
}

type staticReturnQueryScenario struct {
	ctx      context.Context
	conn     *sql.Conn
	recorder *fixture.Recorder
}

func (r staticReturnQueryScenario) run(t *testing.T, steps ...fixture.Step) {
	t.Helper()
	for _, s := range steps {
		fixture.RunStep(t, r.ctx, r.conn, r.recorder, s)
	}
}

func (r staticReturnQueryScenario) both(t *testing.T, s fixture.Step) {
	t.Helper()
	r.run(t, s, fixture.Prepared(s))
}

func (r staticReturnQueryScenario) held(t *testing.T, query string, steps ...fixture.Step) {
	t.Helper()
	stmt, err := r.conn.PrepareContext(r.ctx, query)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := stmt.Close(); err != nil {
			t.Error(err)
		}
	}()
	held := fixture.HeldStatement{Executor: r.conn, Statement: stmt, SQL: query}
	for _, s := range steps {
		fixture.RunStep(t, r.ctx, held, r.recorder, s)
	}
}

func (r staticReturnQueryScenario) scalar(t *testing.T) {
	r.run(t, fixture.Exec(`CREATE FUNCTION return_static(n integer) RETURNS SETOF integer LANGUAGE plpgsql
AS $$BEGIN RETURN QUERY SELECT n; RETURN; END$$`, 0))
	r.run(t, fixture.Select("SELECT * FROM return_static(n=>7)", []string{"return_static"}, []string{"INT4"}, [][]any{{int64(7)}}))

	const query = "SELECT * FROM return_static(n=>$1::integer)"
	step := func(arg, want any) fixture.Step {
		return fixture.Select(query, []string{"return_static"}, []string{"INT4"}, [][]any{{want}}, arg)
	}
	r.both(t, step(7, int64(7)))
	r.held(t, query, step(7, int64(7)), step(-12, int64(-12)), step(nil, nil), step(7, int64(7)))

	r.run(t, fixture.Exec(`CREATE FUNCTION return_dynamic(n integer) RETURNS SETOF integer LANGUAGE plpgsql
AS $$BEGIN RETURN QUERY EXECUTE 'SELECT $1::integer' USING n; RETURN; END$$`, 0))
	r.both(t, fixture.Select("SELECT * FROM return_dynamic($1::integer)", []string{"return_dynamic"}, []string{"INT4"}, [][]any{{int64(7)}}, 7))
}

func (r staticReturnQueryScenario) appendStatus(t *testing.T) {
	r.run(t, fixture.Exec("CREATE TYPE rq_append_row AS (id integer)", 0), fixture.Exec(`
CREATE FUNCTION rq_append(n integer) RETURNS SETOF rq_append_row LANGUAGE plpgsql AS $$
DECLARE
    r rq_append_row;
    k bigint;
BEGIN
    SELECT 3 INTO r;
    RETURN NEXT r;
    RETURN QUERY SELECT n WHERE n > 0;
    GET CURRENT DIAGNOSTICS k = ROW_COUNT;
    IF FOUND IS DISTINCT FROM (n > 0) OR k IS DISTINCT FROM (CASE WHEN n > 0 THEN 1 ELSE 0 END) THEN
        RAISE EXCEPTION 'wrong RETURN QUERY status: FOUND %, ROW_COUNT %', FOUND, k;
    END IF;
    IF FOUND THEN
        r.id := 9;
        RETURN NEXT r;
    END IF;
    RETURN;
    r.id := 99;
    RETURN NEXT r;
END$$`, 0))

	const query = "SELECT id FROM rq_append($1::integer) WITH ORDINALITY AS r(id, ordinal) ORDER BY ordinal"
	r.both(t, fixture.Select(query, []string{"id"}, []string{"INT4"}, [][]any{{int64(3)}, {int64(7)}, {int64(9)}}, 7))
	r.both(t, fixture.Select(query, []string{"id"}, []string{"INT4"}, [][]any{{int64(3)}}, 0))
}

func (r staticReturnQueryScenario) composite(t *testing.T, postgres bool) {
	r.run(t,
		fixture.Exec("CREATE TYPE rq_command AS (id integer, label text)", 0),
		fixture.Exec("CREATE TYPE rq_result AS (id integer, label text)", 0),
		fixture.Exec(`CREATE FUNCTION rq_project(commands rq_command[]) RETURNS SETOF rq_result LANGUAGE plpgsql AS $$
DECLARE
    latest integer[] := ARRAY[1];
    k bigint;
BEGIN
    RETURN QUERY SELECT c.id AS source_id,
        CASE WHEN e.id IS NULL THEN c.label ELSE c.label || '!' END AS source_label
        FROM unnest(commands) AS c LEFT JOIN unnest(latest) AS e(id) ON e.id = c.id ORDER BY c.id;
    GET CURRENT DIAGNOSTICS k = ROW_COUNT;
    IF FOUND IS DISTINCT FROM (cardinality(commands) > 0) OR k IS DISTINCT FROM cardinality(commands)::bigint THEN
        RAISE EXCEPTION 'wrong RETURN QUERY status: FOUND %, ROW_COUNT %', FOUND, k;
    END IF;
END$$`, 0),
	)
	const selectRows = "SELECT id, label FROM rq_project("
	const orderRows = ") WITH ORDINALITY AS r(id, label, ordinal) ORDER BY ordinal"
	const query = selectRows + "ARRAY[ROW($1::integer,$2::text)::rq_command, ROW($3::integer,$4::text)::rq_command]" + orderRows
	step := func(call string, want [][]any, args ...any) fixture.Step {
		s := fixture.Select(call, []string{"id", "label"}, []string{"INT4", "TEXT"}, want, args...)
		s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
			fixture.DriverBasicMetadata(t, rows, postgres, s.Types, nil, 0, 1)
		}
		return s
	}
	first := step(query, [][]any{{int64(1), "one!"}, {int64(2), nil}}, 2, nil, 1, "one")
	rebound := step(query, [][]any{{int64(1), "again!"}, {int64(5), "five"}}, 5, "five", 1, "again")
	r.both(t, first)
	r.held(t, query, first, rebound)
	r.both(t, step(selectRows+"ARRAY[]::rq_command[]"+orderRows, nil))
}

func staticReturnQueryError(query string, d fixture.Diagnostic, args ...any) fixture.Step {
	s := fixture.ErrorDiagnostic(query, d, args...)
	s.SelectRows, s.ErrorStage = true, "execute"
	return s
}

func staticReturnQuerySQLDiagnostic(code, message, signature, command string) fixture.Diagnostic {
	d := fixture.ControlsReferenceDiagnostic(code, message)
	d.Context = "SQL statement \"" + command + "\"\nPL/pgSQL function " + signature + " line 1 at RETURN QUERY"
	return d
}

func (r staticReturnQueryScenario) definitionAndReach(t *testing.T) {
	const malformed = `CREATE FUNCTION rq_malformed() RETURNS SETOF integer LANGUAGE plpgsql AS $$BEGIN
IF false THEN RETURN QUERY SELECT 1 + ; END IF;
RETURN;
END$$`
	d := fixture.ControlsReferenceDiagnostic("42601", "syntax error at end of input")
	end := strings.Index(malformed, "+ ;") + 1
	d.Position = fixture.Position(utf8.RuneCountInString(malformed[:end]) + 1)
	s := staticReturnQueryError(malformed, d)
	s.SelectRows = false
	r.both(t, s)

	for _, tc := range []struct{ name, command string }{
		{"rq_nonset_valid", "SELECT 1"},
		{"rq_nonset_malformed", "SELECT 1 + "},
	} {
		query := "CREATE FUNCTION " + tc.name + "() RETURNS integer LANGUAGE plpgsql AS $$BEGIN RETURN QUERY " + tc.command + "; RETURN 1; END$$"
		d := fixture.ControlsReferenceDiagnostic("42804", "cannot use RETURN QUERY in a non-SETOF function")
		d.Position = fixture.Position(utf8.RuneCountInString(query[:strings.Index(query, "RETURN QUERY")]) + 1)
		s := staticReturnQueryError(query, d)
		s.SelectRows = false
		r.both(t, s)
	}
	r.run(t, fixture.Select(`SELECT count(*) AS n FROM pg_proc WHERE pronamespace = 'public'::regnamespace
AND proname IN ('rq_malformed', 'rq_nonset_valid', 'rq_nonset_malformed')`, []string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))

	r.run(t,
		fixture.Exec(`CREATE FUNCTION rq_first_reach(reached boolean) RETURNS SETOF integer LANGUAGE plpgsql AS $$BEGIN
IF reached THEN
    RETURN QUERY
        SELECT /* é中 */ absent_column /* trailing trivia */;
END IF;
RETURN QUERY VALUES (7);
END$$`, 0),
		fixture.Exec(`CREATE FUNCTION rq_query_literal() RETURNS text LANGUAGE plpgsql AS $$BEGIN RETURN 'query'; END$$`, 0),
	)
	const query = "SELECT * FROM rq_first_reach($1::boolean) AS r(v)"
	good := fixture.Select(query, []string{"v"}, []string{"INT4"}, [][]any{{int64(7)}}, false)
	d = fixture.ControlsReferenceDiagnostic("42703", `column "absent_column" does not exist`)
	d.InternalQuery = "SELECT /* é中 */ absent_column"
	d.InternalPosition = "17"
	d.Context = "PL/pgSQL function rq_first_reach(boolean) line 3 at RETURN QUERY"
	bad := staticReturnQueryError(query, d, true)
	r.both(t, good)
	r.both(t, bad)
	r.held(t, query, good, bad, good)
	r.both(t, fixture.Select("SELECT rq_query_literal() AS v", []string{"v"}, []string{"TEXT"}, [][]any{{"query"}}))
}

func (r staticReturnQueryScenario) shape(t *testing.T) {
	const wrongType = `Returned type bigint does not match expected type integer in column "" (position 1).`
	for _, tc := range []struct{ name, command, detail string }{
		{"wrong_type", "SELECT 1::bigint", wrongType},
		{"empty_wrong_type", "SELECT 1::bigint WHERE false", wrongType},
		{"wrong_width", "SELECT 1::integer,2::integer", "Number of returned columns (2) does not match expected column count (1)."},
		{"zero_width", "SELECT FROM (VALUES (1)) AS v(i) WHERE false", "Number of returned columns (0) does not match expected column count (1)."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			signature := "rq_" + tc.name + "()"
			r.run(t, fixture.Exec("CREATE FUNCTION "+signature+" RETURNS SETOF integer LANGUAGE plpgsql AS $$BEGIN RETURN QUERY "+tc.command+"; END$$", 0))
			d := staticReturnQuerySQLDiagnostic("42804", "structure of query does not match function result type", signature, tc.command)
			d.Detail = tc.detail
			r.both(t, staticReturnQueryError("SELECT * FROM "+signature, d))
		})
	}
}

func (r staticReturnQueryScenario) destination(t *testing.T) {
	const into = "SELECT 1 INTO rq_no_table"
	const insert = "INSERT INTO rq_effect VALUES (nextval('rq_seq')::integer)"
	const wrongType = insert + " RETURNING i::bigint"
	r.run(t,
		fixture.Exec("CREATE TABLE rq_effect(i integer)", 0),
		fixture.Exec("CREATE SEQUENCE rq_seq", 0),
		fixture.Exec("CREATE FUNCTION rq_into() RETURNS SETOF integer LANGUAGE plpgsql AS $$BEGIN RETURN QUERY "+into+"; END$$", 0),
		fixture.Exec("CREATE FUNCTION rq_no_returning() RETURNS SETOF integer LANGUAGE plpgsql AS $$BEGIN RETURN QUERY "+insert+"; END$$", 0),
		fixture.Exec("CREATE FUNCTION rq_bad_returning() RETURNS SETOF integer LANGUAGE plpgsql AS $$BEGIN RETURN QUERY "+wrongType+"; END$$", 0),
		fixture.Exec(`CREATE FUNCTION rq_returning(v integer) RETURNS SETOF integer LANGUAGE plpgsql
AS $$BEGIN RETURN QUERY INSERT INTO rq_effect VALUES (v) RETURNING i; END$$`, 0),
		fixture.Exec(`CREATE FUNCTION rq_show() RETURNS SETOF text LANGUAGE plpgsql
AS $$BEGIN RETURN QUERY SHOW application_name; END$$`, 0),
	)
	r.both(t, staticReturnQueryError("SELECT * FROM rq_into()", staticReturnQuerySQLDiagnostic("42601", "SELECT INTO query does not return tuples", "rq_into()", into)))
	r.run(t, fixture.Select("SELECT count(*) AS n FROM pg_class WHERE relnamespace = 'public'::regnamespace AND relname = 'rq_no_table'",
		[]string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))

	d := staticReturnQuerySQLDiagnostic("42601", "INSERT query does not return tuples", "rq_no_returning()", insert)
	badShape := staticReturnQuerySQLDiagnostic("42804", "structure of query does not match function result type", "rq_bad_returning()", wrongType)
	badShape.Detail = `Returned type bigint does not match expected type integer in column "" (position 1).`
	for _, s := range []fixture.Step{
		staticReturnQueryError("SELECT * FROM rq_no_returning()", d),
		staticReturnQueryError("SELECT * FROM rq_bad_returning()", badShape),
	} {
		r.both(t, s)
		// A rollback could erase the table row, but not a call to nextval.
		r.run(t,
			fixture.Select("SELECT is_called FROM rq_seq", []string{"is_called"}, []string{"BOOL"}, [][]any{{false}}),
			fixture.Select("SELECT i FROM rq_effect", []string{"i"}, []string{"INT4"}, nil),
		)
	}

	const returning = "SELECT * FROM rq_returning($1::integer) AS r(v)"
	r.run(t,
		fixture.Select(returning, []string{"v"}, []string{"INT4"}, [][]any{{int64(7)}}, 7),
		fixture.Prepared(fixture.Select(returning, []string{"v"}, []string{"INT4"}, [][]any{{int64(12)}}, 12)),
		fixture.Select("SELECT i FROM rq_effect ORDER BY i", []string{"i"}, []string{"INT4"}, [][]any{{int64(7)}, {int64(12)}}),
		fixture.Exec("SET application_name TO 'static return query'", 0),
	)
	r.both(t, fixture.Select("SELECT * FROM rq_show() AS r(v)", []string{"v"}, []string{"TEXT"}, [][]any{{"static return query"}}))
}

func (r staticReturnQueryScenario) utilityAdmission(t *testing.T, db *sql.DB) {
	const lock = "LOCK TABLE rq_lock IN ACCESS EXCLUSIVE MODE NOWAIT"
	const into = "SELECT absent_column INTO rq_target"
	const role = "CREATE ROLE rq_not_created PASSWORD NULL"
	r.run(t,
		fixture.Exec("CREATE TABLE rq_lock(i integer)", 0),
		fixture.Exec("CREATE FUNCTION rq_lock_query() RETURNS SETOF integer LANGUAGE plpgsql AS $$BEGIN RETURN QUERY "+lock+"; END$$", 0),
	)
	t.Run("lock", func(t *testing.T) {
		holder, err := db.BeginTx(r.ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := holder.Rollback(); err != nil {
				t.Error(err)
			}
		}()
		if _, err := holder.ExecContext(r.ctx, "LOCK TABLE rq_lock IN ACCESS SHARE MODE"); err != nil {
			t.Fatal(err)
		}
		r.both(t, staticReturnQueryError("SELECT * FROM rq_lock_query()", staticReturnQuerySQLDiagnostic("42601", "LOCK TABLE query does not return tuples", "rq_lock_query()", lock)))
	})
	t.Run("select_into_binding", func(t *testing.T) {
		r.run(t, fixture.Exec("CREATE FUNCTION rq_into_absent() RETURNS SETOF integer LANGUAGE plpgsql AS $$BEGIN RETURN QUERY "+into+"; END$$", 0))
		d := fixture.ControlsReferenceDiagnostic("42703", `column "absent_column" does not exist`)
		d.InternalQuery, d.InternalPosition = into, "8"
		d.Context = "PL/pgSQL function rq_into_absent() line 1 at RETURN QUERY"
		r.both(t, staticReturnQueryError("SELECT * FROM rq_into_absent()", d))
	})
	for _, tc := range []struct{ name, prefix, command, tag string }{
		{"commit", "", "COMMIT", "COMMIT"},
		{"start", "", "START TRANSACTION", "START TRANSACTION"},
		{"role", "NULL; ", role, "CREATE ROLE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			signature := "rq_" + tc.name + "()"
			r.run(t, fixture.Exec("CREATE FUNCTION "+signature+" RETURNS SETOF integer LANGUAGE plpgsql STABLE AS $$BEGIN "+tc.prefix+"RETURN QUERY "+tc.command+"; END$$", 0))
			d := staticReturnQuerySQLDiagnostic("42601", tc.tag+" query does not return tuples", signature, tc.command)
			r.both(t, staticReturnQueryError("SELECT * FROM "+signature, d))
		})
	}
	t.Run("read_only", func(t *testing.T) {
		for _, tc := range []struct{ name, command, code, message string }{
			{"into", "SELECT i INTO rq_target FROM rq_lock FOR UPDATE", "42601", "SELECT INTO query does not return tuples"},
			{"insert", "INSERT INTO rq_lock VALUES (42)", "42601", "INSERT query does not return tuples"},
			// A row-producing plan reaches volatility admission before shape validation
			// (integer i does not match the declared bigint).
			{"mark", "SELECT i FROM rq_lock FOR UPDATE", "0A000", "SELECT FOR UPDATE is not allowed in a non-volatile function"},
			{"returning", "INSERT INTO rq_lock VALUES (42) RETURNING i", "0A000", "INSERT is not allowed in a non-volatile function"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				signature := "rq_read_only_" + tc.name + "()"
				r.run(t, fixture.Exec("CREATE FUNCTION "+signature+" RETURNS SETOF bigint LANGUAGE plpgsql STABLE AS $$BEGIN RETURN QUERY "+tc.command+"; END$$", 0))
				d := staticReturnQuerySQLDiagnostic(tc.code, tc.message, signature, tc.command)
				r.both(t, staticReturnQueryError("SELECT * FROM "+signature, d))
			})
		}
	})
}

func (r staticReturnQueryScenario) sqlDelimiter(t *testing.T) {
	for _, tc := range []struct{ name, command, message string }{
		{"empty", " ", `missing SQL statement at or near ";"`},
		{"paren", "SELECT (1", `mismatched parentheses at or near ";"`},
		{"bracket", "SELECT ARRAY[1", `mismatched parentheses at or near ";"`},
		{"atomic", "CREATE FUNCTION rq_nested() RETURNS integer LANGUAGE sql BEGIN ATOMIC SELECT 1; END", "syntax error at end of input"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := "CREATE FUNCTION rq_delimiter() RETURNS SETOF integer LANGUAGE plpgsql AS $$BEGIN RETURN QUERY " + tc.command + "; END$$"
			d := fixture.ControlsReferenceDiagnostic("42601", tc.message)
			d.Position = fixture.Position(utf8.RuneCountInString(q[:strings.IndexByte(q, ';')]) + 1)
			s := staticReturnQueryError(q, d)
			s.SelectRows = false
			r.both(t, s)
		})
	}
}
