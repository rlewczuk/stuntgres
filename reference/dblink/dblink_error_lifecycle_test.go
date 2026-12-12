package reference_test

import (
	"context"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

const (
	dblinkErrorLockKey = 72594811
	dblinkExecTwoSQL   = "SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value"
	dblinkExecThreeSQL = "SELECT dbc_ext.dblink_exec($1::text,$2::text,$3::boolean) AS value"
	dblinkQueryTwoSQL  = "SELECT * FROM dbc_ext.dblink($1::text,$2::text) AS r(n integer)"
	dblinkQueryFlagSQL = "SELECT * FROM dbc_ext.dblink($1::text,$2::text,$3::boolean) AS r(n integer)"
)

func TestReferenceDblinkErrorSyncLifecycle(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		e := newDblinkQueryEndpoint(s)
		e.grantRead()
		e.run(fixture.Exec(`CREATE FUNCTION public.dbe_raise() RETURNS integer LANGUAGE plpgsql AS $$
			BEGIN
				RAISE EXCEPTION 'boom'
					USING ERRCODE = 'P0001',
						DETAIL = 'remote detail',
						HINT = 'remote hint',
						CONSTRAINT = 'ignored_constraint';
			END;
		$$`, 0))
		e.run(fixture.Exec("GRANT EXECUTE ON FUNCTION public.dbe_raise() TO "+dblinkQueryReader, 0))

		const c1, c2 = "dbe_sync_1", "dbe_sync_2"
		const ctx1 = `while executing query on dblink connection named "dbe_sync_1"`
		const cmdCtx1 = `while executing command on dblink connection named "dbe_sync_1"`
		pid1 := e.open(c1)
		pid2 := e.open(c2)

		// 1. Fresh handles return "OK" idempotently.
		s.run(connectionText(dblinkErrorMsgSQL, "OK", c1))
		s.run(connectionText(dblinkErrorMsgSQL, "OK", c1))
		s.run(connectionText(dblinkErrorMsgSQL, "OK", c2))

		// 2. Sync dblink fail=true sets lastError and survives statement/tx abort; c2 stays isolated.
		div0 := fixture.Diagnostic{Code: "22012", Message: "division by zero", Context: ctx1}
		s.exec("BEGIN")
		dblinkQueryError(s, dblinkQueryTwoSQL, div0, c1, "SELECT 1/0")
		s.exec("ROLLBACK")
		s.run(connectionText(dblinkErrorMsgSQL, "ERROR:  division by zero", c1))
		s.run(connectionText(dblinkErrorMsgSQL, "ERROR:  division by zero", c1))
		s.run(connectionText(dblinkErrorMsgSQL, "OK", c2))

		// 3. dblink_get_notify preserves lastError.
		s.run(notifyStep(s, notifyNamed, nil, c1))
		s.run(connectionText(dblinkErrorMsgSQL, "ERROR:  division by zero", c1))

		// 4. Sync dblink fail=false sets lastError and emits NOTICE.
		dblinkQueryNotice(s, fixture.Select(dblinkQueryFlagSQL, []string{"n"}, []string{"INT4"}, nil, c1, "SELECT 1/0", false), div0)
		s.run(connectionText(dblinkErrorMsgSQL, "ERROR:  division by zero", c1))

		// 5. Syntax error with LINE/^ (single-line, multiline, and >60-col truncation).
		dblinkQueryNotice(s,
			fixture.Select(dblinkQueryFlagSQL, []string{"n"}, []string{"INT4"}, nil, c1, "SELECT + FROM", false),
			fixture.Diagnostic{Code: "42601", Message: `syntax error at or near "FROM"`, Context: ctx1})
		s.run(connectionText(dblinkErrorMsgSQL,
			"ERROR:  syntax error at or near \"FROM\"\nLINE 1: SELECT + FROM\n                 ^", c1))

		dblinkQueryNotice(s,
			fixture.Select(dblinkQueryFlagSQL, []string{"n"}, []string{"INT4"}, nil, c1, "SELECT 1;\nSELECT + FROM", false),
			fixture.Diagnostic{Code: "42601", Message: `syntax error at or near "FROM"`, Context: ctx1})
		s.run(connectionText(dblinkErrorMsgSQL,
			"ERROR:  syntax error at or near \"FROM\"\nLINE 2: SELECT + FROM\n                 ^", c1))

		longSQL := "SELECT " + strings.Repeat("a", 70) + " + FROM"
		dblinkQueryNotice(s,
			fixture.Select(dblinkQueryFlagSQL, []string{"n"}, []string{"INT4"}, nil, c1, longSQL, false),
			fixture.Diagnostic{Code: "42601", Message: `syntax error at or near "FROM"`, Context: ctx1})
		wantLong := "ERROR:  syntax error at or near \"FROM\"\nLINE 1: ..." + longSQL[len(longSQL)-60:] + "\n" +
			strings.Repeat(" ", len("LINE 1: ...")+56) + "^"
		s.run(connectionText(dblinkErrorMsgSQL, wantLong, c1))

		// 6. DETAIL/HINT/CONTEXT formatting without verbose-only fields (CONSTRAINT excluded).
		raiseDiag := fixture.Diagnostic{
			Code:    "P0001",
			Message: "boom",
			Detail:  "remote detail",
			Hint:    "remote hint",
			Context: "PL/pgSQL function dbe_raise() line 3 at RAISE\n" + ctx1,
		}
		dblinkQueryNotice(s,
			fixture.Select(dblinkQueryFlagSQL, []string{"n"}, []string{"INT4"}, nil, c1, "SELECT public.dbe_raise()", false),
			raiseDiag)
		wantRaise := "ERROR:  boom\nDETAIL:  remote detail\nHINT:  remote hint\nCONTEXT:  PL/pgSQL function dbe_raise() line 3 at RAISE"
		s.run(connectionText(dblinkErrorMsgSQL, wantRaise, c1))

		// 7. Sync dblink success clears lastError back to "OK".
		s.run(fixture.Select(dblinkQueryTwoSQL, []string{"n"}, []string{"INT4"}, [][]any{{int64(7)}}, c1, "SELECT 7"))
		s.run(connectionText(dblinkErrorMsgSQL, "OK", c1))

		// 8. dblink_exec failure sets lastError, and dblink_exec success clears it.
		execDiv0 := fixture.Diagnostic{Code: "22012", Message: "division by zero", Context: cmdCtx1}
		dblinkQueryError(s, dblinkExecTwoSQL, execDiv0, c1, "SELECT 1/0")
		s.run(connectionText(dblinkErrorMsgSQL, "ERROR:  division by zero", c1))
		s.run(connectionText(dblinkExecTwoSQL, "SET", c1, "SET application_name = 'dbe_sync_ok'"))
		s.run(connectionText(dblinkErrorMsgSQL, "OK", c1))

		// 9. Local-only errors (2F003 / 42804) after remote success clear prior remote error to "OK".
		dblinkQueryNotice(s, connectionText(dblinkExecThreeSQL, "ERROR", c1, "SELECT 1/0", false), execDiv0)
		s.run(connectionText(dblinkErrorMsgSQL, "ERROR:  division by zero", c1))
		dblinkQueryError(s, dblinkExecTwoSQL, fixture.Diagnostic{
			Code:    "2F003",
			Message: "statement returning results not allowed",
		}, c1, "SELECT 1")
		s.run(connectionText(dblinkErrorMsgSQL, "OK", c1))

		dblinkQueryNotice(s, fixture.Select(dblinkQueryFlagSQL, []string{"n"}, []string{"INT4"}, nil, c1, "SELECT 1/0", false), div0)
		s.run(connectionText(dblinkErrorMsgSQL, "ERROR:  division by zero", c1))
		dblinkQueryError(s, dblinkQueryFlagSQL, fixture.Diagnostic{
			Code:    "42804",
			Message: "remote query result rowtype does not match the specified FROM clause rowtype",
		}, c1, "SELECT 1, 2", false)
		s.run(connectionText(dblinkErrorMsgSQL, "OK", c1))

		// 10. Empty SQL (PGRES_EMPTY_QUERY) clears/leaves lastError as "OK".
		dblinkQueryNotice(s, fixture.Select(dblinkQueryFlagSQL, []string{"n"}, []string{"INT4"}, nil, c1, "SELECT 1/0", false), div0)
		s.run(connectionText(dblinkErrorMsgSQL, "ERROR:  division by zero", c1))
		dblinkQueryNotice(s, fixture.Select(dblinkQueryFlagSQL, []string{"n"}, []string{"INT4"}, nil, c1, "", false),
			fixture.Diagnostic{Code: "08006", Message: "could not obtain message string for remote error", Context: ctx1})
		s.run(connectionText(dblinkErrorMsgSQL, "OK", c1))

		dblinkQueryNotice(s, connectionText(dblinkExecThreeSQL, "ERROR", c1, "SELECT 1/0", false), execDiv0)
		s.run(connectionText(dblinkErrorMsgSQL, "ERROR:  division by zero", c1))
		dblinkQueryNotice(s, connectionText(dblinkExecThreeSQL, "ERROR", c1, "", false),
			fixture.Diagnostic{Code: "08006", Message: "could not obtain message string for remote error", Context: cmdCtx1})
		s.run(connectionText(dblinkErrorMsgSQL, "OK", c1))

		// 11. Disconnect raises 08003; reconnect starts fresh at "OK".
		dblinkQueryNotice(s, fixture.Select(dblinkQueryFlagSQL, []string{"n"}, []string{"INT4"}, nil, c1, "SELECT 1/0", false), div0)
		s.run(connectionText(dblinkErrorMsgSQL, "ERROR:  division by zero", c1))
		s.disconnect(new(c1), pid1)
		dblinkQueryError(s, dblinkErrorMsgSQL, fixture.Diagnostic{Code: "08003", Message: `connection "dbe_sync_1" not available`}, c1)
		reopened := e.open(c1)
		s.run(connectionText(dblinkErrorMsgSQL, "OK", c1))

		s.disconnect(new(c1), reopened)
		s.disconnect(new(c2), pid2)
	})
}

