package reference_test

import (
	"context"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceDblinkErrorControls(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		e := newDblinkQueryEndpoint(s)
		e.grantRead()
		const name = "dbe_ctrl"
		const ctxName = `while executing query on dblink connection named "dbe_ctrl"`

		s.exec("CREATE ROLE dbc_owner")
		s.exec("CREATE ROLE dbc_reader")
		s.exec("CREATE SCHEMA dbc_moved")
		s.exec("CREATE VIEW dbc_ext.dbe_saved_err AS SELECT dbc_ext.dblink_error_message('" + name + "') AS value")
		s.exec("ALTER FUNCTION dbc_ext.dblink_error_message(text) RENAME TO dbe_err_renamed")
		s.exec("ALTER FUNCTION dbc_ext.dbe_err_renamed(text) SET SCHEMA dbc_moved")
		s.exec("ALTER FUNCTION dbc_moved.dbe_err_renamed(text) OWNER TO dbc_owner")
		s.exec("REVOKE EXECUTE ON FUNCTION dbc_moved.dbe_err_renamed(text) FROM PUBLIC")
		s.exec("GRANT EXECUTE ON FUNCTION dbc_moved.dbe_err_renamed(text) TO dbc_reader")
		s.exec("ALTER FUNCTION dbc_moved.dbe_err_renamed(text) SET application_name='dbe_saved_config'")
		s.exec("CREATE FUNCTION dbc_ext.dblink_error_message(text) RETURNS text LANGUAGE SQL AS $$SELECT 'ordinary shadow'::text$$")

		const dependency = `SELECT count(*) AS n FROM pg_depend d JOIN pg_rewrite rw ON rw.oid=d.objid
			JOIN pg_class v ON v.oid=rw.ev_class JOIN pg_proc p ON p.oid=d.refobjid
			JOIN pg_namespace n ON n.oid=p.pronamespace
			WHERE d.classid=2618 AND d.refclassid=1255 AND v.oid='dbc_ext.dbe_saved_err'::regclass
			AND n.nspname='dbc_moved' AND p.proname='dbe_err_renamed' AND p.proargtypes::text='25'`
		const member = `SELECT r.rolname::text AS owner,p.prosrc AS symbol,p.proconfig[1] AS setting,
			has_function_privilege('public',p.oid,'EXECUTE') AS public_execute,
			has_function_privilege('dbc_reader',p.oid,'EXECUTE') AS reader_execute
			FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace JOIN pg_roles r ON r.oid=p.proowner
			JOIN pg_depend d ON d.objid=p.oid AND d.classid=1255 AND d.refclassid=3079 AND d.deptype='e'
			JOIN pg_extension e ON e.oid=d.refobjid
			WHERE e.extname='dblink' AND n.nspname='dbc_moved' AND p.proname='dbe_err_renamed' AND p.proargtypes::text='25'`
		checkCatalog := func(sc *connectionScenario) {
			sc.run(fixture.Select(dependency, []string{"n"}, []string{"INT8"}, [][]any{{int64(1)}}))
			sc.run(fixture.Select(member, []string{"owner", "symbol", "setting", "public_execute", "reader_execute"},
				[]string{"TEXT", "TEXT", "TEXT", "BOOL", "BOOL"},
				[][]any{{"dbc_owner", "dblink_error_message", "application_name=dbe_saved_config", false, true}}))
			sc.run(connectionText("SELECT dbc_ext.dblink_error_message('unused') AS value", "ordinary shadow"))
		}

		savedErr := func(val string) fixture.Step {
			return fixture.Select("SELECT value FROM dbc_ext.dbe_saved_err", []string{"value"}, []string{"TEXT"}, [][]any{{val}})
		}

		pid := e.open(name)
		checkCatalog(s)
		s.run(savedErr("OK"))

		div0 := fixture.Diagnostic{Code: "22012", Message: "division by zero", Context: ctxName}
		dblinkQueryNotice(s, fixture.Select(dblinkQueryFlagSQL, []string{"n"}, []string{"INT4"}, nil, name, "SELECT 1/0", false), div0)
		s.run(savedErr("ERROR:  division by zero"))
		s.run(connectionText("SELECT dbc_moved.dbe_err_renamed($1::text) AS value", "ERROR:  division by zero", name))

		if s.b.PG {
			s.disconnect(new(name), pid)
			s.run(connectionError("SELECT value FROM dbc_ext.dbe_saved_err", "08003", `connection "dbe_ctrl" not available`))
			return
		}

		// Native Dump with non-"OK" lastError performs 0 transport calls and preserves live handle + lastError.
		before := s.activity()
		dump := fixture.ExtensionDump(s.t, s.p.Ctx, s.p.Native)
		s.unchangedActivity(before)
		if strings.Contains(dump, "division by zero") {
			s.t.Fatal("Dump serialized transient handle lastError")
		}
		s.run(savedErr("ERROR:  division by zero"))

		// Fresh destination Restore preserves routine identity/renames/ACLs/views without live handles.
		raw, target, recorder, provider := connectionDestination(s.t, s.p, fixture.ExternalSQLFixtureVersion, true)
		destination := *s
		destination.c, destination.b.Recorder, destination.provider = target, recorder, provider
		destination.exec("CREATE ROLE dbc_owner")
		destination.exec("CREATE ROLE dbc_reader")
		if err := stuntgres.Restore(s.p.Ctx, raw, strings.NewReader(dump)); err != nil {
			s.t.Fatal("restore error controls into fresh destination", err)
		}
		checkCatalog(&destination)
		destination.list()
		destination.run(connectionError("SELECT value FROM dbc_ext.dbe_saved_err", "08003", `connection "dbe_ctrl" not available`))
		if provider.OpenCalls() != 0 {
			s.t.Fatal("fresh Restore opened a transport")
		}

		// Failed Restore preserves live handle and lastError.
		beforeFailed := s.activity()
		if err := stuntgres.Restore(s.p.Ctx, s.p.Native, strings.NewReader(dump+"\nINVALID SQL;")); err == nil {
			s.t.Fatal("malformed Restore succeeded")
		}
		s.unchangedActivity(beforeFailed)
		s.run(savedErr("ERROR:  division by zero"))

		// Valid Restore cleans live handle (08003 after) while preserving catalog/views.
		if err := stuntgres.Restore(s.p.Ctx, s.p.Native, strings.NewReader(dump)); err != nil {
			s.t.Fatal("valid Restore", err)
		}
		s.assertClosed(pid)
		s.list()
		s.run(connectionError("SELECT value FROM dbc_ext.dbe_saved_err", "08003", `connection "dbe_ctrl" not available`))
		checkCatalog(s)

		// Reopen, set error, then Reset cleans live handle (08003 after).
		reopened := e.open(name)
		dblinkQueryNotice(s, fixture.Select(dblinkQueryFlagSQL, []string{"n"}, []string{"INT4"}, nil, name, "SELECT 1/0", false), div0)
		s.run(savedErr("ERROR:  division by zero"))
		if err := stuntgres.Reset(s.p.Ctx, s.p.Native); err != nil {
			s.t.Fatal("Reset with error handle", err)
		}
		s.assertClosed(reopened)
	})
}

