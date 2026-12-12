package reference_test

import (
	"context"
	"database/sql"
	"fmt"
	"runtime"
	"testing"
	"time"

	"stuntgres/reference/fixture"
)

const (
	dblinkAsyncLockKey = 72594711
	dblinkAsyncSendSQL = "SELECT dbc_ext.dblink_send_query($1::text,$2::text) AS value"
	dblinkAsyncBusySQL = "SELECT dbc_ext.dblink_is_busy($1::text) AS value"
	dblinkAsyncCancSQL = "SELECT dbc_ext.dblink_cancel_query($1::text) AS value"
	dblinkAsyncGetOne  = "SELECT * FROM dbc_ext.dblink_get_result($1::text) AS r(n integer)"
	dblinkAsyncGetFlag = "SELECT * FROM dbc_ext.dblink_get_result($1::text,$2::boolean) AS r(n integer)"
)

var (
	dblinkAsyncBusyNotice = fixture.Diagnostic{Code: "00000", Message: "could not send query: another command is already in progress"}
	dblinkAsyncLostNotice = fixture.Diagnostic{Code: "00000", Message: "could not send query: no connection to the server"}
	dblinkAsyncBusyError  = fixture.Diagnostic{Code: "XX000", Message: "could not send query: another command is already in progress"}
)

func asyncHoldAdvisoryLock(s *connectionScenario, e *dblinkQueryEndpoint, key int64) (*sql.Tx, int32) {
	s.t.Helper()
	holder, err := e.db.BeginTx(s.p.Ctx, nil)
	if err != nil {
		s.t.Fatal("begin async lock holder", err)
	}
	var holderPID int32
	var locked any
	if err := holder.QueryRowContext(s.p.Ctx, "SELECT pg_backend_pid(), pg_catalog.pg_advisory_xact_lock($1::bigint)", key).Scan(&holderPID, &locked); err != nil {
		_ = holder.Rollback()
		s.t.Fatal("hold async advisory lock", err)
	}
	return holder, holderPID
}

func asyncAwaitAdvisoryWait(s *connectionScenario, ctx context.Context, e *dblinkQueryEndpoint, pid, holderPID int32) {
	s.t.Helper()
	for {
		var waiting int32
		err := fixture.Admin.QueryRowContext(ctx, `SELECT pid FROM pg_stat_activity
			WHERE pid=$1 AND datname=$2 AND usename=$3
			AND wait_event_type='Lock' AND wait_event='advisory'
			AND $4::integer=ANY(pg_blocking_pids(pid))`,
			pid, e.database, dblinkQueryReader, holderPID).Scan(&waiting)
		if err == nil {
			return
		}
		if err != sql.ErrNoRows {
			s.t.Fatal("observe blocked async query", err)
		}
		if err := ctx.Err(); err != nil {
			s.t.Fatal("async query did not enter advisory lock wait", pid, err)
		}
		runtime.Gosched()
	}
}

func asyncAwaitNotBusy(s *connectionScenario, ctx context.Context, name string) {
	s.t.Helper()
	for {
		var busy int
		if err := s.c.QueryRowContext(ctx, dblinkAsyncBusySQL, name).Scan(&busy); err != nil {
			s.t.Fatal("poll dblink_is_busy", err)
		}
		if busy == 0 {
			return
		}
		if err := ctx.Err(); err != nil {
			s.t.Fatal("dblink_is_busy remained busy", name, err)
		}
		runtime.Gosched()
	}
}

func asyncAwaitCallerGetResult(s *connectionScenario, ctx context.Context, callerPID int32) {
	s.t.Helper()
	for {
		var active int32
		err := fixture.Admin.QueryRowContext(ctx, `SELECT pid FROM pg_stat_activity
			WHERE pid=$1 AND state='active' AND query LIKE '%dblink_get_result%'`, callerPID).Scan(&active)
		if err == nil {
			return
		}
		if err != sql.ErrNoRows {
			s.t.Fatal("observe caller dblink_get_result", err)
		}
		if err := ctx.Err(); err != nil {
			s.t.Fatal("caller dblink_get_result did not become active", callerPID, err)
		}
		runtime.Gosched()
	}
}

func asyncBlockedWriteSQL(table, tag string, key int64) string {
	return fmt.Sprintf(
		"WITH ins AS (INSERT INTO %s VALUES ('%s') RETURNING 1) SELECT pg_catalog.pg_advisory_xact_lock(%d::bigint) FROM ins",
		table, tag, key,
	)
}

