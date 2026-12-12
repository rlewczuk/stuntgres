package reference_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"runtime"
	"testing"
	"time"

	"stuntgres/reference/fixture"
)

const dblinkCursorLockKey = 72594731

func cursorAwaitFetchLock(s *connectionScenario, ctx context.Context, e *dblinkQueryEndpoint, done <-chan error, pid, holderPID int32) {
	s.t.Helper()
	for {
		select {
		case err := <-done:
			s.t.Fatal("dblink_fetch finished before endpoint lock wait", err)
		default:
		}
		var waiting int32
		err := fixture.Admin.QueryRowContext(ctx, `SELECT pid FROM pg_stat_activity
			WHERE pid=$1 AND datname=$2 AND usename=$3
			AND wait_event_type='Lock' AND wait_event='advisory' AND query LIKE 'FETCH %'
			AND $4::integer=ANY(pg_blocking_pids(pid))`,
			pid, e.database, dblinkQueryReader, holderPID).Scan(&waiting)
		if err == nil {
			return
		}
		if err != sql.ErrNoRows {
			s.t.Fatal("observe blocked cursor fetch", err)
		}
		if err := ctx.Err(); err != nil {
			s.t.Fatal("cursor fetch did not enter advisory lock wait", pid, err)
		}
		runtime.Gosched()
	}
}

func cursorAwaitCallerWait(s *connectionScenario, ctx context.Context, callerPID int32) {
	s.t.Helper()
	for {
		var waitEvent string
		err := fixture.Admin.QueryRowContext(ctx,
			"SELECT coalesce(wait_event,'') FROM pg_stat_activity WHERE pid=$1", callerPID).Scan(&waitEvent)
		if err == nil && waitEvent == "DblinkGetResult" {
			return
		}
		if err != nil && err != sql.ErrNoRows {
			s.t.Fatal("observe caller DblinkGetResult wait", err)
		}
		if err := ctx.Err(); err != nil {
			s.t.Fatal("caller did not enter DblinkGetResult wait", callerPID, err)
		}
		runtime.Gosched()
	}
}

func startCursorFetchWorker(s *connectionScenario, ctx, callCtx context.Context, name, cur string, failOnError bool) <-chan error {
	s.t.Helper()
	const q = "SELECT * FROM dbc_ext.dblink_fetch($1::text,$2::text,$3::integer,$4::boolean) AS r(k integer, v integer)"
	var stmt *sql.Stmt
	if s.prepared {
		var err error
		stmt, err = s.c.PrepareContext(ctx, q)
		if err != nil {
			s.t.Fatal("prepare blocked cursor fetch", err)
		}
	}
	done := make(chan error, 1)
	go func() {
		defer close(done)
		var rows *sql.Rows
		var err error
		if stmt != nil {
			rows, err = stmt.QueryContext(callCtx, name, cur, int64(1), failOnError)
		} else {
			rows, err = s.c.QueryContext(callCtx, q, name, cur, int64(1), failOnError)
		}
		if err == nil {
			for rows.Next() {
				var k, v int64
				if scanErr := rows.Scan(&k, &v); scanErr != nil {
					err = scanErr
					break
				}
			}
			if err == nil {
				err = rows.Err()
			}
			_ = rows.Close()
		}
		if stmt != nil {
			_ = stmt.Close()
		}
		done <- err
	}()
	return done
}