func TestReferenceDblinkErrorFeatureSmoke(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		e := newDblinkQueryEndpoint(s)
		e.grantRead()
		e.run(fixture.Exec(`CREATE FUNCTION public.dbe_smoke_raise() RETURNS integer LANGUAGE plpgsql AS $$
			BEGIN
				RAISE EXCEPTION 'smoke boom' USING DETAIL = 'smoke detail', HINT = 'smoke hint';
			END;
		$$`, 0))
		e.run(fixture.Exec("GRANT EXECUTE ON FUNCTION public.dbe_smoke_raise() TO "+dblinkQueryReader, 0))
		e.run(fixture.Exec("CREATE TABLE public.dbe_smoke_writes(tag text)", 0))
		e.run(fixture.Exec("GRANT SELECT, INSERT ON public.dbe_smoke_writes TO "+dblinkQueryReader, 0))

		const c1, c2 = "dbe_smoke_1", "dbe_smoke_2"
		const ctx1 = `while executing query on dblink connection named "dbe_smoke_1"`
		pid1 := e.open(c1)
		pid2 := e.open(c2)

		// 1. Fresh handles report "OK".
		s.run(connectionText(dblinkErrorMsgSQL, "OK", c1))
		s.run(connectionText(dblinkErrorMsgSQL, "OK", c2))

		// 2. Sync syntax error with LINE/^ on c1 while c2 stays "OK".
		dblinkQueryNotice(s,
			fixture.Select(dblinkQueryFlagSQL, []string{"n"}, []string{"INT4"}, nil, c1, "SELECT + FROM", false),
			fixture.Diagnostic{Code: "42601", Message: `syntax error at or near "FROM"`, Context: ctx1})
		s.run(connectionText(dblinkErrorMsgSQL, "ERROR:  syntax error at or near \"FROM\"\nLINE 1: SELECT + FROM\n                 ^", c1))
		s.run(connectionText(dblinkErrorMsgSQL, "OK", c2))

		// 3. Sync DETAIL/HINT/CONTEXT formatting, then clear back to "OK" on remote success.
		dblinkQueryNotice(s,
			fixture.Select(dblinkQueryFlagSQL, []string{"n"}, []string{"INT4"}, nil, c1, "SELECT public.dbe_smoke_raise()", false),
			fixture.Diagnostic{
				Code:    "P0001",
				Message: "smoke boom",
				Detail:  "smoke detail",
				Hint:    "smoke hint",
				Context: "PL/pgSQL function dbe_smoke_raise() line 3 at RAISE\n" + ctx1,
			})
		s.run(connectionText(dblinkErrorMsgSQL,
			"ERROR:  smoke boom\nDETAIL:  smoke detail\nHINT:  smoke hint\nCONTEXT:  PL/pgSQL function dbe_smoke_raise() line 3 at RAISE", c1))
		s.run(fixture.Select(dblinkQueryTwoSQL, []string{"n"}, []string{"INT4"}, [][]any{{int64(1)}}, c1, "SELECT 1"))
		s.run(connectionText(dblinkErrorMsgSQL, "OK", c1))

		// 4. Async cancel -> is_busy=0 -> dblink_error_message -> get_result + sentinel -> send_query clear.
		ctx, cancel := context.WithTimeout(s.p.Ctx, fixture.Liveness)
		defer cancel()
		holder, holderPID := asyncHoldAdvisoryLock(s, e, dblinkErrorLockKey+1)
		defer func() { _ = holder.Rollback() }()

		blocked := asyncBlockedWriteSQL("public.dbe_smoke_writes", "smoke_err", dblinkErrorLockKey+1)
		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), c1, blocked))
		asyncAwaitAdvisoryWait(s, ctx, e, pid1, holderPID)
		s.run(connectionText(dblinkAsyncCancSQL, "OK", c1))
		asyncAwaitNotBusy(s, ctx, c1)
		s.run(connectionText(dblinkErrorMsgSQL, "ERROR:  canceling statement due to user request", c1))
		dblinkQueryError(s, dblinkAsyncGetOne, fixture.Diagnostic{
			Code: "57014", Message: "canceling statement due to user request", Context: ctx1,
		}, c1)
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, nil, c1))
		s.run(connectionText(dblinkErrorMsgSQL, "ERROR:  canceling statement due to user request", c1))
		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), c1, "SELECT 1"))
		s.run(connectionText(dblinkErrorMsgSQL, "OK", c1))
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, [][]any{{int64(1)}}, c1))
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, nil, c1))

		// 5. Disconnect raises 08003; native Reset/Restore cleans live handle.
		s.disconnect(new(c1), pid1)
		dblinkQueryError(s, dblinkErrorMsgSQL, fixture.Diagnostic{Code: "08003", Message: `connection "dbe_smoke_1" not available`}, c1)
		if !s.b.PG {
			dump := fixture.ExtensionDump(s.t, ctx, s.p.Native)
			if err := stuntgres.Restore(ctx, s.p.Native, strings.NewReader(dump)); err != nil {
				s.t.Fatal("smoke Restore cleanup", err)
			}
			s.assertClosed(pid2)
			dblinkQueryError(s, dblinkErrorMsgSQL, fixture.Diagnostic{Code: "08003", Message: `connection "dbe_smoke_2" not available`}, c2)
			if err := stuntgres.Reset(ctx, s.p.Native); err != nil {
				s.t.Fatal("smoke Reset cleanup", err)
			}
		} else {
			s.disconnect(new(c2), pid2)
		}
	})
}
