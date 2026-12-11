package reference_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func runAsyncBlockedCleanupCase(t *testing.T, action string) {
	connectionCase(t, true, func(s *connectionScenario) {
		e := newDblinkQueryEndpoint(s)
		e.grantRead()
		e.run(fixture.Exec("CREATE TABLE public.dba_cleanup_writes(tag text)", 0))
		e.run(fixture.Exec("GRANT SELECT, INSERT ON public.dba_cleanup_writes TO "+dblinkQueryReader, 0))

		const name = "dba_clean"
		pid := e.open(name)

		var dump string
		if !s.b.PG && action == "native-restore" {
			dump = fixture.ExtensionDump(s.t, s.p.Ctx, s.p.Native)
		}

		ctx, cancel := context.WithTimeout(s.p.Ctx, fixture.Liveness)
		defer cancel()
		holder, holderPID := asyncHoldAdvisoryLock(s, e, dblinkAsyncLockKey+1)
		defer func() { _ = holder.Rollback() }()

		// Open transaction without COMMIT so even if the remote backend unblocks
		// after socket close (PG 18.6 closes TCP without sending CancelRequest),
		// the uncommitted INSERT rolls back on EOF and never leaks.
		blocked := fmt.Sprintf(
			"BEGIN; INSERT INTO public.dba_cleanup_writes(tag) VALUES ('%s'); SELECT pg_catalog.pg_advisory_xact_lock(%d::bigint);",
			action, dblinkAsyncLockKey+1,
		)
		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name, blocked))
		asyncAwaitAdvisoryWait(s, ctx, e, pid, holderPID)
		s.run(s.asyncInt4(dblinkAsyncBusySQL, int64(1), name))

		disconnectPG := func() {
			s.run(connectionText("SELECT dbc_ext.dblink_disconnect($1::text) AS value", "OK", name))
			if err := holder.Rollback(); err != nil {
				s.t.Fatal("release cleanup advisory lock", err)
			}
			connectionGone(s.t, ctx, pid)
		}

		switch action {
		case "disconnect":
			if s.b.PG {
				disconnectPG()
			} else {
				// Native cancels and joins the async worker immediately while the lock is held.
				s.disconnect(new(name), pid)
			}
		case "physical-session-close":
			if err := s.c.Close(); err != nil {
				s.t.Fatal(err)
			}
			if err := s.db.Close(); err != nil {
				s.t.Fatal(err)
			}
			s.closed = true
			if s.b.PG {
				if err := holder.Rollback(); err != nil {
					s.t.Fatal("release cleanup advisory lock", err)
				}
				connectionGone(s.t, ctx, pid)
			} else {
				s.assertClosed(pid)
			}
		case "native-reset":
			if s.b.PG {
				disconnectPG()
			} else {
				if err := stuntgres.Reset(ctx, s.p.Native); err != nil {
					s.t.Fatal("Reset with blocked async flight", err)
				}
				s.assertClosed(pid)
			}
		case "native-restore":
			if s.b.PG {
				disconnectPG()
			} else {
				if err := stuntgres.Restore(ctx, s.p.Native, strings.NewReader(dump)); err != nil {
					s.t.Fatal("Restore with blocked async flight", err)
				}
				s.assertClosed(pid)
			}
		}

		e.run(fixture.Select("SELECT count(*) AS n FROM public.dba_cleanup_writes WHERE tag=$1",
			[]string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}, action))
	})
}

func TestReferenceDblinkAsyncCleanup(t *testing.T) {
	for _, action := range []string{"disconnect", "physical-session-close", "native-reset", "native-restore"} {
		t.Run(action, func(t *testing.T) {
			runAsyncBlockedCleanupCase(t, action)
		})
	}
}

