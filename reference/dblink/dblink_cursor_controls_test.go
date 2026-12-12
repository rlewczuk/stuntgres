package reference_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceDblinkCursorControls(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		e := newDblinkQueryEndpoint(s)
		e.run(fixture.Exec("CREATE TABLE public.dc_ctl_marks(tag text PRIMARY KEY)", 0))
		e.run(fixture.Exec("GRANT SELECT, INSERT ON public.dc_ctl_marks TO "+dblinkQueryReader, 0))

		const named = "dc_ctl_named"
		const remoteSQL = "SELECT remote_item, remote_value, pg_backend_pid() FROM pg_temp.dc_ctl_rows ORDER BY ord"
		seedTemp := func(sc *connectionScenario, link *string, pid int32) {
			sc.remote(link, pid, `CREATE TEMP TABLE dc_ctl_rows(ord integer, remote_item text, remote_value text);
				INSERT INTO dc_ctl_rows VALUES (1,'(41,)','first cursor row'),(2,'(42,two)','second cursor row')`)
		}

		defaultPID := e.open("")
		namedPID := e.open(named)
		seedTemp(s, nil, defaultPID)
		seedTemp(s, new(named), namedPID)

		// Open live cursors on both links and write an uncommitted endpoint mark.
		s.run(connectionText("SELECT dbc_ext.dblink_open($1::text,$2::text) AS value", "OK", "dc_ctl_cur", remoteSQL))
		s.run(connectionText("SELECT dbc_ext.dblink_open($1::text,$2::text,$3::text) AS value", "OK", named, "dc_named_cur", remoteSQL))
		s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "INSERT 0 1", named,
			"INSERT INTO public.dc_ctl_marks VALUES ('uncommitted_ctl')"))

		s.exec("CREATE ROLE dbc_owner")
		s.exec("CREATE ROLE dbc_reader")
		s.exec("CREATE SCHEMA dbc_moved")
		s.exec("CREATE TABLE dbc_marker(v integer)")
		s.run(fixture.Exec("INSERT INTO dbc_marker VALUES (73)", 1))
		s.exec("CREATE TYPE dbc_ext.dc_item AS (n integer, note text)")
		s.exec("CREATE VIEW dbc_ext.dc_saved AS SELECT * FROM dbc_ext.dblink_fetch('dc_ctl_cur',1) AS r(item dbc_ext.dc_item, value varchar(24), endpoint_pid integer)")
		s.exec("ALTER FUNCTION dbc_ext.dblink_fetch(text,integer) RENAME TO dc_fetch_renamed")
		s.exec("ALTER FUNCTION dbc_ext.dc_fetch_renamed(text,integer) SET SCHEMA dbc_moved")
		s.exec("ALTER FUNCTION dbc_moved.dc_fetch_renamed(text,integer) OWNER TO dbc_owner")
		s.exec("REVOKE EXECUTE ON FUNCTION dbc_moved.dc_fetch_renamed(text,integer) FROM PUBLIC")
		s.exec("GRANT EXECUTE ON FUNCTION dbc_moved.dc_fetch_renamed(text,integer) TO dbc_reader")
		s.exec("ALTER FUNCTION dbc_moved.dc_fetch_renamed(text,integer) SET application_name='dc_saved_config'")
		s.exec("ALTER FUNCTION dbc_ext.dblink_close(text) RENAME TO dc_close_renamed")
		s.exec("CREATE FUNCTION dbc_ext.dblink_close(text) RETURNS text LANGUAGE SQL AS $$SELECT 'ordinary shadow'::text$$")

		const savedQuery = `SELECT (item).n AS n, (item).note AS note, value, endpoint_pid,
			pg_typeof(item)::oid='dbc_ext.dc_item'::regtype::oid AS nominal FROM dbc_ext.dc_saved`
		savedStep := func(pid int32, n int64, note any, val string) fixture.Step {
			step := fixture.Select(savedQuery, []string{"n", "note", "value", "endpoint_pid", "nominal"},
				[]string{"INT4", "TEXT", "VARCHAR", "INT4", "BOOL"},
				[][]any{{n, note, val, int64(pid), true}})
			step.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
				cols, err := rows.ColumnTypes()
				if err != nil || len(cols) != 5 {
					t.Fatal("saved cursor view metadata", cols, err)
				}
				fixture.ScalarAssertMetadata(t, s.b.PG, cols)
				if length, known := cols[2].Length(); !known || length != 24 {
					t.Fatalf("saved value length=(%d,%t), want (24,true)", length, known)
				}
			}
			return step
		}

		const depSQL = `SELECT count(*) AS n FROM pg_depend d JOIN pg_rewrite rw ON rw.oid=d.objid
			JOIN pg_class v ON v.oid=rw.ev_class JOIN pg_proc p ON p.oid=d.refobjid
			JOIN pg_namespace n ON n.oid=p.pronamespace
			WHERE d.classid=2618 AND d.refclassid=1255 AND v.oid='dbc_ext.dc_saved'::regclass
			AND n.nspname='dbc_moved' AND p.proname='dc_fetch_renamed' AND p.proargtypes::text='25 23'`
		const memberSQL = `SELECT r.rolname::text AS owner, p.prosrc AS symbol, p.proconfig[1] AS setting,
			has_function_privilege('public',p.oid,'EXECUTE') AS public_execute,
			has_function_privilege('dbc_reader',p.oid,'EXECUTE') AS reader_execute
			FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace JOIN pg_roles r ON r.oid=p.proowner
			JOIN pg_depend d ON d.objid=p.oid AND d.classid=1255 AND d.refclassid=3079 AND d.deptype='e'
			JOIN pg_extension e ON e.oid=d.refobjid
			WHERE e.extname='dblink' AND n.nspname='dbc_moved' AND p.proname='dc_fetch_renamed' AND p.proargtypes::text='25 23'`
		checkCatalog := func(sc *connectionScenario) {
			sc.run(fixture.Select(depSQL, []string{"n"}, []string{"INT8"}, [][]any{{int64(1)}}))
			sc.run(fixture.Select(memberSQL, []string{"owner", "symbol", "setting", "public_execute", "reader_execute"},
				[]string{"TEXT", "TEXT", "TEXT", "BOOL", "BOOL"},
				[][]any{{"dbc_owner", "dblink_fetch", "application_name=dc_saved_config", false, true}}))
			sc.run(fixture.Select("SELECT v FROM dbc_marker", []string{"v"}, []string{"INT4"}, [][]any{{int64(73)}}))
			sc.run(fixture.Select("SELECT dbc_ext.dblink_close('unused') AS value", []string{"value"}, []string{"TEXT"}, [][]any{{"ordinary shadow"}}))
		}

		checkCatalog(s)
		s.run(savedStep(defaultPID, 41, nil, "first cursor row"))

		if s.b.PG {
			s.run(savedStep(defaultPID, 42, "two", "second cursor row"))
			s.run(connectionText("SELECT dbc_ext.dc_close_renamed($1::text) AS value", "OK", "dc_ctl_cur"))
			s.disconnect(nil, defaultPID)
			s.disconnect(new(named), namedPID)
			return
		}

		// Native-only controls: Dump while cursors/transactions are live leaves transport untouched.
		before := s.activity()
		dump := fixture.ExtensionDump(s.t, s.p.Ctx, s.p.Native)
		s.unchangedActivity(before)
		for _, runtimeToken := range []string{named, "dc_named_cur"} {
			if strings.Contains(dump, runtimeToken) {
				s.t.Fatal("Dump serialized live cursor/connection runtime state", runtimeToken)
			}
		}

		// Restore into fresh configured destination: catalog preserved, no handles, no Provider.Open.
		raw, target, recorder, destProvider := connectionDestination(s.t, s.p, fixture.ExternalSQLFixtureVersion, true)
		dest := *s
		dest.c, dest.b.Recorder, dest.provider = target, recorder, destProvider
		dest.exec("CREATE ROLE dbc_owner")
		dest.exec("CREATE ROLE dbc_reader")
		if err := stuntgres.Restore(s.p.Ctx, raw, strings.NewReader(dump)); err != nil {
			s.t.Fatal("restore into fresh destination", err)
		}
		checkCatalog(&dest)
		dest.list()
		dest.run(connectionError(savedQuery, "08003", "connection not available"))
		if destProvider.OpenCalls() != 0 {
			s.t.Fatal("Restore or catalog inspection opened a transport")
		}

		// Fresh connect/open/fetch on destination uses a distinct live PID.
		destE := *e
		destE.s = &dest
		destPID := destE.open("")
		if destPID == defaultPID || destPID == namedPID {
			s.t.Fatal("destination reused source backend PID", destPID)
		}
		seedTemp(&dest, nil, destPID)
		dest.run(connectionText("SELECT dbc_ext.dblink_open($1::text,$2::text) AS value", "OK", "dc_ctl_cur", remoteSQL))
		dest.run(savedStep(destPID, 41, nil, "first cursor row"))
		dest.disconnect(nil, destPID)

		// Source is still live and advances to row 2 without interruption.
		s.unchangedActivity(before)
		s.list(named)
		s.run(savedStep(defaultPID, 42, "two", "second cursor row"))

		// Failed and pre-publication canceled Restore preserve live handles and state.
		before = s.activity()
		if err := stuntgres.Restore(s.p.Ctx, s.p.Native, strings.NewReader(dump+"\nINVALID SQL;")); err == nil {
			s.t.Fatal("malformed Restore succeeded")
		}
		cancelCtx, cancel := context.WithCancel(s.p.Ctx)
		if err := stuntgres.Restore(cancelCtx, s.p.Native, &fixture.CatalogControlCancelReader{Cancel: cancel}); !errors.Is(err, context.Canceled) {
			s.t.Fatal("canceled Restore", err)
		}
		cancel()
		s.unchangedActivity(before)
		s.list(named)

		// Cross-session isolation: second session sees no handles from first session.
		peer, err := s.db.Conn(s.p.Ctx)
		if err != nil {
			s.t.Fatal(err)
		}
		defer peer.Close()
		fixture.RunStep(s.t, s.p.Ctx, peer, s.b.Recorder, connectionError(savedQuery, "08003", "connection not available"))

		// Successful same-target Restore closes old wires/PIDs and rolls back uncommitted endpoint marks.
		if err := stuntgres.Restore(s.p.Ctx, s.p.Native, strings.NewReader(dump)); err != nil {
			s.t.Fatal(err)
		}
		s.assertClosed(defaultPID)
		s.assertClosed(namedPID)
		e.run(fixture.Select("SELECT count(*) AS n FROM public.dc_ctl_marks WHERE tag='uncommitted_ctl'",
			[]string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))
		s.run(connectionError(savedQuery, "08003", "connection not available"))

		// Already-returned owned Rows from dblink_fetch survive Reset.
		reopened := e.open("")
		seedTemp(s, nil, reopened)
		s.run(connectionText("SELECT dbc_ext.dblink_open($1::text,$2::text) AS value", "OK", "dc_ctl_cur", remoteSQL))
		kept := savedStep(reopened, 41, nil, "first cursor row")
		held, err := s.c.QueryContext(s.p.Ctx, savedQuery)
		if err != nil {
			s.t.Fatal(err)
		}
		defer held.Close()
		if err := stuntgres.Reset(s.p.Ctx, s.p.Native); err != nil {
			s.t.Fatal(err)
		}
		s.assertClosed(reopened)
		kept.CheckMetadata(s.t, held)
		fixture.ScalarRows(s.t, s.b.PG, held, kept.Columns, kept.Types, kept.Rows, kept.Bag)
	})
}
