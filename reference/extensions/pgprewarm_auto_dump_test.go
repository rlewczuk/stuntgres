package reference_test

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceAutoprewarmDump(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"pw_auto_dump_actor"})
	pwScenario(t, true, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		if b.PG {
			worker := fixture.NewAutoprewarmWorker(t, p.Ctx)
			// Own cleanup even if a denied start later enters its body.
			worker.Starting()
		}
		pwCacheInstall(t, p, b, c)
		pwAutoCapture(t, p, b, c, c, pwAutoDump, 0, false, false, nil, nil)
		bcDDL(t, p, b, c, "CREATE UNLOGGED TABLE pw_part.unlogged_heap(k integer)", "CREATE TEMP TABLE pw_auto_local(k integer)",
			"CREATE TABLE pw_part.cold_heap(k integer)", "CREATE ROLE pw_auto_dump_actor", "GRANT USAGE ON SCHEMA pw_part TO pw_auto_dump_actor")
		// 186 modeled int4 tuples cross the logical page boundary. Enlarge
		// only the oracle heap to guarantee the same block numbers exist.
		n := 186
		if b.PG {
			n = 500
		}
		pwInsert(t, p, b, c, "pw_part.heap", n)
		pwInsert(t, p, b, c, "pw_part.unlogged_heap", 1)
		pwInsert(t, p, b, c, "pg_temp.pw_auto_local", 1)
		if extent := pwExtent(t, p, b, c, "pw_part.heap", "main", 2); extent < 2 {
			t.Fatal("fixture lacks main blocks 0 and 1", extent)
		}
		start := int64(0)
		bcRun(t, p, b, c, pwCount(pwCall, 2, "pw_part.heap", "buffer", "main", start, int64(1)))
		bcRun(t, p, b, c, pwCount(pwCall, 1, "pw_part.unlogged_heap", "buffer", "main", start, start))
		bcRun(t, p, b, c, pwCount(pwCall, 1, "pg_temp.pw_auto_local", "buffer", "main", start, start))
		bcRun(t, p, b, c, pwCount(pwCall, 0, "pw_part.cold_heap", "buffer", "main", nil, nil))
		bceClean(t, p, b, c)

		logged0 := pwAutoBlock(t, p, c, "pw_part.heap", 0)
		logged1 := pwAutoBlock(t, p, c, "pw_part.heap", 1)
		unlogged0 := pwAutoBlock(t, p, c, "pw_part.unlogged_heap", 0)
		local0 := pwAutoBlock(t, p, c, "pg_temp.pw_auto_local", 0)
		cold0 := pwAutoBlock(t, p, c, "pw_part.cold_heap", 0)
		resident := []fixture.AutoprewarmBlock{logged0, logged1, unlogged0}
		nonresident := []fixture.AutoprewarmBlock{local0, cold0}
		logged := pwCoordinates(t, p, b, c, "pw_part.heap")
		unlogged := pwCoordinates(t, p, b, c, "pw_part.unlogged_heap")
		if logged[[2]int64{0, 0}] == nil || logged[[2]int64{0, 1}] == nil || unlogged[[2]int64{0, 0}] == nil {
			t.Fatal("seeded main blocks not resident", logged, unlogged)
		}
		if !b.PG && (len(logged) != 2 || len(unlogged) != 1) {
			t.Fatal("unexpected modeled coordinates", logged, unlogged)
		}
		for _, local := range []string{"pg_temp.pw_auto_local", "pw_part.cold_heap"} {
			if got := pwCoordinates(t, p, b, c, local); len(got) != 0 {
				t.Fatal("local or empty relation became shared-resident", local, got)
			}
		}
		pwAutoCaptures(t, p, b, c, pwAutoDump, 3, false, resident, nonresident)
		const source = "SELECT d.dumped FROM pw_part.autoprewarm_dump_now() AS d(dumped)"
		pwAutoCaptures(t, p, b, c, source, 3, false, resident, nonresident)
		if !b.PG {
			pwSameCoordinates(t, logged, pwCoordinates(t, p, b, c, "pw_part.heap"))
			pwSameCoordinates(t, unlogged, pwCoordinates(t, p, b, c, "pw_part.unlogged_heap"))
			ctx, cancel := context.WithCancel(p.Ctx)
			cancel()
			rows, err := c.QueryContext(ctx, pwAutoDump)
			if rows != nil {
				rows.Close()
				t.Fatal("canceled dump exposed a cursor")
			}
			if !errors.Is(err, context.Canceled) {
				t.Fatal("pre-canceled dump", err)
			}
		}
		bcRun(t, p, b, c, pwCount(pwCall, 2, "pw_part.heap", "buffer", "main", start, int64(1)))
		pwAutoCapture(t, p, b, c, c, pwAutoDump, 3, false, false, resident, nonresident)
		// Evict exactly one unpinned coordinate. PostgreSQL read mode leaves
		// shared buffers alone; native's logical read mode readmits the block.
		victim := logged[[2]int64{0, 1}][0]
		bceExact(t, bceCall(t, p, b, c, false, true, "SELECT * FROM bc_part.pg_buffercache_evict($1::integer)", victim), true, false)
		if got := pwCoordinates(t, p, b, c, "pw_part.heap")[[2]int64{0, 1}]; got != nil {
			t.Fatal("eviction did not retire the targeted coordinate", got)
		}
		bcRun(t, p, b, c, pwCount(pwCall, 1, "pw_part.heap", "read", "main", int64(1), int64(1)))
		if !b.PG {
			readmitted := pwCoordinates(t, p, b, c, "pw_part.heap")[[2]int64{0, 1}]
			if readmitted == nil {
				t.Fatal("logical read did not readmit the evicted block")
			}
			pwAutoCapture(t, p, b, c, c, pwAutoDump, 3, false, false, resident, nonresident)
			bceExact(t, bceCall(t, p, b, c, false, true, "SELECT * FROM bc_part.pg_buffercache_evict($1::integer)", readmitted[0]), true, false)
		}
		kept := []fixture.AutoprewarmBlock{logged0, unlogged0}
		excluded := []fixture.AutoprewarmBlock{local0, cold0, logged1}

		heldDump := pwAutoHeld(t, p, c, pwAutoDump)
		defer heldDump.Statement.Close()
		heldStart := pwAutoHeld(t, p, c, pwAutoStart)
		defer heldStart.Statement.Close()
		bcDDL(t, p, b, c, "SET ROLE pw_auto_dump_actor")
		bcBoth(t, p, b, c, fixture.Select("SELECT has_table_privilege('pw_part.heap','SELECT') AS can_read", []string{"can_read"}, []string{"BOOL"}, [][]any{{false}}))
		pwAutoCaptures(t, p, b, c, source, 2, false, kept, excluded)
		before := pwAutoCapture(t, p, b, c, heldDump, pwAutoDump, 2, false, false, kept, excluded)
		bcDDL(t, p, b, c, "RESET ROLE",
			"REVOKE EXECUTE ON FUNCTION pw_part.autoprewarm_start_worker() FROM PUBLIC", "SET ROLE pw_auto_dump_actor")
		startDenied := pwAutoDenied(pwAutoStart, pwAutoStartName)
		pwBodyError(t, p, b, c, startDenied)
		bcRun(t, p, b, heldStart, startDenied)
		if b.PG && !maps.Equal(before, pwAutoFile(t, p)) {
			t.Fatal("denied start replaced the last PostgreSQL image")
		}
		before = pwAutoCapture(t, p, b, c, heldDump, pwAutoDump, 2, false, false, kept, excluded)
		bcDDL(t, p, b, c, "RESET ROLE", "REVOKE EXECUTE ON FUNCTION pw_part.autoprewarm_dump_now() FROM PUBLIC")
		// A wrongly admitted dump would now publish the newly resident block,
		// which is absent from the last successful image.
		bcRun(t, p, b, c, pwCount(pwCall, 1, "pw_part.heap", "buffer", "main", int64(1), int64(1)))
		bcDDL(t, p, b, c, "SET ROLE pw_auto_dump_actor")
		dumpDenied := pwAutoDenied(pwAutoDump, pwAutoDumpName)
		pwBodyError(t, p, b, c, dumpDenied)
		bcRun(t, p, b, heldDump, dumpDenied)
		if b.PG && !maps.Equal(before, pwAutoFile(t, p)) {
			t.Fatal("denied dump replaced the last PostgreSQL image")
		}
		bcDDL(t, p, b, c, "RESET ROLE", "GRANT EXECUTE ON FUNCTION pw_part.autoprewarm_dump_now() TO pw_auto_dump_actor", "SET ROLE pw_auto_dump_actor")
		before = pwAutoCapture(t, p, b, c, heldDump, pwAutoDump, 3, false, false, resident, nonresident)
		bcRun(t, p, b, heldStart, startDenied)
		bcDDL(t, p, b, c, "RESET ROLE", "REVOKE USAGE ON SCHEMA pw_part FROM pw_auto_dump_actor", "SET ROLE pw_auto_dump_actor")
		schemaDenied := pwError(pwAutoDump, "42501", "permission denied for schema pw_part")
		schemaDenied.Diagnostic.Position = "8"
		bcFailure(t, p, b, c, schemaDenied, "prepare")
		if b.PG && !maps.Equal(before, pwAutoFile(t, p)) {
			t.Fatal("schema denial replaced the last PostgreSQL image")
		}
		bcDDL(t, p, b, c, "RESET ROLE", "GRANT USAGE ON SCHEMA pw_part TO pw_auto_dump_actor", "SET ROLE pw_auto_dump_actor")
		pwAutoCapture(t, p, b, c, heldDump, pwAutoDump, 3, false, false, resident, nonresident)
		bcDDL(t, p, b, c, "RESET ROLE")
	})
}
