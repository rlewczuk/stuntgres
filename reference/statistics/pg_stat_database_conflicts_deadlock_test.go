package reference_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func runTwoSessionDeadlockCycle(t *testing.T, p *fixture.Pair, b fixture.Backend, admin *sql.Conn, tableA, tableB string) {
	t.Helper()
	c1, err := b.DB.Conn(p.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer c1.Close()
	c2, err := b.DB.Conn(p.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()

	var pid1, pid2 int
	var oidA, oidB, dbOID int64
	if err := c1.QueryRowContext(p.Ctx, "SELECT pg_backend_pid()").Scan(&pid1); err != nil {
		t.Fatal(err)
	}
	if err := c2.QueryRowContext(p.Ctx, "SELECT pg_backend_pid()").Scan(&pid2); err != nil {
		t.Fatal(err)
	}
	var rawA, rawB, rawDB any
	if err := admin.QueryRowContext(p.Ctx, "SELECT '"+tableA+"'::regclass::oid, '"+tableB+"'::regclass::oid, (SELECT oid FROM pg_database WHERE datname = current_database())").Scan(&rawA, &rawB, &rawDB); err != nil {
		t.Fatal(err)
	}
	oidA, oidB, dbOID = scanOIDCell(t, rawA), scanOIDCell(t, rawB), scanOIDCell(t, rawDB)

	fixture.StatisticsExec(t, p, b, c1, "BEGIN", 0)
	fixture.StatisticsExec(t, p, b, c2, "BEGIN", 0)
	fixture.StatisticsExec(t, p, b, c1, "LOCK TABLE "+tableA+" IN ACCESS EXCLUSIVE MODE", 0)
	fixture.StatisticsExec(t, p, b, c2, "LOCK TABLE "+tableB+" IN ACCESS EXCLUSIVE MODE", 0)

	done1 := make(chan struct{})
	left := fixture.LockOperation(t, p.Ctx, func(ctx context.Context) fixture.RelationOutcome {
		defer close(done1)
		_, err := c1.ExecContext(ctx, "LOCK TABLE "+tableB+" IN ACCESS EXCLUSIVE MODE")
		return fixture.RelationOutcome{Err: err}
	})

	// Wait deterministically until c1 is queued on tableB before c2 completes the cycle.
	fixture.RelationLockPending(t, p, b, pid1, pid2, oidB, "AccessExclusiveLock", done1)

	right := fixture.LockOperation(t, p.Ctx, func(ctx context.Context) fixture.RelationOutcome {
		_, err := c2.ExecContext(ctx, "LOCK TABLE "+tableA+" IN ACCESS EXCLUSIVE MODE")
		return fixture.RelationOutcome{Err: err}
	})

	err1, err2 := left().Err, right().Err
	if err1 != nil {
		_, _ = c1.ExecContext(p.Ctx, "ROLLBACK")
	} else {
		_, _ = c1.ExecContext(p.Ctx, "COMMIT")
	}
	if err2 != nil {
		_, _ = c2.ExecContext(p.Ctx, "ROLLBACK")
	} else {
		_, _ = c2.ExecContext(p.Ctx, "COMMIT")
	}

	if (err1 == nil) == (err2 == nil) {
		t.Fatalf("expected exactly one deadlock victim: c1=%v c2=%v", err1, err2)
	}
	victim := 0
	victimErr := err1
	if err2 != nil {
		victim = 1
		victimErr = err2
	}
	if b.PG {
		fixture.DeadlockPhysical(t, victimErr, []int{pid1, pid2}, map[int64]bool{oidA: true, oidB: true}, dbOID, nil, victim, "table", "")
	} else {
		fixture.DeadlockPublicError(t, victimErr, "")
	}
}

func TestReferencePGStatDatabaseConflictsDeadlock(t *testing.T) {
	fixture.StatisticsScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		fixture.StatisticsExec(t, p, b, c, "CREATE TABLE dbconfl_dl_a(id int)", 0)
		fixture.StatisticsExec(t, p, b, c, "CREATE TABLE dbconfl_dl_b(id int)", 0)

		var currentDB string
		if err := c.QueryRowContext(p.Ctx, "SELECT current_database()").Scan(&currentDB); err != nil {
			t.Fatal(err)
		}

		// First real deadlock cycle: baseline recovery conflicts stay all zeros.
		runTwoSessionDeadlockCycle(t, p, b, c, "dbconfl_dl_a", "dbconfl_dl_b")
		fixture.StatisticsExec(t, p, b, c, "SET stats_fetch_consistency=none", 0)
		bag := dbConflictsQueryAll(t, p, b, c, dbConflictsSQL)
		if !bag[currentDB].isAllZero() {
			t.Fatalf("ordinary deadlock incremented recovery conflicts: %+v", bag[currentDB])
		}

		// Native-only phase: install Deadlock=11, trigger another real ordinary deadlock,
		// and verify confl_deadlock stays 11 while pg_stat_database.deadlocks increments.
		if !b.PG {
			var deadlocksBefore int64
			if err := c.QueryRowContext(p.Ctx, "SELECT deadlocks FROM pg_catalog.pg_stat_database WHERE datname = current_database()").Scan(&deadlocksBefore); err != nil {
				t.Fatal(err)
			}
			vec := stuntgres.DatabaseRecoveryConflicts{Deadlock: 11}
			if err := stuntgres.SetDatabaseRecoveryConflicts(p.Ctx, p.Native, currentDB, vec); err != nil {
				t.Fatal(err)
			}
			runTwoSessionDeadlockCycle(t, p, b, c, "dbconfl_dl_a", "dbconfl_dl_b")

			bagAfter := dbConflictsQueryAll(t, p, b, c, dbConflictsSQL)
			if bagAfter[currentDB].deadlock != 11 {
				t.Fatalf("ordinary deadlock mutated confl_deadlock: got %d, want 11", bagAfter[currentDB].deadlock)
			}
			ctx, cancel := context.WithTimeout(p.Ctx, fixture.Liveness)
			defer cancel()
			tick := time.NewTicker(time.Millisecond)
			defer tick.Stop()
			for {
				var deadlocksAfter int64
				if err := c.QueryRowContext(ctx, "SELECT deadlocks FROM pg_catalog.pg_stat_database WHERE datname = current_database()").Scan(&deadlocksAfter); err != nil {
					t.Fatal(err)
				}
				if deadlocksAfter > deadlocksBefore {
					break
				}
				select {
				case <-ctx.Done():
					t.Fatalf("pg_stat_database.deadlocks did not increment beyond %d", deadlocksBefore)
				case <-tick.C:
				}
			}
		}
	})
}