func TestReferenceDblinkErrorAsyncLifecycle(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		e := newDblinkQueryEndpoint(s)
		e.grantRead()
		e.run(fixture.Exec("CREATE TABLE public.dbe_async_writes(tag text)", 0))
		e.run(fixture.Exec("GRANT SELECT, INSERT ON public.dbe_async_writes TO "+dblinkQueryReader, 0))

		const name = "dbe_async"
		const namedContext = `while executing query on dblink connection named "dbe_async"`
		pid := e.open(name)

		ctx, cancel := context.WithTimeout(s.p.Ctx, fixture.Liveness)
		defer cancel()
		holder, holderPID := asyncHoldAdvisoryLock(s, e, dblinkErrorLockKey)
		defer func() { _ = holder.Rollback() }()

		div0 := fixture.Diagnostic{Code: "22012", Message: "division by zero", Context: namedContext}
		canceledDiag := fixture.Diagnostic{
			Code: "57014", Message: "canceling statement due to user request", Context: namedContext,
		}
		blockedWrite := asyncBlockedWriteSQL("public.dbe_async_writes", "dbe_canceled", dblinkErrorLockKey)

		// 1. Seed sync error, then send_query clears it to "OK" immediately.
		dblinkQueryNotice(s, fixture.Select(dblinkQueryFlagSQL, []string{"n"}, []string{"INT4"}, nil, name, "SELECT 1/0", false), div0)
		s.run(connectionText(dblinkErrorMsgSQL, "ERROR:  division by zero", name))

		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name, blockedWrite))
		asyncAwaitAdvisoryWait(s, ctx, e, pid, holderPID)
		s.run(connectionText(dblinkErrorMsgSQL, "OK", name))

		// 2. Overlapping send_query appends "another command is already in progress".
		dblinkQueryNotice(s, s.asyncInt4(dblinkAsyncSendSQL, int64(0), name, "SELECT 1"), dblinkAsyncBusyNotice)
		s.run(connectionText(dblinkErrorMsgSQL, "another command is already in progress", name))

		// 3. cancel_query leaves lastError untouched.
		s.run(connectionText(dblinkAsyncCancSQL, "OK", name))
		s.run(connectionText(dblinkErrorMsgSQL, "another command is already in progress", name))

		// 4. is_busy=0 exposes the canceled error before get_result; get_result + sentinel retain it.
		asyncAwaitNotBusy(s, ctx, name)
		wantCombined := "another command is already in progress\nERROR:  canceling statement due to user request"
		s.run(connectionText(dblinkErrorMsgSQL, wantCombined, name))
		dblinkQueryError(s, dblinkAsyncGetOne, canceledDiag, name)
		s.run(connectionText(dblinkErrorMsgSQL, wantCombined, name))
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, nil, name))
		s.run(connectionText(dblinkErrorMsgSQL, wantCombined, name))

		// 5. Next send_query clears to "OK"; clean cancel -> is_busy=0 -> get_result(fail=false) + sentinel.
		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name, blockedWrite))
		asyncAwaitAdvisoryWait(s, ctx, e, pid, holderPID)
		s.run(connectionText(dblinkErrorMsgSQL, "OK", name))
		s.run(connectionText(dblinkAsyncCancSQL, "OK", name))
		asyncAwaitNotBusy(s, ctx, name)
		s.run(connectionText(dblinkErrorMsgSQL, "ERROR:  canceling statement due to user request", name))
		dblinkQueryNotice(s, fixture.Select(dblinkAsyncGetFlag, []string{"n"}, []string{"INT4"}, nil, name, false), canceledDiag)
		s.run(connectionText(dblinkErrorMsgSQL, "ERROR:  canceling statement due to user request", name))
		s.run(fixture.Select(dblinkAsyncGetFlag, []string{"n"}, []string{"INT4"}, nil, name, false))
		s.run(connectionText(dblinkErrorMsgSQL, "ERROR:  canceling statement due to user request", name))

		// 6. Multi-command async: first result succeeds ("OK"), second fails -> sets error, sentinel retains.
		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name, "SELECT 1; SELECT 1/0"))
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, [][]any{{int64(1)}}, name))
		s.run(connectionText(dblinkErrorMsgSQL, "OK", name))
		dblinkQueryError(s, dblinkAsyncGetOne, div0, name)
		s.run(connectionText(dblinkErrorMsgSQL, "ERROR:  division by zero", name))
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, nil, name))
		s.run(connectionText(dblinkErrorMsgSQL, "ERROR:  division by zero", name))

		// 7. Overlapping sync dblink on completed-undrained async flight (succeeding and failing).
		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name, "SELECT 42"))
		asyncAwaitNotBusy(s, ctx, name)
		dblinkQueryError(s, dblinkQueryTwoSQL, dblinkAsyncBusyError, name, "SELECT 1")
		s.run(connectionText(dblinkErrorMsgSQL, "another command is already in progress", name))

		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name, "SELECT 1/0"))
		asyncAwaitNotBusy(s, ctx, name)
		s.run(connectionText(dblinkErrorMsgSQL, "ERROR:  division by zero", name))
		dblinkQueryError(s, dblinkQueryTwoSQL, fixture.Diagnostic{
			Code:    "XX000",
			Message: "could not send query: ERROR:  division by zero\nanother command is already in progress",
		}, name, "SELECT 1")
		s.run(connectionText(dblinkErrorMsgSQL, "ERROR:  division by zero\nanother command is already in progress", name))

		// 8. Terminated backend (async) + follow-up lost-handle send.
		wantLost := "FATAL:  terminating connection due to administrator command\n" +
			"server closed the connection unexpectedly\n" +
			"\tThis probably means the server terminated abnormally\n" +
			"\tbefore or while processing the request.\n" +
			"invalid socket"
		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name, dblinkQueryTerminate))
		dblinkQueryError(s, "SELECT * FROM dbc_ext.dblink_get_result($1::text) AS r(done boolean)",
			fixture.Diagnostic{
				Code:    "57P01",
				Message: "terminating connection due to administrator command",
				Context: namedContext,
			}, name)
		s.run(connectionText(dblinkErrorMsgSQL, "FATAL:  terminating connection due to administrator command", name))
		dblinkQueryError(s, "SELECT * FROM dbc_ext.dblink_get_result($1::text) AS r(done boolean)",
			dblinkQueryLost(`dblink connection named "dbe_async"`), name)
		s.run(connectionText(dblinkErrorMsgSQL, wantLost, name))
		s.run(fixture.Select("SELECT * FROM dbc_ext.dblink_get_result($1::text) AS r(done boolean)",
			[]string{"done"}, []string{"BOOL"}, nil, name))
		connectionGone(s.t, ctx, pid)

		dblinkQueryNotice(s, s.asyncInt4(dblinkAsyncSendSQL, int64(0), name, "SELECT 1"), dblinkAsyncLostNotice)
		s.run(connectionText(dblinkErrorMsgSQL, "no connection to the server", name))
		s.disconnect(new(name), pid)

		// 9. Terminated backend (sync) + follow-up lost-handle sync send.
		const syncLost = "dbe_sync_lost"
		lostPID := e.open(syncLost)
		dblinkQueryError(s, "SELECT * FROM dbc_ext.dblink($1::text,$2::text) AS r(done boolean)",
			dblinkQueryLost(`dblink connection named "dbe_sync_lost"`), syncLost, dblinkQueryTerminate)
		s.run(connectionText(dblinkErrorMsgSQL, wantLost, syncLost))
		connectionGone(s.t, ctx, lostPID)
		dblinkQueryError(s, dblinkQueryTwoSQL, fixture.Diagnostic{
			Code:    "XX000",
			Message: "could not send query: no connection to the server",
		}, syncLost, "SELECT 1")
		s.run(connectionText(dblinkErrorMsgSQL, "no connection to the server", syncLost))
		s.disconnect(new(syncLost), lostPID)
	})
}
