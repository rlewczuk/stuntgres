package reference_test

import (
	"bytes"
	"context"
	"database/sql"
	"testing"
	"time"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferencePGStatDatabaseConflictsFeatureSmoke(t *testing.T) {
	dbs := []string{"dbconfl_smoke_db"}
	fixture.DatabaseReferenceCleanup(t, &dbs)
	fixture.RoleReferenceCleanup(t, []string{"dbconfl_smoke_reader"})

	fixture.StatisticsScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		reader, err := b.DB.Conn(p.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = reader.ExecContext(ctx, "RESET ROLE")
			_, _ = c.ExecContext(ctx, "GRANT EXECUTE ON FUNCTION pg_catalog.pg_stat_get_db_conflict_lock(oid) TO PUBLIC")
		}()

		// Direct & prepared SELECT * inventory and primary zeros.
		held := bgwriterHeld(t, p, c, dbConflictsSQL)
		defer held.Statement.Close()
		dbConflictsAssertMatchesCatalog(t, p, b, c, true)
		dbConflictsAssertMatchesCatalog(t, p, b, held, true)

		// Create and drop unique database.
		fixture.StatisticsExec(t, p, b, c, "CREATE DATABASE dbconfl_smoke_db", 0)
		if _, ok := dbConflictsAssertMatchesCatalog(t, p, b, c, true)["dbconfl_smoke_db"]; !ok {
			t.Fatal("created database missing")
		}
		fixture.StatisticsExec(t, p, b, c, "DROP DATABASE dbconfl_smoke_db", 0)
		if _, ok := dbConflictsAssertMatchesCatalog(t, p, b, c, true)["dbconfl_smoke_db"]; ok {
			t.Fatal("dropped database still present")
		}

		// Computed UPDATE rejects with 0A000 + exact Detail; superuser direct UPDATE WHERE FALSE affects 0.
		step := fixture.ErrorDiagnostic(
			"UPDATE pg_catalog.pg_stat_database_conflicts SET confl_lock = 0 WHERE FALSE",
			dbConflictsComputedDiagnostic("update", "confl_lock"),
		)
		fixture.RunStep(t, p.Ctx, c, b.Recorder, step)
		fixture.StatisticsExec(t, p, b, c, "UPDATE pg_catalog.pg_stat_database_conflicts SET datname = datname WHERE FALSE", 0)

		// Per-getter EXECUTE revoke 42501 / regrant.
		fixture.StatisticsExec(t, p, b, c, "CREATE ROLE dbconfl_smoke_reader", 0)
		fixture.StatisticsExec(t, p, b, reader, "SET ROLE dbconfl_smoke_reader", 0)
		fixture.StatisticsExec(t, p, b, c, "REVOKE EXECUTE ON FUNCTION pg_catalog.pg_stat_get_db_conflict_lock(oid) FROM PUBLIC", 0)
		denied := dbConflictsDiagnostic("42501", "permission denied for function pg_stat_get_db_conflict_lock")
		_, err = reader.QueryContext(p.Ctx, "SELECT confl_lock FROM pg_catalog.pg_stat_database_conflicts")
		fixture.AssertDiagnostic(t, err, &denied)
		fixture.StatisticsExec(t, p, b, c, "GRANT EXECUTE ON FUNCTION pg_catalog.pg_stat_get_db_conflict_lock(oid) TO PUBLIC", 0)
		rows, err := reader.QueryContext(p.Ctx, "SELECT confl_lock FROM pg_catalog.pg_stat_database_conflicts")
		if err != nil {
			t.Fatal(err)
		}
		rows.Close()

		// Native-only: simulated vector -> pg_stat_database.conflicts = 41, zero clear, Dump/Reset/Restore round-trip.
		if !b.PG {
			var currentDB string
			if err := c.QueryRowContext(p.Ctx, "SELECT current_database()").Scan(&currentDB); err != nil {
				t.Fatal(err)
			}
			fixture.StatisticsExec(t, p, b, c, "SET stats_fetch_consistency=none", 0)
			fixture.StatisticsExec(t, p, b, c, "CREATE TABLE dbconfl_smoke_sentinel(v integer)", 0)
			fixture.StatisticsExec(t, p, b, c, "INSERT INTO dbconfl_smoke_sentinel VALUES (37)", 1)

			vec := stuntgres.DatabaseRecoveryConflicts{Tablespace: 2, Lock: 3, Snapshot: 5, BufferPin: 7, Deadlock: 11, ActiveLogicalSlot: 13}
			if err := stuntgres.SetDatabaseRecoveryConflicts(p.Ctx, p.Native, currentDB, vec); err != nil {
				t.Fatal(err)
			}
			var agg int64
			if err := c.QueryRowContext(p.Ctx, "SELECT conflicts FROM pg_catalog.pg_stat_database WHERE datname = current_database()").Scan(&agg); err != nil {
				t.Fatal(err)
			}
			if agg != 41 {
				t.Fatalf("expected conflicts=41, got %d", agg)
			}
			if err := stuntgres.SetDatabaseRecoveryConflicts(p.Ctx, p.Native, currentDB, stuntgres.DatabaseRecoveryConflicts{}); err != nil {
				t.Fatal(err)
			}
			if !dbConflictsQueryAll(t, p, b, c, dbConflictsSQL)[currentDB].isAllZero() {
				t.Fatal("expected zero-clear to clear conflicts")
			}

			var dump bytes.Buffer
			if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
				t.Fatal(err)
			}
			if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
				t.Fatal(err)
			}
			if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(dump.Bytes())); err != nil {
				t.Fatal(err)
			}
			var sentinel int64
			if err := c.QueryRowContext(p.Ctx, "SELECT v FROM dbconfl_smoke_sentinel").Scan(&sentinel); err != nil || sentinel != 37 {
				t.Fatalf("sentinel round-trip mismatch: %d (%v)", sentinel, err)
			}
		}
	})
}
