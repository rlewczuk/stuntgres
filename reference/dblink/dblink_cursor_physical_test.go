package reference_test

import (
	"database/sql"
	"math"
	"testing"

	"stuntgres/reference/fixture"
)

func seedCursorRows(e *dblinkQueryEndpoint) {
	e.s.t.Helper()
	e.run(fixture.Exec("CREATE TABLE public.dc_rows(i integer PRIMARY KEY, payload text)", 0))
	e.run(fixture.Exec(`INSERT INTO public.dc_rows VALUES (3,'three'),(1,'one'),(2,NULL),(4,'')`, 4))
	e.run(fixture.Exec("GRANT SELECT ON public.dc_rows TO "+dblinkQueryReader, 0))
}

func cursorRowStep(s *connectionScenario, q string, rows [][]any, args ...any) fixture.Step {
	step := fixture.Select(q, []string{"i", "payload"}, []string{"INT4", "TEXT"}, rows, args...)
	step.CheckMetadata = func(t *testing.T, r *sql.Rows) {
		t.Helper()
		cols, err := r.ColumnTypes()
		if err != nil || len(cols) != 2 {
			t.Fatal("cursor fetch metadata", cols, err)
		}
		fixture.ScalarAssertMetadata(t, s.b.PG, cols)
	}
	return step
}