func TestReferenceDblinkAsyncLifecycle(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		e := newDblinkQueryEndpoint(s)
		e.grantRead()
		e.run(fixture.Exec("CREATE TABLE public.dba_writes(tag text)", 0))
		e.run(fixture.Exec("GRANT SELECT, INSERT ON public.dba_writes TO "+dblinkQueryReader, 0))

		const name = "dba_life"
		const namedContext = `while executing query on dblink connection named "dba_life"`
		pid := e.open(name)

		// Idle operations on an open named handle.
		s.run(s.asyncInt4(dblinkAsyncBusySQL, int64(0), name))
		s.run(connectionText(dblinkAsyncCancSQL, "OK", name))
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, nil, name))
		s.run(fixture.Select(dblinkAsyncGetFlag, []string{"n"}, []string{"INT4"}, nil, name, false))

		ctx, cancel := context.WithTimeout(s.p.Ctx, fixture.Liveness)
		defer cancel()
		holder, holderPID := asyncHoldAdvisoryLock(s, e, dblinkAsyncLockKey)
		defer func() { _ = holder.Rollback() }()

		blockedWrite := asyncBlockedWriteSQL("public.dba_writes", "canceled_write", dblinkAsyncLockKey)
		canceledDiag := fixture.Diagnostic{
			Code: "57014", Message: "canceling statement due to user request", Context: namedContext,
		}

		// Phase 1: blocked write+lock -> busy -> overlapping send reject -> cancel -> drain error + sentinel -> reuse.
		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name, blockedWrite))
		asyncAwaitAdvisoryWait(s, ctx, e, pid, holderPID)
		s.run(s.asyncInt4(dblinkAsyncBusySQL, int64(1), name))

		dblinkQueryNotice(s, s.asyncInt4(dblinkAsyncSendSQL, int64(0), name, "SELECT 1"), dblinkAsyncBusyNotice)
		s.run(s.asyncInt4(dblinkAsyncBusySQL, int64(1), name))

		s.run(connectionText(dblinkAsyncCancSQL, "OK", name))
		asyncAwaitNotBusy(s, ctx, name)
		s.run(s.asyncInt4(dblinkAsyncBusySQL, int64(0), name))

		// Independent observer verifies no canceled writes leaked.
		e.run(fixture.Select("SELECT count(*) AS n FROM public.dba_writes WHERE tag='canceled_write'",
			[]string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))

		// First get_result delivers the 57014 cancellation error.
		dblinkQueryError(s, dblinkAsyncGetOne, canceledDiag, name)

		// Final empty sentinel transitions handle back to idle.
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, nil, name))

		// Handle reuse preserves the exact same backend PID.
		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name, "SELECT pg_backend_pid()"))
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, [][]any{{int64(pid)}}, name))
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, nil, name))

		// Phase 2: canceled flight with pre-error-drain send rejection + fail_on_error = false NOTICE 57014 + sentinel + reuse.
		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name, blockedWrite))
		asyncAwaitAdvisoryWait(s, ctx, e, pid, holderPID)
		s.run(s.asyncInt4(dblinkAsyncBusySQL, int64(1), name))
		s.run(connectionText(dblinkAsyncCancSQL, "OK", name))
		asyncAwaitNotBusy(s, ctx, name)
		e.run(fixture.Select("SELECT count(*) AS n FROM public.dba_writes WHERE tag='canceled_write'",
			[]string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))

		canceledBusyNotice := fixture.Diagnostic{
			Code:    "00000",
			Message: "could not send query: ERROR:  canceling statement due to user request\nanother command is already in progress",
		}

		// Before draining the canceled error result, overlapping send still rejects.
		dblinkQueryNotice(s, s.asyncInt4(dblinkAsyncSendSQL, int64(0), name, "SELECT 1"), canceledBusyNotice)
		dblinkQueryNotice(s, fixture.Select(dblinkAsyncGetFlag, []string{"n"}, []string{"INT4"}, nil, name, false), canceledDiag)
		start := len(*s.notices)
		s.run(fixture.Select(dblinkAsyncGetFlag, []string{"n"}, []string{"INT4"}, nil, name, false))
		if len(*s.notices) != start {
			s.t.Fatal("final sentinel emitted unexpected notice", (*s.notices)[start:])
		}
		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name, "SELECT pg_backend_pid()"))
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, [][]any{{int64(pid)}}, name))
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, nil, name))

		// Phase 2b: canceled flight with pre-sentinel send rejection after draining 57014.
		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name, blockedWrite))
		asyncAwaitAdvisoryWait(s, ctx, e, pid, holderPID)
		s.run(connectionText(dblinkAsyncCancSQL, "OK", name))
		asyncAwaitNotBusy(s, ctx, name)
		dblinkQueryError(s, dblinkAsyncGetOne, canceledDiag, name)
		dblinkQueryNotice(s, s.asyncInt4(dblinkAsyncSendSQL, int64(0), name, "SELECT 1"), canceledBusyNotice)
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, nil, name))
		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name, "SELECT pg_backend_pid()"))
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, [][]any{{int64(pid)}}, name))
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, nil, name))

		// Phase 2c: overlapping synchronous dblink on a completed, undrained async flight rejects with XX000.
		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name, "SELECT 42"))
		asyncAwaitNotBusy(s, ctx, name)
		dblinkQueryError(s, "SELECT * FROM dbc_ext.dblink($1::text,$2::text) AS r(n integer)", dblinkAsyncBusyError, name, "SELECT 1")
		s.run(s.asyncInt4(dblinkAsyncBusySQL, int64(0), name))
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, nil, name))
		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name, "SELECT pg_backend_pid()"))
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, [][]any{{int64(pid)}}, name))
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, nil, name))

		// Phase 3: local cancellation of a blocked dblink_get_result leaves remote flight & handle intact.
		var callerPID int32
		if s.b.PG {
			if err := s.c.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&callerPID); err != nil {
				s.t.Fatal("observe caller backend", err)
			}
		}
		blockedSelect := fmt.Sprintf("SELECT 99 FROM (SELECT pg_catalog.pg_advisory_xact_lock(%d::bigint)) x", dblinkAsyncLockKey)
		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name, blockedSelect))
		asyncAwaitAdvisoryWait(s, ctx, e, pid, holderPID)

		callerCtx, cancelCaller := context.WithCancel(ctx)
		defer cancelCaller()
		var stmt *sql.Stmt
		if s.prepared {
			var err error
			stmt, err = s.c.PrepareContext(ctx, dblinkAsyncGetOne)
			if err != nil {
				s.t.Fatal("prepare blocked dblink_get_result", err)
			}
		}
		done := make(chan error, 1)
		go func() {
			defer close(done)
			var n int64
			var err error
			if stmt != nil {
				err = stmt.QueryRowContext(callerCtx, name).Scan(&n)
				_ = stmt.Close()
			} else {
				err = s.c.QueryRowContext(callerCtx, dblinkAsyncGetOne, name).Scan(&n)
			}
			done <- err
		}()
		defer func() {
			cancelCaller()
			_ = holder.Rollback()
			select {
			case <-done:
			case <-time.After(fixture.Liveness):
				s.t.Error("blocked dblink_get_result did not exit during cleanup")
			}
		}()

		if s.b.PG {
			asyncAwaitCallerGetResult(s, ctx, callerPID)
			var signaled bool
			if err := fixture.Admin.QueryRowContext(ctx, "SELECT pg_cancel_backend($1)", callerPID).Scan(&signaled); err != nil || !signaled {
				s.t.Fatal("cancel caller dblink_get_result", signaled, err)
			}
		} else {
			runtime.Gosched()
			cancelCaller()
		}
		s.assertCanceledDblinkQuery(ctx, done)

		// Remote query is still running; releasing the lock allows normal drain.
		s.run(s.asyncInt4(dblinkAsyncBusySQL, int64(1), name))
		if err := holder.Rollback(); err != nil {
			s.t.Fatal("release advisory lock", err)
		}
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, [][]any{{int64(99)}}, name))
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, nil, name))

		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name, "SELECT pg_backend_pid()"))
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, [][]any{{int64(pid)}}, name))
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, nil, name))
		s.disconnect(new(name), pid)
	})
}