func TestReferenceDblinkAsyncControls(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		e := newDblinkQueryEndpoint(s)
		e.grantRead()
		const name = "dba_ctrl"

		s.exec("CREATE ROLE dbc_owner")
		s.exec("CREATE ROLE dbc_reader")
		s.exec("CREATE SCHEMA dbc_moved")
		s.exec("CREATE TABLE dbc_marker(v integer)")
		s.run(fixture.Exec("INSERT INTO dbc_marker VALUES (73)", 1))
		s.exec("CREATE TYPE dbc_ext.dba_item AS (n integer,note text)")
		s.exec("CREATE VIEW dbc_ext.dba_saved AS SELECT * FROM dbc_ext.dblink_get_result('" + name +
			"') AS r(item dbc_ext.dba_item,value varchar(24),endpoint_pid integer)")
		s.exec("ALTER FUNCTION dbc_ext.dblink_get_result(text) RENAME TO dba_get_renamed")
		s.exec("ALTER FUNCTION dbc_ext.dba_get_renamed(text) SET SCHEMA dbc_moved")
		s.exec("ALTER FUNCTION dbc_moved.dba_get_renamed(text) OWNER TO dbc_owner")
		s.exec("REVOKE EXECUTE ON FUNCTION dbc_moved.dba_get_renamed(text) FROM PUBLIC")
		s.exec("GRANT EXECUTE ON FUNCTION dbc_moved.dba_get_renamed(text) TO dbc_reader")
		s.exec("ALTER FUNCTION dbc_moved.dba_get_renamed(text) SET application_name='dba_saved_config'")
		s.exec("ALTER FUNCTION dbc_ext.dblink_send_query(text,text) RENAME TO dba_send_renamed")
		s.exec("ALTER FUNCTION dbc_ext.dba_send_renamed(text,text) SET SCHEMA dbc_moved")
		s.exec("ALTER FUNCTION dbc_moved.dba_send_renamed(text,text) OWNER TO dbc_owner")
		s.exec("CREATE FUNCTION dbc_ext.dblink_get_result(text) RETURNS text LANGUAGE SQL AS $$SELECT 'ordinary shadow'::text$$")

		const saved = `SELECT (item).n AS n,(item).note AS note,value,endpoint_pid,
			pg_typeof(item)::oid='dbc_ext.dba_item'::regtype::oid AS nominal FROM dbc_ext.dba_saved`
		savedRow := func(sc *connectionScenario, pid int32) fixture.Step {
			step := fixture.Select(saved, []string{"n", "note", "value", "endpoint_pid", "nominal"},
				[]string{"INT4", "TEXT", "VARCHAR", "INT4", "BOOL"},
				[][]any{{int64(41), nil, "stored async row", int64(pid), true}})
			step.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
				t.Helper()
				columns, err := rows.ColumnTypes()
				if err != nil || len(columns) != 5 {
					t.Fatal("saved async result metadata", columns, err)
				}
				fixture.ScalarAssertMetadata(t, sc.b.PG, columns)
				if n, known := columns[2].Length(); !known || n != 24 {
					t.Fatalf("saved value length=(%d,%t), want (24,true)", n, known)
				}
			}
			return step
		}
		savedEmpty := func(sc *connectionScenario) fixture.Step {
			return fixture.Select(saved, []string{"n", "note", "value", "endpoint_pid", "nominal"},
				[]string{"INT4", "TEXT", "VARCHAR", "INT4", "BOOL"}, nil)
		}

		const dependency = `SELECT count(*) AS n FROM pg_depend d JOIN pg_rewrite rw ON rw.oid=d.objid
			JOIN pg_class v ON v.oid=rw.ev_class JOIN pg_proc p ON p.oid=d.refobjid
			JOIN pg_namespace n ON n.oid=p.pronamespace
			WHERE d.classid=2618 AND d.refclassid=1255 AND v.oid='dbc_ext.dba_saved'::regclass
			AND n.nspname='dbc_moved' AND p.proname='dba_get_renamed' AND p.proargtypes::text='25'`
		const member = `SELECT r.rolname::text AS owner,p.prosrc AS symbol,p.proconfig[1] AS setting,
			has_function_privilege('public',p.oid,'EXECUTE') AS public_execute,
			has_function_privilege('dbc_reader',p.oid,'EXECUTE') AS reader_execute
			FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace JOIN pg_roles r ON r.oid=p.proowner
			JOIN pg_depend d ON d.objid=p.oid AND d.classid=1255 AND d.refclassid=3079 AND d.deptype='e'
			JOIN pg_extension e ON e.oid=d.refobjid
			WHERE e.extname='dblink' AND n.nspname='dbc_moved' AND p.proname='dba_get_renamed' AND p.proargtypes::text='25'`
		checkCatalog := func(sc *connectionScenario) {
			sc.run(fixture.Select(dependency, []string{"n"}, []string{"INT8"}, [][]any{{int64(1)}}))
			sc.run(fixture.Select(member, []string{"owner", "symbol", "setting", "public_execute", "reader_execute"},
				[]string{"TEXT", "TEXT", "TEXT", "BOOL", "BOOL"},
				[][]any{{"dbc_owner", "dblink_get_result", "application_name=dba_saved_config", false, true}}))
			sc.run(fixture.Select("SELECT v FROM dbc_marker", []string{"v"}, []string{"INT4"}, [][]any{{int64(73)}}))
			sc.run(fixture.Select("SELECT dbc_ext.dblink_get_result('unused') AS value", []string{"value"}, []string{"TEXT"}, [][]any{{"ordinary shadow"}}))
		}

		pid := e.open(name)
		const payloadSQL = "SELECT '(41,)'::text, 'stored async row'::text, pg_backend_pid()"
		checkCatalog(s)
		s.run(s.asyncInt4("SELECT dbc_moved.dba_send_renamed($1::text,$2::text) AS value", int64(1), name, payloadSQL))
		s.run(savedRow(s, pid))
		s.run(savedEmpty(s))

		if s.b.PG {
			s.disconnect(new(name), pid)
			s.run(connectionError(saved, "08003", `connection "dba_ctrl" not available`))
			return
		}

		// Native controls phase: Dump with active async flight performs 0 transport I/O and leaves live flight intact.
		ctx, cancel := context.WithTimeout(s.p.Ctx, fixture.Liveness)
		defer cancel()
		holder, holderPID := asyncHoldAdvisoryLock(s, e, dblinkAsyncLockKey+2)
		defer func() { _ = holder.Rollback() }()

		blockedPayload := fmt.Sprintf(
			"SELECT '(41,)'::text, 'stored async row'::text, pg_backend_pid() FROM (SELECT pg_catalog.pg_advisory_xact_lock(%d::bigint)) x",
			dblinkAsyncLockKey+2,
		)
		s.run(s.asyncInt4("SELECT dbc_moved.dba_send_renamed($1::text,$2::text) AS value", int64(1), name, blockedPayload))
		asyncAwaitAdvisoryWait(s, ctx, e, pid, holderPID)
		s.run(s.asyncInt4(dblinkAsyncBusySQL, int64(1), name))

		before := s.activity()
		dump := fixture.ExtensionDump(s.t, s.p.Ctx, s.p.Native)
		s.unchangedActivity(before)
		if strings.Contains(dump, "dbq_query_") {
			s.t.Fatal("Dump serialized a live connection application name")
		}
		s.run(s.asyncInt4(dblinkAsyncBusySQL, int64(1), name))

		// Fresh destination Restore preserves installed identities/views/ACLs without serializing live handles.
		raw, target, recorder, provider := connectionDestination(s.t, s.p, fixture.ExternalSQLFixtureVersion, true)
		destination := *s
		destination.c, destination.b.Recorder, destination.provider = target, recorder, provider
		destination.exec("CREATE ROLE dbc_owner")
		destination.exec("CREATE ROLE dbc_reader")
		if err := stuntgres.Restore(s.p.Ctx, raw, strings.NewReader(dump)); err != nil {
			s.t.Fatal("restore async controls into fresh destination", err)
		}
		checkCatalog(&destination)
		destination.list()
		destination.run(connectionError(saved, "08003", `connection "dba_ctrl" not available`))
		if provider.OpenCalls() != 0 {
			s.t.Fatal("fresh Restore opened a transport")
		}

		// Failed Restore preserves live handles and active async flight.
		beforeFailed := s.activity()
		if err := stuntgres.Restore(s.p.Ctx, s.p.Native, strings.NewReader(dump+"\nINVALID SQL;")); err == nil {
			s.t.Fatal("malformed Restore succeeded")
		}
		s.unchangedActivity(beforeFailed)
		s.run(s.asyncInt4(dblinkAsyncBusySQL, int64(1), name))

		// Releasing lock proves the live flight survived both Dump and failed Restore.
		if err := holder.Rollback(); err != nil {
			s.t.Fatal("release controls advisory lock", err)
		}
		s.run(savedRow(s, pid))
		s.run(savedEmpty(s))

		// Valid Restore cleans live handles and preserves catalog/views for fresh reuse.
		if err := stuntgres.Restore(s.p.Ctx, s.p.Native, strings.NewReader(dump)); err != nil {
			s.t.Fatal("valid Restore", err)
		}
		s.assertClosed(pid)
		s.list()
		s.run(connectionError(saved, "08003", `connection "dba_ctrl" not available`))
		reopened := e.open(name)
		if reopened == pid {
			s.t.Fatal("reopened handle reused closed backend PID", pid)
		}
		checkCatalog(s)
		s.run(s.asyncInt4("SELECT dbc_moved.dba_send_renamed($1::text,$2::text) AS value", int64(1), name, payloadSQL))
		s.run(savedRow(s, reopened))
		s.run(savedEmpty(s))
		s.disconnect(new(name), reopened)
	})
}