func TestReferenceDblinkCursorBatches(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		e := newDblinkQueryEndpoint(s)
		seedCursorRows(e)

		// Local table with conflicting sentinel proves rows come from the endpoint.
		s.exec("CREATE TEMP TABLE dc_rows(i integer, payload text)")
		fixture.RunStep(s.t, s.p.Ctx, s.c, s.b.Recorder, fixture.Exec("INSERT INTO dc_rows VALUES (99,'local sentinel')", 1))

		const named = "dc_batches"
		namedPID := e.open(named)
		defaultPID := e.open("")
		if namedPID == defaultPID {
			s.t.Fatal("named and default links shared a backend", namedPID)
		}

		const orderedSQL = "SELECT i AS remote_k, payload AS remote_v FROM public.dc_rows ORDER BY i"
		s.run(connectionText("SELECT dbc_ext.dblink_open($1::text,$2::text,$3::text) AS value", "OK", named, "dc_cur", orderedSQL))

		// Reuse one held prepared FETCH across batches, MaxInt32 and repeated EOF.
		const fetchSQL = "SELECT * FROM dbc_ext.dblink_fetch($1::text,$2::text,$3::integer) AS r(i integer, payload text) ORDER BY i"
		if s.prepared {
			stmt, err := s.c.PrepareContext(s.p.Ctx, fetchSQL)
			if err != nil {
				s.t.Fatal("prepare fetch", err)
			}
			defer stmt.Close()
			x := fixture.HeldStatement{Executor: s.c, Statement: stmt, SQL: fetchSQL}
			runHeld := func(n int32, rows [][]any) {
				fixture.RunStep(s.t, s.p.Ctx, x, s.b.Recorder, cursorRowStep(s, fetchSQL, rows, named, "dc_cur", int64(n)))
			}
			runHeld(1, [][]any{{int64(1), "one"}})
			runHeld(2, [][]any{{int64(2), nil}, {int64(3), "three"}})
			runHeld(math.MaxInt32, [][]any{{int64(4), ""}})
			runHeld(2, nil)
			runHeld(2, nil)
		} else {
			s.run(cursorRowStep(s, fetchSQL, [][]any{{int64(1), "one"}}, named, "dc_cur", int64(1)))
			s.run(cursorRowStep(s, fetchSQL, [][]any{{int64(2), nil}, {int64(3), "three"}}, named, "dc_cur", int64(2)))
			s.run(cursorRowStep(s, fetchSQL, [][]any{{int64(4), ""}}, named, "dc_cur", int64(math.MaxInt32)))
			s.run(cursorRowStep(s, fetchSQL, nil, named, "dc_cur", int64(2)))
			s.run(cursorRowStep(s, fetchSQL, nil, named, "dc_cur", int64(2)))
		}
		s.run(connectionText("SELECT dbc_ext.dblink_close($1::text,$2::text) AS value", "OK", named, "dc_cur"))
		dblinkQueryError(s, fetchSQL, fixture.Diagnostic{
			Code: "34000", Message: `cursor "dc_cur" does not exist`,
			Context: `while fetching from cursor "dc_cur" on dblink connection named "dc_batches"`,
		}, named, "dc_cur", int64(1))

		// Holding/closing local Rows or Stmt does not replay or close the remote cursor.
		s.run(connectionText("SELECT dbc_ext.dblink_open($1::text,$2::text,$3::text) AS value", "OK", named, "dc_hold", orderedSQL))
		heldStmt, err := s.c.PrepareContext(s.p.Ctx, fetchSQL)
		if err != nil {
			s.t.Fatal(err)
		}
		heldRows, err := heldStmt.QueryContext(s.p.Ctx, named, "dc_hold", int64(1))
		if err != nil {
			_ = heldStmt.Close()
			s.t.Fatal(err)
		}
		fixture.ScalarRows(s.t, s.b.PG, heldRows, []string{"i", "payload"}, []string{"INT4", "TEXT"}, [][]any{{int64(1), "one"}}, false)
		if err := heldRows.Close(); err != nil {
			s.t.Fatal(err)
		}
		if err := heldStmt.Close(); err != nil {
			s.t.Fatal(err)
		}
		s.run(cursorRowStep(s, fetchSQL, [][]any{{int64(2), nil}}, named, "dc_hold", int64(1)))
		s.run(connectionText("SELECT dbc_ext.dblink_close($1::text,$2::text) AS value", "OK", named, "dc_hold"))

		// Same cursor spelling on named and default links advance independently with distinct PIDs.
		const pidSQL = "SELECT i, pg_backend_pid() FROM public.dc_rows ORDER BY i"
		s.run(connectionText("SELECT dbc_ext.dblink_open($1::text,$2::text,$3::text) AS value", "OK", named, "dc_shared", pidSQL))
		s.run(connectionText("SELECT dbc_ext.dblink_open($1::text,$2::text) AS value", "OK", "dc_shared", pidSQL))
		s.run(fixture.Select(
			"SELECT * FROM dbc_ext.dblink_fetch($1::text,$2::text,$3::integer) AS r(i integer, pid integer)",
			[]string{"i", "pid"}, []string{"INT4", "INT4"}, [][]any{{int64(1), int64(namedPID)}}, named, "dc_shared", int64(1)))
		s.run(fixture.Select(
			"SELECT * FROM dbc_ext.dblink_fetch($1::text,$2::integer) AS r(i integer, pid integer)",
			[]string{"i", "pid"}, []string{"INT4", "INT4"}, [][]any{{int64(1), int64(defaultPID)}}, "dc_shared", int64(1)))
		s.run(fixture.Select(
			"SELECT * FROM dbc_ext.dblink_fetch($1::text,$2::text,$3::integer) AS r(i integer, pid integer)",
			[]string{"i", "pid"}, []string{"INT4", "INT4"}, [][]any{{int64(2), int64(namedPID)}}, named, "dc_shared", int64(1)))
		s.run(connectionText("SELECT dbc_ext.dblink_close($1::text,$2::text) AS value", "OK", named, "dc_shared"))
		s.run(connectionText("SELECT dbc_ext.dblink_close($1::text) AS value", "OK", "dc_shared"))

		// Deliberately quoted cursor name preserves SQL quotes verbatim.
		const quoted = `"DC Mixed"`
		s.run(connectionText("SELECT dbc_ext.dblink_open($1::text,$2::text,$3::text) AS value", "OK", named, quoted, orderedSQL))
		s.run(cursorRowStep(s, fetchSQL, [][]any{{int64(1), "one"}}, named, quoted, int64(1)))
		s.run(connectionText("SELECT dbc_ext.dblink_close($1::text,$2::text) AS value", "OK", named, quoted))

		// Remote-only typed values: local composite, DateStyle/IntervalStyle without mutating local settings.
		s.exec("CREATE TYPE dbc_ext.dc_pair AS (a integer, b text)")
		s.exec("SET DateStyle TO ISO, MDY")
		s.exec("SET IntervalStyle TO postgres")
		s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "SET", named, "SET DateStyle TO SQL, DMY"))
		s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "SET", named, "SET IntervalStyle TO iso_8601"))
		s.run(connectionText("SELECT dbc_ext.dblink_open($1::text,$2::text,$3::text) AS value", "OK", named, "dc_types",
			"SELECT '(7,alpha)'::text, DATE '2003-02-01', INTERVAL '1 day 2 hours', ''::text, NULL::text"))
		s.run(fixture.Select(
			"SELECT (pair).a AS a, (pair).b AS b, d::text AS dt, iv::text AS iv, empty, absent FROM dbc_ext.dblink_fetch($1::text,$2::text,$3::integer) AS r(pair dbc_ext.dc_pair, d date, iv interval, empty text, absent text)",
			[]string{"a", "b", "dt", "iv", "empty", "absent"},
			[]string{"INT4", "TEXT", "TEXT", "TEXT", "TEXT", "TEXT"},
			[][]any{{int64(7), "alpha", "2003-02-01", "1 day 02:00:00", "", nil}},
			named, "dc_types", int64(1)))
		s.run(connectionText("SELECT dbc_ext.dblink_close($1::text,$2::text) AS value", "OK", named, "dc_types"))
		s.run(connectionSettingText("SELECT current_setting('DateStyle') AS value", "ISO, MDY", s.b.PG))
		s.run(connectionSettingText("SELECT current_setting('IntervalStyle') AS value", "postgres", s.b.PG))

		s.disconnect(new(named), namedPID)
		s.disconnect(nil, defaultPID)
	})
}

