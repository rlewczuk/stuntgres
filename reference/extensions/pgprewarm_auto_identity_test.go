package reference_test

import (
	"database/sql"
	"fmt"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceAutoprewarmIdentity(t *testing.T) {
	for _, tc := range []struct {
		name, returns string
		line          int
	}{
		{pwAutoStartName, "VOID", 6},
		{pwAutoDumpName, "pg_catalog.int8", 11},
	} {
		t.Run("conflict_"+tc.name, func(t *testing.T) {
			pwScenario(t, false, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
				sig := "pw_part." + tc.name + "()"
				bcDDL(t, p, b, c, "CREATE FUNCTION "+sig+" RETURNS bigint LANGUAGE SQL AS 'SELECT 77::bigint'")
				oid := pwAutoRoutineOID(t, p, c, sig)
				s := pwError(pwAutoInstall, "42723", fmt.Sprintf("function %q already exists with same argument types", tc.name))
				s.SelectRows = false
				s.Diagnostic.Context = fmt.Sprintf("SQL statement \"CREATE FUNCTION %s()\nRETURNS %s STRICT\nAS '$libdir/pg_prewarm', '%s'\nLANGUAGE C\"\nextension script file \"pg_prewarm--1.1--1.2.sql\", near line %d", tc.name, tc.returns, tc.name, tc.line)
				bcFailure(t, p, b, c, s, "execute")
				for _, q := range []string{
					"SELECT count(*) AS n FROM pg_extension WHERE extname='pg_prewarm'",
					"SELECT count(*) AS n FROM pg_proc WHERE pronamespace='pw_part'::regnamespace AND proname<>'" + tc.name + "'",
				} {
					bcBoth(t, p, b, c, fixture.Select(q, []string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))
				}
				if got := pwAutoRoutineOID(t, p, c, sig); got != oid {
					t.Fatal("failed installation replaced the incumbent", got, oid)
				}
				pwAutoMember(t, p, b, c, oid, 0)
				pwRoutes(t, p, b, c, pwAutoCount("SELECT "+sig+" AS dumped", 77))
				bcDDL(t, p, b, c, "DROP FUNCTION "+sig, pwAutoInstall)
				for _, name := range []string{pwAutoStartName, pwAutoDumpName} {
					pwAutoMember(t, p, b, c, pwAutoRoutineOID(t, p, c, "pw_part."+name+"()"), 1)
				}
			})
		})
	}

	t.Run("genuine_members_and_stored_views", func(t *testing.T) {
		fixture.RoleReferenceCleanup(t, []string{"pw_auto_identity_owner", "pw_auto_identity_reader"})
		pwScenario(t, true, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			if b.PG {
				worker := fixture.NewAutoprewarmWorker(t, p.Ctx)
				worker.Starting() // Clean up even if the stored dead branch starts a leader.
			}
			bcDDL(t, p, b, c,
				"CREATE ROLE pw_auto_identity_owner", "CREATE ROLE pw_auto_identity_reader", "CREATE SCHEMA pw_moved",
				"GRANT USAGE ON SCHEMA pw_part,pw_moved TO pw_auto_identity_owner,pw_auto_identity_reader",
				"CREATE VIEW pw_part.bound_dump AS SELECT pw_part.autoprewarm_dump_now() AS dumped",
				"CREATE VIEW pw_part.bound_start AS SELECT (CASE WHEN false THEN pw_part.autoprewarm_start_worker() END) IS NULL AS skipped",
				"GRANT SELECT ON pw_part.bound_dump,pw_part.bound_start TO pw_auto_identity_reader")
			pwInsert(t, p, b, c, "pw_part.heap", 1)
			bcRun(t, p, b, c, pwCount(pwCall, 1, "pw_part.heap", "buffer", "main", int64(0), int64(0)))
			block := []fixture.AutoprewarmBlock{pwAutoBlock(t, p, c, "pw_part.heap", 0)}
			dumpOID := pwAutoRoutineOID(t, p, c, "pw_part.autoprewarm_dump_now()")
			startOID := pwAutoRoutineOID(t, p, c, "pw_part.autoprewarm_start_worker()")
			if dumpOID == startOID {
				t.Fatal("distinct installed declarations share an identity", dumpOID)
			}
			for _, oid := range []int64{dumpOID, startOID} {
				pwAutoMember(t, p, b, c, oid, 1)
			}
			const dumpView = "SELECT dumped FROM pw_part.bound_dump"
			const deadView = "SELECT skipped FROM pw_part.bound_start"
			heldText := pwAutoHeld(t, p, c, pwAutoDump)
			defer heldText.Statement.Close()
			heldView := pwAutoHeld(t, p, c, dumpView)
			defer heldView.Statement.Close()
			deadStep := fixture.Select(deadView, []string{"skipped"}, []string{"BOOL"}, [][]any{{true}})
			deadStep.CheckMetadata = func(t *testing.T, rows *sql.Rows) { bcMetadata(t, rows, b.PG, true, deadStep.Columns, deadStep.Types) }
			bound := func() {
				pwAutoCapture(t, p, b, c, heldView, dumpView, 1, false, true, block, nil)
				pwRoutes(t, p, b, c, deadStep)
			}
			pwAutoCapture(t, p, b, c, heldText, pwAutoDump, 1, false, false, block, nil)
			bound()
			bcDDL(t, p, b, c,
				"ALTER FUNCTION pw_part.autoprewarm_dump_now() RENAME TO collect_cache",
				"ALTER FUNCTION pw_part.autoprewarm_start_worker() RENAME TO launch_cache",
				"ALTER FUNCTION pw_part.collect_cache() SET SCHEMA pw_moved",
				"ALTER FUNCTION pw_part.launch_cache() SET SCHEMA pw_moved",
				"ALTER FUNCTION pw_moved.collect_cache() OWNER TO pw_auto_identity_owner",
				"ALTER FUNCTION pw_moved.launch_cache() OWNER TO pw_auto_identity_owner")
			bound()
			missing := pwAutoMissing(pwAutoDump, "pw_part.autoprewarm_dump_now()")
			missing.ErrorStage = "execute"
			bcRun(t, p, b, heldText, missing)
			bcDDL(t, p, b, c, "CREATE FUNCTION pw_part.autoprewarm_dump_now() RETURNS bigint LANGUAGE SQL AS 'SELECT 77::bigint'")
			pwRoutes(t, p, b, c, pwAutoCount(pwAutoDump, 77))
			bcRun(t, p, b, heldText, pwAutoCount(pwAutoDump, 77))
			bound()
			for _, decl := range []struct {
				name, view string
				oid        int64
			}{
				{"collect_cache", "bound_dump", dumpOID}, {"launch_cache", "bound_start", startOID},
			} {
				sig := "pw_moved." + decl.name + "()"
				bcBoth(t, p, b, c, fixture.Select("SELECT oid::bigint AS identity,pg_get_userbyid(proowner)::text AS owner FROM pg_proc WHERE oid=$1::regprocedure", []string{"identity", "owner"}, []string{"INT8", "TEXT"}, [][]any{{decl.oid, "pw_auto_identity_owner"}}, sig))
				pwAutoViewRef(t, p, b, c, "pw_part."+decl.view, sig, decl.oid)
			}
			const movedCall = "SELECT pw_moved.collect_cache() AS dumped"
			bcDDL(t, p, b, c, "REVOKE USAGE ON SCHEMA pw_moved FROM pw_auto_identity_reader", "SET ROLE pw_auto_identity_reader")
			lookupDenied := pwError(movedCall, "42501", "permission denied for schema pw_moved")
			lookupDenied.Diagnostic.Position = fixture.Position(8)
			bcBoth(t, p, b, c, lookupDenied)
			pwAutoCapture(t, p, b, c, heldView, dumpView, 1, false, true, block, nil)
			bcDDL(t, p, b, c, "RESET ROLE", "GRANT USAGE ON SCHEMA pw_moved TO pw_auto_identity_reader")
			bcDDL(t, p, b, c, "REVOKE EXECUTE ON FUNCTION pw_moved.collect_cache() FROM PUBLIC", "SET ROLE pw_auto_identity_reader")
			pwBodyError(t, p, b, c, pwAutoDenied("SELECT pw_moved.collect_cache() AS dumped", "collect_cache"))
			bcRun(t, p, b, heldView, pwAutoDenied(dumpView, "collect_cache"))
			bcDDL(t, p, b, c, "RESET ROLE", "ALTER EXTENSION pg_prewarm DROP FUNCTION pw_moved.collect_cache()", "ALTER EXTENSION pg_prewarm DROP FUNCTION pw_moved.launch_cache()")
			for _, oid := range []int64{dumpOID, startOID} {
				pwAutoMember(t, p, b, c, oid, 0)
			}
			bound()
			bcDDL(t, p, b, c, "ALTER EXTENSION pg_prewarm ADD FUNCTION pw_moved.collect_cache()", "ALTER EXTENSION pg_prewarm ADD FUNCTION pw_moved.launch_cache()")
			for _, oid := range []int64{dumpOID, startOID} {
				pwAutoMember(t, p, b, c, oid, 1)
			}
			const acl = `SELECT count(*) AS n,bool_and(p.proacl=i.initprivs) AS initial_matches
 FROM pg_proc p JOIN pg_init_privs i ON i.classoid='pg_proc'::regclass AND i.objoid=p.oid AND i.objsubid=0 AND i.privtype='e'
 WHERE p.oid=$1::oid`
			bcBoth(t, p, b, c, fixture.Select(acl, []string{"n", "initial_matches"}, []string{"INT8", "BOOL"}, [][]any{{int64(1), true}}, dumpOID))
			bcDDL(t, p, b, c, "GRANT EXECUTE ON FUNCTION pw_moved.collect_cache() TO pw_auto_identity_reader")
			bcBoth(t, p, b, c, fixture.Select(acl, []string{"n", "initial_matches"}, []string{"INT8", "BOOL"}, [][]any{{int64(1), false}}, dumpOID))
			bcDDL(t, p, b, c,
				"ALTER FUNCTION pw_moved.collect_cache() SET SCHEMA pw_part",
				"ALTER FUNCTION pw_moved.launch_cache() SET SCHEMA pw_part",
				"ALTER EXTENSION pg_prewarm SET SCHEMA pw_moved",
				"SET ROLE pw_auto_identity_reader")
			bound()
			pwAutoCaptures(t, p, b, c, "SELECT pw_moved.collect_cache() AS dumped", 1, false, block, nil)
			pwRoutes(t, p, b, c, pwAutoCount(pwAutoDump, 77))
			bcDDL(t, p, b, c, "RESET ROLE")
			pwAutoViewRef(t, p, b, c, "pw_part.bound_dump", "pw_moved.collect_cache()", dumpOID)
			pwAutoViewRef(t, p, b, c, "pw_part.bound_start", "pw_moved.launch_cache()", startOID)
			pwAutoMember(t, p, b, c, pwAutoRoutineOID(t, p, c, "pw_moved.pg_prewarm(regclass,text,text,bigint,bigint)"), 1)
		})
	})
}

