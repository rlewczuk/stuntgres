package reference_test

import (
	"database/sql"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceAutoprewarmDeclarations(t *testing.T) {
	pwScenario(t, false, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		var worker *fixture.AutoprewarmWorker
		if b.PG {
			worker = fixture.NewAutoprewarmWorker(t, p.Ctx)
			worker.Starting() // Own even a leader incorrectly launched by a dead branch.
		}
		for _, name := range []string{pwAutoStartName, pwAutoDumpName} {
			signature := "pw_part." + name + "()"
			bcFailure(t, p, b, c, pwAutoMissing("SELECT "+signature, signature), "prepare")
		}
		bcDDL(t, p, b, c, pwAutoInstall)
		q := `SELECT p.proname::text AS name,p.pronargs::integer AS nargs,p.proargtypes::text AS args,p.prorettype::bigint AS result,
 p.pronargdefaults::integer AS defaults,p.proargnames::text AS names,p.proallargtypes::text AS allargs,p.proargmodes::text AS modes,
 p.proisstrict AS strict,p.provolatile::text AS volatility,p.proparallel::text AS parallel,p.proretset AS sets,p.prosecdef AS definer,
 p.prosrc AS source,p.probin AS binary,l.lanname::text AS language,p.procost::bigint AS cost,p.prorows::bigint AS rows,
 pg_get_expr(p.proargdefaults,0) AS default_expr,p.proacl IS NULL AS default_acl,pg_get_userbyid(p.proowner)=current_user AS caller_owned
 FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace JOIN pg_language l ON l.oid=p.prolang
 WHERE n.nspname='pw_part' ORDER BY p.proname`
		bcBoth(t, p, b, c, fixture.Select(q,
			[]string{"name", "nargs", "args", "result", "defaults", "names", "allargs", "modes", "strict", "volatility", "parallel", "sets", "definer", "source", "binary", "language", "cost", "rows", "default_expr", "default_acl", "caller_owned"},
			[]string{"TEXT", "INT4", "TEXT", "INT8", "INT4", "TEXT", "TEXT", "TEXT", "BOOL", "TEXT", "TEXT", "BOOL", "BOOL", "TEXT", "TEXT", "TEXT", "INT8", "INT8", "TEXT", "BOOL", "BOOL"},
			[][]any{
				{pwAutoDumpName, int64(0), "", int64(20), int64(0), nil, nil, nil, true, "v", "u", false, false, pwAutoDumpName, "$libdir/pg_prewarm", "c", int64(1), int64(0), nil, true, true},
				{pwAutoStartName, int64(0), "", int64(2278), int64(0), nil, nil, nil, true, "v", "u", false, false, pwAutoStartName, "$libdir/pg_prewarm", "c", int64(1), int64(0), nil, true, true},
				{"pg_prewarm", int64(5), "2205 25 25 20 20", int64(20), int64(4), `{"",mode,fork,first_block,last_block}`, nil, nil, false, "v", "s", false, false, "pg_prewarm", "$libdir/pg_prewarm", "c", int64(1), int64(0), "'buffer'::text, 'main'::text, NULL::bigint, NULL::bigint", true, true},
			}))
		q = `SELECT p.proname::text AS name,count(d.objid) AS members,count(i.objoid) AS initial_acl
 FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace
 LEFT JOIN pg_depend d ON d.classid='pg_proc'::regclass AND d.objid=p.oid AND d.objsubid=0
  AND d.refclassid='pg_extension'::regclass AND d.refobjid=(SELECT oid FROM pg_extension WHERE extname='pg_prewarm') AND d.refobjsubid=0 AND d.deptype='e'
 LEFT JOIN pg_init_privs i ON i.classoid='pg_proc'::regclass AND i.objoid=p.oid AND i.objsubid=0 AND i.privtype='e'
 WHERE n.nspname='pw_part' GROUP BY p.proname ORDER BY p.proname`
		bcBoth(t, p, b, c, fixture.Select(q, []string{"name", "members", "initial_acl"}, []string{"TEXT", "INT8", "INT8"}, [][]any{
			{pwAutoDumpName, int64(1), int64(0)}, {pwAutoStartName, int64(1), int64(0)}, {"pg_prewarm", int64(1), int64(0)},
		}))
		for _, name := range []string{pwAutoStartName, pwAutoDumpName} {
			for _, tc := range []struct{ input, types string }{
				{"NULL", "unknown"},
				{"NULL::bigint", "bigint"},
				{"NULL::bigint, NULL", "bigint, unknown"},
				{"unknown_arg=>NULL::bigint", "unknown_arg => bigint"},
				{"last_block=>0::bigint, first_block=>NULL::bigint", "last_block => bigint, first_block => bigint"},
			} {
				q := "SELECT pw_part." + name + "(" + tc.input + ")"
				sig := "pw_part." + name + "(" + tc.types + ")"
				bcFailure(t, p, b, c, pwAutoMissing(q, sig), "prepare")
			}
			q := "SELECT * FROM pw_part." + name + "() AS x(value bigint)"
			s := pwError(q, "42601", `a column definition list is only allowed for functions returning "record"`)
			s.Diagnostic.Position = fixture.Position(strings.Index(q, "value bigint") + 1)
			bcFailure(t, p, b, c, s, "prepare")
		}

		q = "SELECT CASE WHEN false THEN pw_part.autoprewarm_start_worker() END AS started, CASE WHEN false THEN pw_part.autoprewarm_dump_now() END AS dumped"
		pwRoutes(t, p, b, c, pwAutoComputed(fixture.Select(q, []string{"started", "dumped"}, []string{"VOID", "INT8"}, [][]any{{nil, nil}}), b.PG))
		if worker != nil {
			worker.AssertIdle(t, p.Ctx)
		}
		pwAutoCaptures(t, p, b, c, "SELECT d.dumped FROM pw_part.autoprewarm_dump_now() AS d(dumped)", 0, false, nil, nil)
		// A fresh successful start after all dead executions also proves that
		// those executions did not reserve the cluster's leader identity.
		if worker != nil {
			// A scalar-source call wrote a manual file. Do not let it stand
			// in for the leader's own first publication.
			worker.ClearDump(t, p.Ctx)
		}
		bcRun(t, p, b, c, pwAutoStarted("SELECT w.started FROM pw_part.autoprewarm_start_worker() AS w(started)", b.PG))
		if worker != nil {
			worker.ConfirmStart()
			worker.Await(t, p.Ctx, nil)
		}
	})
}