func TestReferenceDblinkCursorCounts(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		e := newDblinkQueryEndpoint(s)
		seedCursorRows(e)

		const named = "dc_counts"
		pid := e.open(named)

		const fetchSQL = "SELECT * FROM dbc_ext.dblink_fetch($1::text,$2::text,$3::integer) AS r(i integer, payload text) ORDER BY i"
		// Genuine endpoint SCROLL cursor inside caller-owned transaction.
		s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "BEGIN", named, "BEGIN"))
		s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "DECLARE CURSOR", named,
			"DECLARE dc_scroll SCROLL CURSOR FOR SELECT i, payload FROM public.dc_rows ORDER BY i"))

		// Before-first FETCH 0 returns empty; FETCH 2 advances to row 2; FETCH 0 re-fetches row 2 without motion.
		s.run(cursorRowStep(s, fetchSQL, nil, named, "dc_scroll", int64(0)))
		s.run(cursorRowStep(s, fetchSQL, [][]any{{int64(1), "one"}, {int64(2), nil}}, named, "dc_scroll", int64(2)))
		s.run(cursorRowStep(s, fetchSQL, [][]any{{int64(2), nil}}, named, "dc_scroll", int64(0)))
		// FETCH -1 moves backward to row 1.
		s.run(cursorRowStep(s, fetchSQL, [][]any{{int64(1), "one"}}, named, "dc_scroll", int64(-1)))
		// Advance to row 2, then MinInt32+1 moves back past start returning row 1; next FETCH 1 returns row 1.
		s.run(cursorRowStep(s, fetchSQL, [][]any{{int64(2), nil}}, named, "dc_scroll", int64(1)))
		s.run(cursorRowStep(s, fetchSQL, [][]any{{int64(1), "one"}}, named, "dc_scroll", int64(math.MinInt32+1)))
		s.run(cursorRowStep(s, fetchSQL, [][]any{{int64(1), "one"}}, named, "dc_scroll", int64(1)))

		// Signed-count overflow fails locally before FETCH and does not advance the cursor.
		overflow := fixture.ImplicitError(
			"SELECT * FROM dbc_ext.dblink_fetch('dc_counts','dc_scroll','2147483648'::integer) AS r(i integer, payload text)",
			fixture.Diagnostic{
				Code: "22003", Message: `value "2147483648" is out of range for type integer`, Position: "60",
			})
		overflow.SelectRows = true
		s.run(overflow)
		s.run(cursorRowStep(s, fetchSQL, [][]any{{int64(2), nil}}, named, "dc_scroll", int64(1)))

		// MinInt32 (-2147483648) is sent verbatim as signed base-10 int32; PostgreSQL FETCH grammar rejects it with 42601.
		dblinkQueryError(s, fetchSQL, fixture.Diagnostic{
			Code:    "42601",
			Message: `syntax error at or near "2147483648"`,
			Context: `while fetching from cursor "dc_scroll" on dblink connection named "dc_counts"`,
		}, named, "dc_scroll", int64(math.MinInt32))
		s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "ROLLBACK", named, "ROLLBACK"))

		// NO SCROLL negative fetch fails with 55000 + Hint + fetch Context.
		s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "BEGIN", named, "BEGIN"))
		s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "DECLARE CURSOR", named,
			"DECLARE dc_noscroll NO SCROLL CURSOR FOR SELECT i, payload FROM public.dc_rows ORDER BY i"))
		s.run(cursorRowStep(s, fetchSQL, [][]any{{int64(1), "one"}, {int64(2), nil}}, named, "dc_noscroll", int64(2)))
		dblinkQueryError(s, fetchSQL, fixture.Diagnostic{
			Code:    "55000",
			Message: "cursor can only scan forward",
			Hint:    "Declare it with SCROLL option to enable backward scan.",
			Context: `while fetching from cursor "dc_noscroll" on dblink connection named "dc_counts"`,
		}, named, "dc_noscroll", int64(-1))
		s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "ROLLBACK", named, "ROLLBACK"))

		s.disconnect(new(named), pid)
	})
}