func TestReferenceDblinkCursorCancellation(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		e := newDblinkQueryEndpoint(s)
		const named = "dc_cancel"
		pid := e.open(named)

		ctx, cancel := context.WithTimeout(s.p.Ctx, fixture.Liveness)
		defer cancel()

		rowLockSQL := fmt.Sprintf(
			"SELECT k, CASE WHEN k=2 THEN (SELECT 1 FROM (SELECT pg_catalog.pg_advisory_xact_lock(%d::bigint)) _) ELSE k END FROM generate_series(1,3) k",
			dblinkCursorLockKey)
		const openSQL = "SELECT dbc_ext.dblink_open($1::text,$2::text,$3::text) AS value"
		const fetchOne = "SELECT * FROM dbc_ext.dblink_fetch($1::text,$2::text,$3::integer) AS r(k integer, v integer)"

		// 1. Pre-canceled native call returns ordinary context.Canceled without moving the cursor.
		s.run(connectionText(openSQL, "OK", named, "c_pre", rowLockSQL))
		s.run(fixture.Select(fetchOne, []string{"k", "v"}, []string{"INT4", "INT4"}, [][]any{{int64(1), int64(1)}}, named, "c_pre", int64(1)))
		if !s.b.PG {
			preCtx, preCancel := context.WithCancel(ctx)
			preCancel()
			rows, err := s.c.QueryContext(preCtx, fetchOne, named, "c_pre", int64(1))
			if rows != nil {
				_ = rows.Close()
			}
			fixture.LexicalOrdinary(s.t, err, context.Canceled)
		}
		s.run(connectionText("SELECT dbc_ext.dblink_close($1::text,$2::text) AS value", "OK", named, "c_pre"))

		// 2. Endpoint-side pg_cancel_backend on blocked FETCH with fail_on_error=true and false.
		for _, failOnError := range []bool{true, false} {
			cur := fmt.Sprintf("c_end_%t", failOnError)
			s.run(connectionText(openSQL, "OK", named, cur, rowLockSQL))
			s.run(fixture.Select(fetchOne, []string{"k", "v"}, []string{"INT4", "INT4"}, [][]any{{int64(1), int64(1)}}, named, cur, int64(1)))

			holder, holderPID := asyncHoldAdvisoryLock(s, e, dblinkCursorLockKey)
			noticeStart := len(*s.notices)
			done := startCursorFetchWorker(s, ctx, ctx, named, cur, failOnError)
			defer func(h *sql.Tx, ch <-chan error) {
				_ = h.Rollback()
				select {
				case <-ch:
				case <-time.After(fixture.Liveness):
				}
			}(holder, done)

			cursorAwaitFetchLock(s, ctx, e, done, pid, holderPID)
			var signaled bool
			if err := fixture.Admin.QueryRowContext(ctx, "SELECT pg_cancel_backend($1)", pid).Scan(&signaled); err != nil || !signaled {
				s.t.Fatal("cancel endpoint fetch", signaled, err)
			}
			var gotErr error
			select {
			case gotErr = <-done:
			case <-ctx.Done():
				s.t.Fatal("blocked fetch did not exit after endpoint cancel", ctx.Err())
			}
			if err := holder.Rollback(); err != nil {
				s.t.Fatal(err)
			}
			want := fixture.Diagnostic{
				Code: "57014", Message: "canceling statement due to user request",
				Context: fmt.Sprintf(`while fetching from cursor "%s" on dblink connection named "%s"`, cur, named),
			}
			if failOnError {
				want.Severity, want.SeverityUnlocalized = "ERROR", "ERROR"
				fixture.AssertDiagnostic(s.t, gotErr, &want)
				if len((*s.notices)[noticeStart:]) != 0 {
					s.t.Fatalf("fail_on_error=true emitted notice: %#v", (*s.notices)[noticeStart:])
				}
			} else {
				if gotErr != nil {
					s.t.Fatalf("fail_on_error=false returned error %v", gotErr)
				}
				want.Severity, want.SeverityUnlocalized = "NOTICE", "NOTICE"
				got := fixture.NoticeWitnesses(s.t, s.b.PG, (*s.notices)[noticeStart:], want)
				if len(got) != 1 || got[0] != want {
					s.t.Fatalf("fail_on_error=false notices got %#v want %#v", got, want)
				}
			}
			cursorEndpointState(s, pid, "idle in transaction (aborted)")
			s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "ROLLBACK", named, "ROLLBACK"))
			cursorEndpointState(s, pid, "idle")
		}

		// 3. Blocked DECLARE on endpoint relation lock canceled at endpoint.
		e.run(fixture.Exec("CREATE TABLE public.dc_lock_rel(id integer)", 0))
		e.run(fixture.Exec("GRANT SELECT ON public.dc_lock_rel TO "+dblinkQueryReader, 0))
		relHolder, err := e.db.BeginTx(ctx, nil)
		if err != nil {
			s.t.Fatal(err)
		}
		defer relHolder.Rollback()
		var relHolderPID int32
		if err := relHolder.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&relHolderPID); err != nil {
			s.t.Fatal(err)
		}
		if _, err := relHolder.ExecContext(ctx, "LOCK TABLE public.dc_lock_rel IN ACCESS EXCLUSIVE MODE"); err != nil {
			s.t.Fatal(err)
		}
		openDone := make(chan error, 1)
		go func() {
			var v string
			openDone <- s.c.QueryRowContext(ctx, openSQL, named, "c_rel", "SELECT id FROM public.dc_lock_rel").Scan(&v)
		}()
		for {
			select {
			case err := <-openDone:
				s.t.Fatal("dblink_open finished before relation lock wait", err)
			default:
			}
			var w int32
			err := fixture.Admin.QueryRowContext(ctx, `SELECT pid FROM pg_stat_activity
				WHERE pid=$1 AND datname=$2 AND usename=$3 AND wait_event_type='Lock'
				AND query LIKE 'DECLARE %' AND $4::integer=ANY(pg_blocking_pids(pid))`,
				pid, e.database, dblinkQueryReader, relHolderPID).Scan(&w)
			if err == nil {
				break
			}
			if err != sql.ErrNoRows {
				s.t.Fatal(err)
			}
			if err := ctx.Err(); err != nil {
				s.t.Fatal("dblink_open did not block on relation lock", err)
			}
			runtime.Gosched()
		}
		var relSignaled bool
		if err := fixture.Admin.QueryRowContext(ctx, "SELECT pg_cancel_backend($1)", pid).Scan(&relSignaled); err != nil || !relSignaled {
			s.t.Fatal("cancel blocked declare", relSignaled, err)
		}
		select {
		case err := <-openDone:
			fixture.AssertDiagnostic(s.t, err, &fixture.Diagnostic{
				Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "57014",
				Message: "canceling statement due to user request",
				Context: `while opening cursor "c_rel" on dblink connection named "dc_cancel"`,
			})
		case <-ctx.Done():
			s.t.Fatal("blocked declare did not exit", ctx.Err())
		}
		if err := relHolder.Rollback(); err != nil {
			s.t.Fatal(err)
		}
		s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "ROLLBACK", named, "ROLLBACK"))

		// 4. Local caller interruption on blocked FETCH with fail_on_error=false.
		var callerPID int32
		if s.b.PG {
			if err := s.c.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&callerPID); err != nil {
				s.t.Fatal(err)
			}
		}
		s.run(connectionText(openSQL, "OK", named, "c_caller", rowLockSQL))
		s.run(fixture.Select(fetchOne, []string{"k", "v"}, []string{"INT4", "INT4"}, [][]any{{int64(1), int64(1)}}, named, "c_caller", int64(1)))

		holder, holderPID := asyncHoldAdvisoryLock(s, e, dblinkCursorLockKey)
		callCtx, cancelCall := context.WithCancel(ctx)
		defer cancelCall()
		noticeStart := len(*s.notices)
		done := startCursorFetchWorker(s, ctx, callCtx, named, "c_caller", false)
		defer func() {
			cancelCall()
			_ = holder.Rollback()
			select {
			case <-done:
			case <-time.After(fixture.Liveness):
			}
		}()

		cursorAwaitFetchLock(s, ctx, e, done, pid, holderPID)
		if s.b.PG {
			cursorAwaitCallerWait(s, ctx, callerPID)
			var signaled bool
			if err := fixture.Admin.QueryRowContext(ctx, "SELECT pg_cancel_backend($1)", callerPID).Scan(&signaled); err != nil || !signaled {
				s.t.Fatal("cancel PG caller backend", signaled, err)
			}
			select {
			case err := <-done:
				fixture.AssertDiagnostic(s.t, err, &fixture.Diagnostic{
					Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "57014",
					Message: "canceling statement due to user request",
				})
			case <-ctx.Done():
				s.t.Fatal("PG caller did not exit after cancel", ctx.Err())
			}
			if len((*s.notices)[noticeStart:]) != 0 {
				s.t.Fatalf("local caller interrupt emitted notice: %#v", (*s.notices)[noticeStart:])
			}
			// Endpoint is still waiting until blocker releases, then disconnect removes it.
			var stillWaiting int
			if err := fixture.Admin.QueryRowContext(ctx,
				"SELECT count(*) FROM pg_stat_activity WHERE pid=$1 AND wait_event='advisory'", pid).Scan(&stillWaiting); err != nil || stillWaiting != 1 {
				s.t.Fatalf("expected PG endpoint still waiting before release, got %d err=%v", stillWaiting, err)
			}
			if err := holder.Rollback(); err != nil {
				s.t.Fatal(err)
			}
			s.disconnect(new(named), pid)
		} else {
			cancelCall()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					s.t.Fatalf("native caller cancel = %v, want context.Canceled", err)
				}
			case <-ctx.Done():
				s.t.Fatal("native caller did not exit after cancel", ctx.Err())
			}
			if len((*s.notices)[noticeStart:]) != 0 {
				s.t.Fatalf("native caller cancel emitted notice: %#v", (*s.notices)[noticeStart:])
			}
			// Endpoint must no longer be actively running FETCH while blocker is still held.
			cursorEndpointState(s, pid, "idle in transaction (aborted)")
			if err := holder.Rollback(); err != nil {
				s.t.Fatal(err)
			}
			s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "ROLLBACK", named, "ROLLBACK"))
			cursorEndpointState(s, pid, "idle")
			s.disconnect(new(named), pid)
		}
	})
}
