package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferencePGStatDatabaseConflictsLifecycle(t *testing.T) {
	dbs := []string{"dbconfl_life_a", "dbconfl_life_tmpl", "dbconfl_life_noconn"}
	fixture.DatabaseReferenceCleanup(t, &dbs)
	fixture.RoleReferenceCleanup(t, []string{"dbconfl_role_only"})

	fixture.StatisticsScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		held := bgwriterHeld(t, p, c, dbConflictsSQL)
		defer held.Statement.Close()

		// Create unique disposable databases: normal, template, and ALLOW_CONNECTIONS=false,
		// plus a similarly named role (must never produce a row).
		fixture.StatisticsExec(t, p, b, c, "CREATE ROLE dbconfl_role_only", 0)
		fixture.StatisticsExec(t, p, b, c, "CREATE DATABASE dbconfl_life_a", 0)
		fixture.StatisticsExec(t, p, b, c, "CREATE DATABASE dbconfl_life_tmpl IS_TEMPLATE true", 0)
		fixture.StatisticsExec(t, p, b, c, "CREATE DATABASE dbconfl_life_noconn ALLOW_CONNECTIONS false", 0)

		bag := dbConflictsAssertMatchesCatalog(t, p, b, c, true)
		for _, name := range dbs {
			if _, ok := bag[name]; !ok {
				t.Fatalf("expected database %q in pg_stat_database_conflicts", name)
			}
		}
		if _, ok := bag["dbconfl_role_only"]; ok {
			t.Fatal("role name leaked into pg_stat_database_conflicts")
		}
		firstOID := bag["dbconfl_life_a"].datid

		// Prepared re-execution sees current catalog identity.
		prepBag := dbConflictsQueryAll(t, p, b, held, dbConflictsSQL)
		if prepBag["dbconfl_life_a"].datid != firstOID {
			t.Fatalf("prepared re-execution mismatch: %+v", prepBag["dbconfl_life_a"])
		}

		// Native-only: install nonzero conflicts, retain open Rows, then drop & recreate.
		var retained *sql.Rows
		if !b.PG {
			vec := stuntgres.DatabaseRecoveryConflicts{Tablespace: 2, Lock: 3, Snapshot: 5, BufferPin: 7, Deadlock: 11, ActiveLogicalSlot: 13}
			if err := stuntgres.SetDatabaseRecoveryConflicts(p.Ctx, p.Native, "dbconfl_life_a", vec); err != nil {
				t.Fatal(err)
			}
			var err error
			retained, err = c.QueryContext(p.Ctx, dbConflictsSQL)
			if err != nil {
				t.Fatal(err)
			}
			defer retained.Close()
		}

		// Drop and recreate dbconfl_life_a: identity changes and conflicts start at 0.
		fixture.StatisticsExec(t, p, b, c, "DROP DATABASE dbconfl_life_a", 0)
		afterDrop := dbConflictsAssertMatchesCatalog(t, p, b, c, false)
		if _, ok := afterDrop["dbconfl_life_a"]; ok {
			t.Fatal("dropped database still present")
		}

		fixture.StatisticsExec(t, p, b, c, "CREATE DATABASE dbconfl_life_a", 0)
		afterRecreate := dbConflictsAssertMatchesCatalog(t, p, b, c, false)
		recreated, ok := afterRecreate["dbconfl_life_a"]
		if !ok {
			t.Fatal("recreated database missing")
		}
		if recreated.datid == firstOID {
			t.Fatalf("recreated database reused old OID %d", firstOID)
		}
		if !recreated.isAllZero() {
			t.Fatalf("recreated database inherited old conflict history: %+v", recreated)
		}

		// Prepared statement sees recreated OID and zero counters.
		prepAfter := dbConflictsQueryAll(t, p, b, held, dbConflictsSQL)
		if prepAfter["dbconfl_life_a"].datid != recreated.datid || !prepAfter["dbconfl_life_a"].isAllZero() {
			t.Fatalf("prepared statement did not observe recreated identity: %+v", prepAfter["dbconfl_life_a"])
		}

		// Retained native Rows stay immutable across drop/recreate.
		if !b.PG {
			oldRows := dbConflictsReadRows(t, retained, false)
			foundOld := false
			for _, r := range oldRows {
				if r.datname == "dbconfl_life_a" {
					foundOld = true
					if r.datid != firstOID || r.tablespace != 2 || r.lock != 3 || r.snapshot != 5 || r.bufferpin != 7 || r.deadlock != 11 || r.activeLogicalSlot != 13 {
						t.Fatalf("retained Rows mutated: %+v", r)
					}
				}
			}
			if !foundOld {
				t.Fatal("retained Rows lost pre-drop database")
			}
		}

		// Clean up template flag before DatabaseReferenceCleanup drops it.
		fixture.StatisticsExec(t, p, b, c, "ALTER DATABASE dbconfl_life_tmpl WITH IS_TEMPLATE false", 0)
	})
}