func cursorEndpointState(s *connectionScenario, pid int32, want string) {
	s.t.Helper()
	var state string
	if err := fixture.Admin.QueryRowContext(s.p.Ctx, "SELECT state FROM pg_stat_activity WHERE pid=$1", pid).Scan(&state); err != nil {
		s.t.Fatal("observe endpoint state", pid, err)
	}
	if state != want {
		s.t.Fatalf("endpoint pid %d state = %q, want %q", pid, state, want)
	}
}

func cursorMarkCount(e *dblinkQueryEndpoint, tag string, want int64) {
	e.s.t.Helper()
	e.run(fixture.Select("SELECT count(*) AS n FROM public.dc_marks WHERE tag=$1",
		[]string{"n"}, []string{"INT8"}, [][]any{{want}}, tag))
}

func TestReferenceDblinkCursorOwnership(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		e := newDblinkQueryEndpoint(s)
		seedCursorRows(e)
		e.run(fixture.Exec("CREATE TABLE public.dc_marks(tag text PRIMARY KEY)", 0))
		e.run(fixture.Exec("GRANT SELECT, INSERT ON public.dc_marks TO "+dblinkQueryReader, 0))
		e.run(fixture.Exec("CREATE TABLE public.dc_deferred(id integer CONSTRAINT dc_deferred_key UNIQUE DEFERRABLE INITIALLY DEFERRED)", 0))
		e.run(fixture.Exec("INSERT INTO public.dc_deferred VALUES (1)", 1))
		e.run(fixture.Exec("GRANT SELECT, INSERT ON public.dc_deferred TO "+dblinkQueryReader, 0))

		const named = "dc_owner"
		pid := e.open(named)
		const orderedSQL = "SELECT i, payload FROM public.dc_rows ORDER BY i"
		const fetchSQL = "SELECT * FROM dbc_ext.dblink_fetch($1::text,$2::text,$3::integer) AS r(i integer, payload text) ORDER BY i"

		// Helper opens two cursors; first close keeps txn open, final close commits marker.
		s.run(connectionText("SELECT dbc_ext.dblink_open($1::text,$2::text,$3::text) AS value", "OK", named, "c1", orderedSQL))
		s.run(connectionText("SELECT dbc_ext.dblink_open($1::text,$2::text,$3::text) AS value", "OK", named, "c2", orderedSQL))
		s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "INSERT 0 1", named, "INSERT INTO public.dc_marks VALUES ('helper_m1')"))
		cursorMarkCount(e, "helper_m1", 0)
		cursorEndpointState(s, pid, "idle in transaction")

		s.run(connectionText("SELECT dbc_ext.dblink_close($1::text,$2::text) AS value", "OK", named, "c1"))
		cursorMarkCount(e, "helper_m1", 0)
		cursorEndpointState(s, pid, "idle in transaction")
		s.run(cursorRowStep(s, fetchSQL, [][]any{{int64(1), "one"}}, named, "c2", int64(1)))

		s.run(connectionText("SELECT dbc_ext.dblink_close($1::text,$2::text) AS value", "OK", named, "c2"))
		cursorMarkCount(e, "helper_m1", 1)
		cursorEndpointState(s, pid, "idle")

		// Caller-owned BEGIN is never committed by closing helper cursors.
		s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "BEGIN", named, "BEGIN"))
		s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "INSERT 0 1", named, "INSERT INTO public.dc_marks VALUES ('caller_m1')"))
		s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "DECLARE CURSOR", named, "DECLARE caller_cur CURSOR FOR SELECT 101"))
		s.run(connectionText("SELECT dbc_ext.dblink_open($1::text,$2::text,$3::text) AS value", "OK", named, "h1", orderedSQL))
		s.run(cursorRowStep(s, fetchSQL, [][]any{{int64(1), "one"}}, named, "h1", int64(1)))
		s.run(connectionText("SELECT dbc_ext.dblink_close($1::text,$2::text) AS value", "OK", named, "h1"))
		cursorMarkCount(e, "caller_m1", 0)
		cursorEndpointState(s, pid, "idle in transaction")
		s.run(fixture.Select(
			"SELECT * FROM dbc_ext.dblink_fetch($1::text,$2::text,$3::integer) AS r(v integer)",
			[]string{"v"}, []string{"INT4"}, [][]any{{int64(101)}}, named, "caller_cur", int64(1)))
		s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "ROLLBACK", named, "ROLLBACK"))
		cursorMarkCount(e, "caller_m1", 0)
		cursorEndpointState(s, pid, "idle")

		// Local transaction rollback does not close or alter remote cursor ownership.
		s.exec("BEGIN")
		s.run(connectionText("SELECT dbc_ext.dblink_open($1::text,$2::text,$3::text) AS value", "OK", named, "loc_c", orderedSQL))
		s.exec("ROLLBACK")
		s.run(cursorRowStep(s, fetchSQL, [][]any{{int64(1), "one"}}, named, "loc_c", int64(1)))
		s.run(connectionText("SELECT dbc_ext.dblink_close($1::text,$2::text) AS value", "OK", named, "loc_c"))
		cursorEndpointState(s, pid, "idle")

		// Failed DECLARE aborts the remote transaction; explicit ROLLBACK recovers the same PID.
		dblinkQueryError(s, "SELECT dbc_ext.dblink_open($1::text,$2::text,$3::text) AS value", fixture.Diagnostic{
			Code: "42P01", Message: `relation "dc_missing_rel" does not exist`,
			Context: `while opening cursor "bad_c" on dblink connection named "dc_owner"`,
		}, named, "bad_c", "SELECT * FROM dc_missing_rel")
		cursorEndpointState(s, pid, "idle in transaction (aborted)")
		dblinkQueryError(s, "SELECT dbc_ext.dblink_close($1::text,$2::text) AS value", fixture.Diagnostic{
			Code: "25P02", Message: "current transaction is aborted, commands ignored until end of transaction block",
			Context: `while closing cursor "bad_c" on dblink connection named "dc_owner"`,
		}, named, "bad_c")
		s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "ROLLBACK", named, "ROLLBACK"))
		cursorEndpointState(s, pid, "idle")
		s.run(connectionText("SELECT dbc_ext.dblink_open($1::text,$2::text,$3::text) AS value", "OK", named, "rec_c", orderedSQL))
		s.run(connectionText("SELECT dbc_ext.dblink_close($1::text,$2::text) AS value", "OK", named, "rec_c"))
		cursorEndpointState(s, pid, "idle")

		// Explicit ROLLBACK + new caller BEGIN clears prior helper ownership so closing a new cursor never commits it.
		s.run(connectionText("SELECT dbc_ext.dblink_open($1::text,$2::text,$3::text) AS value", "OK", named, "stale_c", orderedSQL))
		s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "ROLLBACK", named, "ROLLBACK"))
		s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "BEGIN", named, "BEGIN"))
		s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "INSERT 0 1", named, "INSERT INTO public.dc_marks VALUES ('after_reset')"))
		s.run(connectionText("SELECT dbc_ext.dblink_open($1::text,$2::text,$3::text) AS value", "OK", named, "after_c", orderedSQL))
		s.run(connectionText("SELECT dbc_ext.dblink_close($1::text,$2::text) AS value", "OK", named, "after_c"))
		cursorMarkCount(e, "after_reset", 0)
		cursorEndpointState(s, pid, "idle in transaction")
		s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "ROLLBACK", named, "ROLLBACK"))
		cursorEndpointState(s, pid, "idle")

		// Deferred COMMIT failure on last helper close: XX000, no wrapper Context, no demotion on false.
		s.run(connectionText("SELECT dbc_ext.dblink_open($1::text,$2::text,$3::text) AS value", "OK", named, "def_c", orderedSQL))
		s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "INSERT 0 1", named, "INSERT INTO public.dc_deferred VALUES (1)"))
		dblinkQueryError(s, "SELECT dbc_ext.dblink_close($1::text,$2::text,$3::boolean) AS value", fixture.Diagnostic{
			Code:    "XX000",
			Message: "commit error: ERROR:  duplicate key value violates unique constraint \"dc_deferred_key\"\nDETAIL:  Key (id)=(1) already exists.",
		}, named, "def_c", false)
		e.run(fixture.Select("SELECT count(*) AS n FROM public.dc_deferred", []string{"n"}, []string{"INT8"}, [][]any{{int64(1)}}))
		cursorEndpointState(s, pid, "idle")

		// Active async flight on same link blocks each cursor operation with 08006 + phase Context.
		for _, tc := range []struct {
			q       string
			context string
			args    []any
		}{
			{
				"SELECT dbc_ext.dblink_open($1::text,$2::text,$3::text) AS value",
				`while opening cursor "overlap_c" on dblink connection named "dc_owner"`,
				[]any{named, "overlap_c", orderedSQL},
			},
			{
				fetchSQL,
				`while fetching from cursor "overlap_c" on dblink connection named "dc_owner"`,
				[]any{named, "overlap_c", int64(1)},
			},
			{
				"SELECT dbc_ext.dblink_close($1::text,$2::text) AS value",
				`while closing cursor "overlap_c" on dblink connection named "dc_owner"`,
				[]any{named, "overlap_c"},
			},
		} {
			holder, holderPID := asyncHoldAdvisoryLock(s, e, 72594721)
			defer holder.Rollback()
			s.run(fixture.Select(dblinkAsyncSendSQL, []string{"value"}, []string{"INT4"}, [][]any{{int64(1)}},
				named, "SELECT 1 FROM (SELECT pg_catalog.pg_advisory_xact_lock(72594721::bigint)) _"))
			asyncAwaitAdvisoryWait(s, s.p.Ctx, e, pid, holderPID)
			dblinkQueryError(s, tc.q, fixture.Diagnostic{
				Code: "08006", Message: "another command is already in progress", Context: tc.context,
			}, tc.args...)
			if err := holder.Rollback(); err != nil {
				s.t.Fatal(err)
			}
			s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, [][]any{{int64(1)}}, named))
			s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, nil, named))
		}

		// Disconnecting with an unclosed helper cursor rolls back its sentinel and removes the PID.
		s.run(connectionText("SELECT dbc_ext.dblink_open($1::text,$2::text,$3::text) AS value", "OK", named, "unclosed_c", orderedSQL))
		s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "INSERT 0 1", named, "INSERT INTO public.dc_marks VALUES ('abandoned_m1')"))
		s.disconnect(new(named), pid)
		cursorMarkCount(e, "abandoned_m1", 0)
	})
}