func TestReferenceDblinkAsyncMultiCommand(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		e := newDblinkQueryEndpoint(s)
		e.grantRead()
		const name = "dba_multi"
		const namedContext = `while executing query on dblink connection named "dba_multi"`
		pid := e.open(name)

		// Ordered multi-command batch: tuple, CREATE TABLE, INSERT, ordered tuple, empty tuple, sentinel.
		batch := "SELECT 1, 'a'::text; CREATE TEMP TABLE dba_tmp(k integer); INSERT INTO dba_tmp VALUES (42), (7); SELECT k FROM dba_tmp ORDER BY k; SELECT 1 WHERE false"
		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name, batch))
		s.run(fixture.Select("SELECT * FROM dbc_ext.dblink_get_result($1::text) AS r(n integer,label text)",
			[]string{"n", "label"}, []string{"INT4", "TEXT"}, [][]any{{int64(1), "a"}}, name))
		s.run(connectionText("SELECT * FROM dbc_ext.dblink_get_result($1::text) AS r(value text)", "CREATE TABLE", name))
		s.run(connectionText("SELECT * FROM dbc_ext.dblink_get_result($1::text) AS r(value text)", "INSERT 0 2", name))
		s.run(fixture.Select("SELECT * FROM dbc_ext.dblink_get_result($1::text) AS r(k integer)",
			[]string{"k"}, []string{"INT4"}, [][]any{{int64(7)}, {int64(42)}}, name))
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, nil, name))
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, nil, name))

		// Multi-command error stops before statement 3.
		division := fixture.Diagnostic{Code: "22012", Message: "division by zero", Context: namedContext}
		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name, "SELECT 1; SELECT 1/0; INSERT INTO dba_tmp VALUES (999)"))
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, [][]any{{int64(1)}}, name))
		dblinkQueryError(s, dblinkAsyncGetOne, division, name)
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, nil, name))
		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name, "SELECT count(*) FROM dba_tmp WHERE k=999"))
		s.run(fixture.Select("SELECT * FROM dbc_ext.dblink_get_result($1::text) AS r(n bigint)",
			[]string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}, name))
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, nil, name))

		// Mid-query error with fail_on_error = false emits NOTICE + 0 rows (no partial tuple prefix).
		const interrupted = "SELECT CASE WHEN k=1 THEN 7 ELSE 1/(k-k) END FROM generate_series(1,2) k"
		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name, interrupted))
		dblinkQueryNotice(s, fixture.Select(dblinkAsyncGetFlag, []string{"n"}, []string{"INT4"}, nil, name, false), division)
		s.run(fixture.Select(dblinkAsyncGetFlag, []string{"n"}, []string{"INT4"}, nil, name, false))

		// Empty / comment-only SQL produces 08006 (ERROR or NOTICE + 0 rows), then sentinel.
		emptyDiag := fixture.Diagnostic{
			Code: "08006", Message: "could not obtain message string for remote error", Context: namedContext,
		}
		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name, "/* empty async command */"))
		dblinkQueryError(s, dblinkAsyncGetOne, emptyDiag, name)
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, nil, name))

		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name, "/* empty async command */"))
		dblinkQueryNotice(s, fixture.Select(dblinkAsyncGetFlag, []string{"n"}, []string{"INT4"}, nil, name, false), emptyDiag)
		s.run(fixture.Select(dblinkAsyncGetFlag, []string{"n"}, []string{"INT4"}, nil, name, false))

		// Typed record checks: local shape/codec/typmod/domain/command errors are always ERROR even when fail_on_error = false.
		arity := fixture.Diagnostic{Code: "42804", Message: "remote query result rowtype does not match the specified FROM clause rowtype"}
		for _, q := range []string{"SELECT 1, 2", "SELECT 1, 2 WHERE false"} {
			s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name, q))
			dblinkQueryError(s, dblinkAsyncGetFlag, arity, name, false)
			s.run(fixture.Select(dblinkAsyncGetFlag, []string{"n"}, []string{"INT4"}, nil, name, false))
		}

		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name, "SELECT 'bad-int'::text"))
		dblinkQueryError(s, dblinkAsyncGetFlag, fixture.Diagnostic{
			Code: "22P02", Message: `invalid input syntax for type integer: "bad-int"`,
		}, name, false)
		s.run(fixture.Select(dblinkAsyncGetFlag, []string{"n"}, []string{"INT4"}, nil, name, false))

		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name, "SELECT 'abcd'::text"))
		dblinkQueryError(s, "SELECT v FROM dbc_ext.dblink_get_result($1::text,$2::boolean) AS r(v varchar(3))",
			fixture.Diagnostic{Code: "22001", Message: "value too long for type character varying(3)"}, name, false)
		s.run(fixture.Select(dblinkAsyncGetFlag, []string{"n"}, []string{"INT4"}, nil, name, false))

		s.exec("CREATE DOMAIN dbc_ext.dba_required AS integer NOT NULL")
		s.exec("SET search_path TO dbc_ext, public")
		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name, "SELECT n,v FROM (VALUES (1,23),(2,NULL::int)) AS r(n,v) ORDER BY n"))
		dblinkQueryError(s, "SELECT n FROM dbc_ext.dblink_get_result($1::text,$2::boolean) AS r(n integer,v dba_required) LIMIT 1",
			fixture.Diagnostic{Code: "23502", Message: "domain dba_required does not allow null values", Schema: "dbc_ext", DataType: "dba_required"},
			name, false)
		s.run(fixture.Select(dblinkAsyncGetFlag, []string{"n"}, []string{"INT4"}, nil, name, false))
		s.exec("RESET search_path")

		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name, "SET application_name = 'dba_cmd'"))
		dblinkQueryError(s, dblinkAsyncGetFlag, fixture.Diagnostic{
			Code:    "42804",
			Message: "function return row and query-specified return row do not match",
			Detail:  "Returned type text at ordinal position 1, but query expects integer.",
		}, name, false)
		s.run(fixture.Select(dblinkAsyncGetFlag, []string{"n"}, []string{"INT4"}, nil, name, false))

		// Target-list tuple call without column definition list rejects with 0A000.
		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name, "SELECT 1"))
		dblinkQueryError(s, "SELECT dbc_ext.dblink_get_result($1::text)::text AS value",
			fixture.Diagnostic{Code: "0A000", Message: "function returning record called in context that cannot accept type record"}, name)
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, nil, name))

		// Remote DateStyle / IntervalStyle apply to remote text conversion without mutating local settings.
		s.exec("SET DateStyle TO ISO, MDY")
		s.exec("SET IntervalStyle TO postgres")
		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name, "SET DateStyle TO SQL, DMY; SET IntervalStyle TO iso_8601"))
		s.run(connectionText("SELECT * FROM dbc_ext.dblink_get_result($1::text) AS r(value text)", "SET", name))
		s.run(connectionText("SELECT * FROM dbc_ext.dblink_get_result($1::text) AS r(value text)", "SET", name))
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, nil, name))

		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name,
			"SELECT DATE '2003-02-01', INTERVAL '1 day 2 hours', current_setting('DateStyle'), current_setting('IntervalStyle')"))
		s.run(fixture.Select(
			"SELECT d::text AS d,iv::text AS iv,ds,isv FROM dbc_ext.dblink_get_result($1::text) AS r(d date,iv interval,ds text,isv text)",
			[]string{"d", "iv", "ds", "isv"}, []string{"TEXT", "TEXT", "TEXT", "TEXT"},
			[][]any{{"2003-02-01", "1 day 02:00:00", "SQL, DMY", "iso_8601"}}, name))
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, nil, name))
		s.run(connectionSettingText("SELECT current_setting('DateStyle') AS value", "ISO, MDY", s.b.PG))
		s.run(connectionSettingText("SELECT current_setting('IntervalStyle') AS value", "postgres", s.b.PG))

		// Terminated backend: 57P01 on 1st get_result, 08006 lost-session on 2nd, sentinel on 3rd,
		// then cancel_query returns text (not ERROR) and send_query returns 0 + NOTICE.
		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name, dblinkQueryTerminate))
		dblinkQueryError(s, "SELECT * FROM dbc_ext.dblink_get_result($1::text) AS r(done boolean)",
			fixture.Diagnostic{
				Code:    "57P01",
				Message: "terminating connection due to administrator command",
				Context: namedContext,
			}, name)
		dblinkQueryError(s, "SELECT * FROM dbc_ext.dblink_get_result($1::text) AS r(done boolean)",
			dblinkQueryLost(`dblink connection named "dba_multi"`), name)
		s.run(fixture.Select("SELECT * FROM dbc_ext.dblink_get_result($1::text) AS r(done boolean)",
			[]string{"done"}, []string{"BOOL"}, nil, name))
		connectionGone(s.t, s.p.Ctx, pid)

		s.run(connectionText(dblinkAsyncCancSQL, "connection not open", name))
		dblinkQueryNotice(s, s.asyncInt4(dblinkAsyncSendSQL, int64(0), name, "SELECT 1"), dblinkAsyncLostNotice)
		s.disconnect(new(name), pid)
	})
}
