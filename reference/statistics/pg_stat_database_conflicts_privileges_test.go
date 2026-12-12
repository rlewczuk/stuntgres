package reference_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferencePGStatDatabaseConflictsPrivileges(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"dbconfl_priv_plain", "dbconfl_priv_stats"})

	fixture.StatisticsScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, admin *sql.Conn) {
		reader, err := b.DB.Conn(p.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()

		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = reader.ExecContext(ctx, "RESET ROLE")
			_, _ = admin.ExecContext(ctx, "REVOKE ALL ON pg_catalog.pg_stat_database_conflicts FROM dbconfl_priv_plain, dbconfl_priv_stats")
			_, _ = admin.ExecContext(ctx, "GRANT SELECT ON pg_catalog.pg_stat_database_conflicts TO PUBLIC")
		}()

		fixture.StatisticsExec(t, p, b, admin, "CREATE ROLE dbconfl_priv_plain", 0)
		fixture.StatisticsExec(t, p, b, admin, "CREATE ROLE dbconfl_priv_stats", 0)
		fixture.StatisticsExec(t, p, b, admin, "GRANT pg_read_all_stats TO dbconfl_priv_stats", 0)

		// Ordinary, admin, and pg_read_all_stats readers all see complete unmasked inventory.
		dbConflictsAssertMatchesCatalog(t, p, b, admin, true)
		fixture.StatisticsExec(t, p, b, reader, "SET ROLE dbconfl_priv_plain", 0)
		dbConflictsAssertMatchesCatalog(t, p, b, reader, true)
		fixture.StatisticsExec(t, p, b, reader, "SET ROLE dbconfl_priv_stats", 0)
		dbConflictsAssertMatchesCatalog(t, p, b, reader, true)

		heldStar := bgwriterHeld(t, p, reader, dbConflictsSQL)
		defer heldStar.Statement.Close()
		heldDatname := bgwriterHeld(t, p, reader, "SELECT datname FROM pg_catalog.pg_stat_database_conflicts")
		defer heldDatname.Statement.Close()

		// REVOKE SELECT from PUBLIC denies both ordinary and pg_read_all_stats readers with 42501.
		fixture.StatisticsExec(t, p, b, admin, "REVOKE SELECT ON pg_catalog.pg_stat_database_conflicts FROM PUBLIC", 0)
		denied := dbConflictsDiagnostic("42501", "permission denied for view pg_stat_database_conflicts")
		for _, role := range []string{"dbconfl_priv_plain", "dbconfl_priv_stats"} {
			fixture.StatisticsExec(t, p, b, reader, "SET ROLE "+role, 0)
			for _, exec := range []fixture.Executor{reader, heldStar} {
				_, err := exec.QueryContext(p.Ctx, dbConflictsSQL)
				fixture.AssertDiagnostic(t, err, &denied)
			}
		}

		// Column-only GRANT SELECT (datname) allows datname and denies counters / *.
		fixture.StatisticsExec(t, p, b, admin, "GRANT SELECT (datname) ON pg_catalog.pg_stat_database_conflicts TO dbconfl_priv_plain", 0)
		fixture.StatisticsExec(t, p, b, reader, "SET ROLE dbconfl_priv_plain", 0)
		for _, exec := range []fixture.Executor{reader, heldDatname} {
			rows, err := exec.QueryContext(p.Ctx, "SELECT datname FROM pg_catalog.pg_stat_database_conflicts")
			if err != nil {
				t.Fatalf("column-granted datname failed: %v", err)
			}
			count := 0
			for rows.Next() {
				var name string
				if err := rows.Scan(&name); err != nil {
					t.Fatal(err)
				}
				count++
			}
			rows.Close()
			if count == 0 {
				t.Fatal("expected at least one database row for datname")
			}
		}
		_, err = reader.QueryContext(p.Ctx, "SELECT confl_lock FROM pg_catalog.pg_stat_database_conflicts")
		fixture.AssertDiagnostic(t, err, &denied)
		_, err = heldStar.QueryContext(p.Ctx, dbConflictsSQL)
		fixture.AssertDiagnostic(t, err, &denied)

		var currentDB string
		if err := admin.QueryRowContext(p.Ctx, "SELECT current_database()").Scan(&currentDB); err != nil {
			t.Fatal(err)
		}

		// Native-only: host setter succeeds regardless of borrowed SQL role while SQL ACL denial still applies.
		if !b.PG {
			vec := stuntgres.DatabaseRecoveryConflicts{Lock: 4}
			if err := stuntgres.SetDatabaseRecoveryConflicts(p.Ctx, p.Native, currentDB, vec); err != nil {
				t.Fatalf("host setter should ignore SQL ACLs: %v", err)
			}
			_, err = heldStar.QueryContext(p.Ctx, dbConflictsSQL)
			fixture.AssertDiagnostic(t, err, &denied)
		}

		// Restore PUBLIC SELECT and verify held prepared statement works again.
		fixture.StatisticsExec(t, p, b, admin, "GRANT SELECT ON pg_catalog.pg_stat_database_conflicts TO PUBLIC", 0)
		bag := dbConflictsQueryAll(t, p, b, heldStar, dbConflictsSQL)
		if !b.PG && bag[currentDB].lock != 4 {
			t.Fatalf("expected installed lock=4 after regrant, got %+v", bag[currentDB])
		}
	})
}
