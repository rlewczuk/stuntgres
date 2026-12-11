package reference_test

import (
	"database/sql"
	"slices"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceAutoprewarmFeatureSmoke(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"pw_auto_smoke"})
	pwScenario(t, true, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		var w *fixture.AutoprewarmWorker
		if b.PG {
			w = fixture.NewAutoprewarmWorker(t, p.Ctx)
			w.Starting()
		}
		pwCacheInstall(t, p, b, c)
		var target []fixture.AutoprewarmBlock
		if b.PG {
			target = []fixture.AutoprewarmBlock{pwAutoBlock(t, p, c, "pw_part.heap", 0)}
		}
		pwAutoCapture(t, p, b, c, c, pwAutoDump, 0, false, false, nil, target)
		heldDump := pwAutoHeld(t, p, c, pwAutoDump)
		defer heldDump.Statement.Close()
		pwInsert(t, p, b, c, "pw_part.heap", 1)
		bcRun(t, p, b, c, pwCount(pwCall, 1, "pw_part.heap", "buffer", "main", int64(0), int64(0)))
		pwResident(t, p, b, c, "pw_part.heap", 0, 0, 0)
		before := pwCoordinates(t, p, b, c, "pw_part.heap")
		pwAutoCapture(t, p, b, c, heldDump, pwAutoDump, 1, false, false, target, nil)
		pwSameCoordinates(t, before, pwCoordinates(t, p, b, c, "pw_part.heap"))

		bcDDL(t, p, b, c, "CREATE ROLE pw_auto_smoke", "GRANT USAGE ON SCHEMA pw_part TO pw_auto_smoke", "SET ROLE pw_auto_smoke")
		heldStart := pwAutoHeld(t, p, c, pwAutoStart)
		defer heldStart.Statement.Close()
		if w != nil {
			// No explicit dump can serve as positive periodic readiness evidence.
			w.ClearDump(t, p.Ctx)
		}
		bcRun(t, p, b, c, pwAutoStarted(pwAutoStart, b.PG))
		var pid int
		if w != nil {
			w.ConfirmStart()
			pid = w.Await(t, p.Ctx, func(blocks []fixture.AutoprewarmBlock) bool {
				return slices.Contains(blocks, target[0])
			})
		} else {
			pid = pwAutoLogicalPID(t, p, c, pwAutoStart)
		}
		duplicate := pwAutoDuplicate(pwAutoStart, pid)
		bcBoth(t, p, b, c, duplicate)
		bcRun(t, p, b, heldStart, duplicate)
		bcDDL(t, p, b, c, "RESET ROLE", "REVOKE EXECUTE ON FUNCTION "+pwAutoStartSignature+" FROM PUBLIC", "SET ROLE pw_auto_smoke")
		denied := pwAutoDenied(pwAutoStart, pwAutoStartName)
		bcBoth(t, p, b, c, denied)
		bcRun(t, p, b, heldStart, denied)
		bcDDL(t, p, b, c, "RESET ROLE")
		if b.PG {
			return
		}

		definition := fixture.ExtensionDump(t, p.Ctx, p.Native)
		if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
			t.Fatal(err)
		}
		bcRun(t, p, b, c, fixture.Select("SELECT count(*) AS n FROM pg_extension WHERE extname='pg_prewarm'", []string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))
		if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(definition)); err != nil {
			t.Fatal(err)
		}
		if resident := pwCoordinates(t, p, b, c, "pw_part.heap"); len(resident) != 0 {
			t.Fatal("restored target must be cold", resident)
		}
		pwAutoCapture(t, p, b, c, heldDump, pwAutoDump, 0, false, false, nil, nil)
		bcRun(t, p, b, heldStart, duplicate)
		bcDDL(t, p, b, c, "SET ROLE pw_auto_smoke")
		bcRun(t, p, b, heldStart, denied)
		bcDDL(t, p, b, c, "RESET ROLE")
	})
}
