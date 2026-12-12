package reference_test

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"stuntgres/reference/fixture"
)

func TestReferenceDblinkCursorFeatureSmoke(t *testing.T) {
	t.Run("no-wire", func(t *testing.T) {
		connectionCase(t, false, func(s *connectionScenario) {
			before, notices := s.provider.OpenCalls(), len(*s.notices)
			s.run(fixture.Select(
				`SELECT count(*) AS n FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace
				WHERE n.nspname='dbc_ext' AND p.proname IN ('dblink_open','dblink_fetch','dblink_close')`,
				[]string{"n"}, []string{"INT8"}, [][]any{{int64(12)}}))
			s.run(connectionText("SELECT dbc_ext.dblink_open(NULL::text,'SELECT 1'::text) AS value", nil))
			s.run(fixture.Select("SELECT * FROM dbc_ext.dblink_fetch(NULL::text,1) AS r(n integer)", []string{"n"}, []string{"INT4"}, nil))
			s.run(connectionText("SELECT dbc_ext.dblink_close(NULL::text) AS value", nil))
			s.run(connectionError("SELECT dbc_ext.dblink_open('missing','c','SELECT 1') AS value", "08003", `connection "missing" not available`))
			if s.provider.OpenCalls() != before || len(*s.notices) != notices {
				s.t.Fatal("no-wire smoke contacted endpoint or emitted notice")
			}
		})
	})

	t.Run("physical", func(t *testing.T) {
		connectionCase(t, true, func(s *connectionScenario) {
			e := newDblinkQueryEndpoint(s)
			e.run(fixture.Exec("CREATE TABLE public.dc_smoke_rows(i integer PRIMARY KEY, payload text)", 0))
			e.run(fixture.Exec(`INSERT INTO public.dc_smoke_rows VALUES (3,'three'),(1,'one'),(2,NULL)`, 3))
			e.run(fixture.Exec("CREATE TABLE public.dc_smoke_marks(tag text PRIMARY KEY)", 0))
			e.run(fixture.Exec("GRANT SELECT ON public.dc_smoke_rows TO "+dblinkQueryReader, 0))
			e.run(fixture.Exec("GRANT SELECT, INSERT ON public.dc_smoke_marks TO "+dblinkQueryReader, 0))

			const named = "dc_smoke"
			pid := e.open(named)
			const orderedSQL = "SELECT i, payload FROM public.dc_smoke_rows ORDER BY i"
			const fetchSQL = "SELECT * FROM dbc_ext.dblink_fetch($1::text,$2::text,$3::integer) AS r(i integer, payload text) ORDER BY i"

			// Batches 1 then 2 then EOF with exact metadata.
			s.run(connectionText("SELECT dbc_ext.dblink_open($1::text,$2::text,$3::text) AS value", "OK", named, "s1", orderedSQL))
			s.run(cursorRowStep(s, fetchSQL, [][]any{{int64(1), "one"}}, named, "s1", int64(1)))
			// Typed NULL fetch causes no motion.
			s.run(fixture.Select("SELECT * FROM dbc_ext.dblink_fetch($1::text,$2::text,$3::integer) AS r(i integer, payload text)",
				[]string{"i", "payload"}, []string{"INT4", "TEXT"}, nil, named, "s1", nil))
			s.run(cursorRowStep(s, fetchSQL, [][]any{{int64(2), nil}, {int64(3), "three"}}, named, "s1", int64(2)))
			s.run(cursorRowStep(s, fetchSQL, nil, named, "s1", int64(1)))

			// Two helper cursors: first close leaves marker invisible, last close publishes marker.
			s.run(connectionText("SELECT dbc_ext.dblink_open($1::text,$2::text,$3::text) AS value", "OK", named, "s2", orderedSQL))
			s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "INSERT 0 1", named,
				"INSERT INTO public.dc_smoke_marks VALUES ('helper_smoke')"))
			s.run(connectionText("SELECT dbc_ext.dblink_close($1::text,$2::text) AS value", "OK", named, "s1"))
			e.run(fixture.Select("SELECT count(*) AS n FROM public.dc_smoke_marks WHERE tag='helper_smoke'",
				[]string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))
			s.run(connectionText("SELECT dbc_ext.dblink_close($1::text,$2::text) AS value", "OK", named, "s2"))
			e.run(fixture.Select("SELECT count(*) AS n FROM public.dc_smoke_marks WHERE tag='helper_smoke'",
				[]string{"n"}, []string{"INT8"}, [][]any{{int64(1)}}))

			// Fetching closed cursor with false yields one 34000 fetching NOTICE + empty rows.
			dblinkQueryNotice(s, fixture.Select(
				"SELECT * FROM dbc_ext.dblink_fetch($1::text,$2::text,$3::integer,$4::boolean) AS r(i integer, payload text)",
				[]string{"i", "payload"}, []string{"INT4", "TEXT"}, nil, named, "s1", int64(1), false),
				fixture.Diagnostic{
					Code: "34000", Message: `cursor "s1" does not exist`,
					Context: `while fetching from cursor "s1" on dblink connection named "dc_smoke"`,
				})

			// Caller-owned BEGIN stays uncommitted when last helper cursor closes; ROLLBACK removes marker.
			s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "BEGIN", named, "BEGIN"))
			s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "INSERT 0 1", named,
				"INSERT INTO public.dc_smoke_marks VALUES ('caller_smoke')"))
			s.run(connectionText("SELECT dbc_ext.dblink_open($1::text,$2::text,$3::text) AS value", "OK", named, "sc", orderedSQL))
			s.run(connectionText("SELECT dbc_ext.dblink_close($1::text,$2::text) AS value", "OK", named, "sc"))
			e.run(fixture.Select("SELECT count(*) AS n FROM public.dc_smoke_marks WHERE tag='caller_smoke'",
				[]string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))
			s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "ROLLBACK", named, "ROLLBACK"))
			e.run(fixture.Select("SELECT count(*) AS n FROM public.dc_smoke_marks WHERE tag='caller_smoke'",
				[]string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))

			// Local bad-width FETCH demonstrably consumes row 1 on the endpoint.
			s.run(connectionText("SELECT dbc_ext.dblink_open($1::text,$2::text,$3::text) AS value", "OK", named, "bw", orderedSQL))
			dblinkQueryError(s, "SELECT * FROM dbc_ext.dblink_fetch($1::text,$2::text,$3::integer,$4::boolean) AS r(i integer)",
				fixture.Diagnostic{Code: "42804", Message: "remote query result rowtype does not match the specified FROM clause rowtype"},
				named, "bw", int64(1), false)
			s.run(cursorRowStep(s, fetchSQL, [][]any{{int64(2), nil}}, named, "bw", int64(1)))
			s.run(connectionText("SELECT dbc_ext.dblink_close($1::text,$2::text) AS value", "OK", named, "bw"))

			// Real blocked FETCH canceled at endpoint with exact 57014, recovered on same PID.
			ctx, cancel := context.WithTimeout(s.p.Ctx, fixture.Liveness)
			defer cancel()
			const smokeKey = 72594739
			lockSQL := fmt.Sprintf(
				"SELECT k, CASE WHEN k=2 THEN (SELECT 1 FROM (SELECT pg_catalog.pg_advisory_xact_lock(%d::bigint)) _) ELSE k END FROM generate_series(1,3) k",
				smokeKey)
			s.run(connectionText("SELECT dbc_ext.dblink_open($1::text,$2::text,$3::text) AS value", "OK", named, "blk", lockSQL))
			s.run(fixture.Select("SELECT * FROM dbc_ext.dblink_fetch($1::text,$2::text,$3::integer) AS r(k integer, v integer)",
				[]string{"k", "v"}, []string{"INT4", "INT4"}, [][]any{{int64(1), int64(1)}}, named, "blk", int64(1)))
			holder, holderPID := asyncHoldAdvisoryLock(s, e, smokeKey)
			done := startCursorFetchWorker(s, ctx, ctx, named, "blk", true)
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
				s.t.Fatal("cancel smoke fetch", signaled, err)
			}
			select {
			case err := <-done:
				fixture.AssertDiagnostic(s.t, err, &fixture.Diagnostic{
					Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "57014",
					Message: "canceling statement due to user request",
					Context: `while fetching from cursor "blk" on dblink connection named "dc_smoke"`,
				})
			case <-ctx.Done():
				s.t.Fatal("blocked smoke fetch did not exit", ctx.Err())
			}
			if err := holder.Rollback(); err != nil {
				s.t.Fatal(err)
			}
			s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "ROLLBACK", named, "ROLLBACK"))
			cursorEndpointState(s, pid, "idle")
			s.disconnect(new(named), pid)
		})
	})
}