func TestReferenceDblinkAsyncFeatureSmoke(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		e := newDblinkQueryEndpoint(s)
		e.grantRead()
		e.run(fixture.Exec("CREATE TABLE public.dba_smoke_writes(tag text)", 0))
		e.run(fixture.Exec("GRANT SELECT, INSERT ON public.dba_smoke_writes TO "+dblinkQueryReader, 0))

		const name = "dba_smoke"
		const namedContext = `while executing query on dblink connection named "dba_smoke"`
		pid := e.open(name)

		ctx, cancel := context.WithTimeout(s.p.Ctx, fixture.Liveness)
		defer cancel()
		holder, holderPID := asyncHoldAdvisoryLock(s, e, dblinkAsyncLockKey+3)
		defer func() { _ = holder.Rollback() }()

		// 1. Blocked cancellable async query -> busy -> overlapping send reject -> cancel -> no leaked writes.
		blocked := asyncBlockedWriteSQL("public.dba_smoke_writes", "smoke_canceled", dblinkAsyncLockKey+3)
		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name, blocked))
		asyncAwaitAdvisoryWait(s, ctx, e, pid, holderPID)
		s.run(s.asyncInt4(dblinkAsyncBusySQL, int64(1), name))
		dblinkQueryNotice(s, s.asyncInt4(dblinkAsyncSendSQL, int64(0), name, "SELECT 1"), dblinkAsyncBusyNotice)
		s.run(connectionText(dblinkAsyncCancSQL, "OK", name))
		asyncAwaitNotBusy(s, ctx, name)
		e.run(fixture.Select("SELECT count(*) AS n FROM public.dba_smoke_writes WHERE tag='smoke_canceled'",
			[]string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))

		// 2. Drain 57014 error + final empty sentinel -> handle reused with identical PID.
		dblinkQueryError(s, dblinkAsyncGetOne, fixture.Diagnostic{
			Code: "57014", Message: "canceling statement due to user request", Context: namedContext,
		}, name)
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, nil, name))
		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name, "SELECT pg_backend_pid()"))
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, [][]any{{int64(pid)}}, name))
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, nil, name))

		// 3. Ordered multi-command drain + sentinel.
		s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), name,
			"SELECT 10; CREATE TEMP TABLE dba_smoke_tmp(v integer); INSERT INTO dba_smoke_tmp VALUES (20),(30); SELECT v FROM dba_smoke_tmp ORDER BY v"))
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, [][]any{{int64(10)}}, name))
		s.run(connectionText("SELECT * FROM dbc_ext.dblink_get_result($1::text) AS r(value text)", "CREATE TABLE", name))
		s.run(connectionText("SELECT * FROM dbc_ext.dblink_get_result($1::text) AS r(value text)", "INSERT 0 2", name))
		s.run(fixture.Select("SELECT * FROM dbc_ext.dblink_get_result($1::text) AS r(v integer)",
			[]string{"v"}, []string{"INT4"}, [][]any{{int64(20)}, {int64(30)}}, name))
		s.run(fixture.Select(dblinkAsyncGetOne, []string{"n"}, []string{"INT4"}, nil, name))

		// 4. Clean disconnect + native Reset cleanup with PID disappearance.
		s.disconnect(new(name), pid)
		if !s.b.PG {
			resetPID := e.open("dba_smoke_reset")
			s.run(s.asyncInt4(dblinkAsyncSendSQL, int64(1), "dba_smoke_reset", blocked))
			asyncAwaitAdvisoryWait(s, ctx, e, resetPID, holderPID)
			if err := stuntgres.Reset(ctx, s.p.Native); err != nil {
				s.t.Fatal("smoke Reset cleanup", err)
			}
			s.assertClosed(resetPID)
			e.run(fixture.Select("SELECT count(*) AS n FROM public.dba_smoke_writes WHERE tag='smoke_canceled'",
				[]string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))
		}
	})
}
