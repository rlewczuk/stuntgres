package reference_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"stuntgres/reference/fixture"
)

func TestReferencePGStatDatabaseConflictsDemand(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"dbconfl_demand_reader"})

	fixture.StatisticsScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, admin *sql.Conn) {
		reader, err := b.DB.Conn(p.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()

		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = reader.ExecContext(ctx, "ROLLBACK")
			_, _ = reader.ExecContext(ctx, "RESET ROLE")
			for _, g := range dbConflictsGetters {
				_, _ = admin.ExecContext(ctx, "GRANT EXECUTE ON FUNCTION pg_catalog."+g.routine+"(oid) TO PUBLIC")
			}
		}()

		fixture.StatisticsExec(t, p, b, admin, "CREATE ROLE dbconfl_demand_reader", 0)
		fixture.StatisticsExec(t, p, b, reader, "SET ROLE dbconfl_demand_reader", 0)

		// Serially revoke EXECUTE on each of the 6 exact getters.
		for _, g := range dbConflictsGetters {
			fixture.StatisticsExec(t, p, b, admin, "REVOKE EXECUTE ON FUNCTION pg_catalog."+g.routine+"(oid) FROM PUBLIC", 0)
			denied := dbConflictsDiagnostic("42501", "permission denied for function "+g.routine)

			// Identity and presence-only queries need no getter EXECUTE.
			for _, okQuery := range []string{
				"SELECT datid, datname FROM pg_catalog.pg_stat_database_conflicts",
				"SELECT count(*) FROM pg_catalog.pg_stat_database_conflicts",
				"SELECT 1 FROM pg_catalog.pg_stat_database_conflicts",
			} {
				rows, err := reader.QueryContext(p.Ctx, okQuery)
				if err != nil {
					t.Fatalf("%s failed while %s revoked: %v", okQuery, g.routine, err)
				}
				rows.Close()
			}

			// Projection, predicate, ORDER BY, aggregate, and WHERE FALSE referencing the revoked column deny 42501.
			for _, denyQuery := range []string{
				"SELECT " + g.col + " FROM pg_catalog.pg_stat_database_conflicts",
				"SELECT datname FROM pg_catalog.pg_stat_database_conflicts WHERE " + g.col + " >= 0",
				"SELECT datname FROM pg_catalog.pg_stat_database_conflicts ORDER BY " + g.col,
				"SELECT sum(" + g.col + ") FROM pg_catalog.pg_stat_database_conflicts",
				"SELECT " + g.col + " FROM pg_catalog.pg_stat_database_conflicts WHERE FALSE",
			} {
				held := bgwriterHeld(t, p, reader, denyQuery)
				for _, exec := range []fixture.Executor{reader, held} {
					rows, err := exec.QueryContext(p.Ctx, denyQuery)
					if rows != nil {
						rows.Close()
					}
					fixture.AssertDiagnostic(t, err, &denied)
				}
				held.Statement.Close()
			}

			// Another unrevoked counter column remains readable.
			otherCol := dbConflictsGetters[(g.slot-2+1)%len(dbConflictsGetters)].col
			rows, err := reader.QueryContext(p.Ctx, "SELECT "+otherCol+" FROM pg_catalog.pg_stat_database_conflicts")
			if err != nil {
				t.Fatalf("unrelated counter %s failed while %s revoked: %v", otherCol, g.routine, err)
			}
			rows.Close()

			// Frontier join denies before earlier cumulative source.
			joinQuery := "SELECT b.buffers_clean, c." + g.col + " FROM pg_catalog.pg_stat_bgwriter b, pg_catalog.pg_stat_database_conflicts c"
			rows, err = reader.QueryContext(p.Ctx, joinQuery)
			if rows != nil {
				rows.Close()
			}
			fixture.AssertDiagnostic(t, err, &denied)

			// Regrant and verify immediate recovery.
			fixture.StatisticsExec(t, p, b, admin, "GRANT EXECUTE ON FUNCTION pg_catalog."+g.routine+"(oid) TO PUBLIC", 0)
			rows, err = reader.QueryContext(p.Ctx, "SELECT "+g.col+" FROM pg_catalog.pg_stat_database_conflicts")
			if err != nil {
				t.Fatalf("%s failed after regrant: %v", g.col, err)
			}
			rows.Close()
		}

		// stats_fetch_consistency modes: none, cache, snapshot.
		for _, mode := range []string{"none", "cache", "snapshot"} {
			fixture.StatisticsExec(t, p, b, reader, "SET stats_fetch_consistency="+mode, 0)
			fixture.StatisticsExec(t, p, b, reader, "BEGIN", 0)
			dbConflictsAssertMatchesCatalog(t, p, b, reader, true)
			fixture.StatisticsExec(t, p, b, reader, "ROLLBACK", 0)
		}
	})
}