func pwAutoRoutineOID(t *testing.T, p *fixture.Pair, c *sql.Conn, signature string) int64 {
	t.Helper()
	var oid int64
	if err := c.QueryRowContext(p.Ctx, "SELECT $1::regprocedure::oid::bigint", signature).Scan(&oid); err != nil || oid <= 0 {
		t.Fatal("genuine routine identity", signature, oid, err)
	}
	return oid
}

func pwAutoMember(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, oid, n int64) {
	t.Helper()
	q := `SELECT count(*) AS n FROM pg_depend WHERE classid='pg_proc'::regclass AND objid=$1::oid AND objsubid=0
 AND refclassid='pg_extension'::regclass AND refobjsubid=0 AND deptype='e'
 AND refobjid=(SELECT oid FROM pg_extension WHERE extname='pg_prewarm')`
	bcBoth(t, p, b, c, fixture.Select(q, []string{"n"}, []string{"INT8"}, [][]any{{n}}, oid))
}

func pwAutoViewRef(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, view, call string, oid int64) {
	t.Helper()
	q := `SELECT count(*) AS n FROM pg_depend d JOIN pg_rewrite r ON r.oid=d.objid
 WHERE d.classid='pg_rewrite'::regclass AND r.ev_class=$1::regclass AND d.refclassid='pg_proc'::regclass AND d.refobjid=$2::oid AND d.deptype='n'`
	bcBoth(t, p, b, c, fixture.Select(q, []string{"n"}, []string{"INT8"}, [][]any{{int64(1)}}, view, oid))
	q = "SELECT position($1::text in pg_get_viewdef($2::regclass))>0 AS current_name"
	bcBoth(t, p, b, c, fixture.Select(q, []string{"current_name"}, []string{"BOOL"}, [][]any{{true}}, call, view))
}
