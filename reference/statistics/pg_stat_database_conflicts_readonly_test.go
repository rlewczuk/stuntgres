package reference_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"stuntgres/reference/fixture"
)

func TestReferencePGStatDatabaseConflictsReadOnly(t *testing.T) {
	dbs := []string{"dbconfl_ro_disp"}
	fixture.DatabaseReferenceCleanup(t, &dbs)
	fixture.RoleReferenceCleanup(t, []string{"dbconfl_ro_plain"})

	fixture.StatisticsScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		plain, err := b.DB.Conn(p.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer plain.Close()

		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = plain.ExecContext(ctx, "ROLLBACK")
			_, _ = plain.ExecContext(ctx, "RESET ROLE")
			_, _ = c.ExecContext(ctx, "ROLLBACK")
		}()

		fixture.StatisticsExec(t, p, b, c, "CREATE ROLE dbconfl_ro_plain", 0)
		fixture.StatisticsExec(t, p, b, c, "CREATE DATABASE dbconfl_ro_disp", 0)
		fixture.StatisticsExec(t, p, b, plain, "SET ROLE dbconfl_ro_plain", 0)

		runErr := func(conn *sql.Conn, query string, want fixture.Diagnostic, prepared bool, stage string) {
			t.Helper()
			step := fixture.ErrorDiagnostic(query, want)
			step.Prepared = prepared
			step.ErrorStage = stage
			fixture.RunStep(t, p.Ctx, conn, b.Recorder, step)
		}

		// Computed-column INSERT and UPDATE reject with 0A000 + exact Detail (direct & prepared).
		for _, g := range dbConflictsGetters {
			for _, prepared := range []bool{false, true} {
				stage := "execute"
				if prepared {
					stage = "prepare"
				}
				runErr(c, "INSERT INTO pg_catalog.pg_stat_database_conflicts("+g.col+") VALUES (0)", dbConflictsComputedDiagnostic("insert into", g.col), prepared, stage)
				runErr(c, "UPDATE pg_catalog.pg_stat_database_conflicts SET "+g.col+" = 0", dbConflictsComputedDiagnostic("update", g.col), prepared, stage)
				runErr(c, "UPDATE pg_catalog.pg_stat_database_conflicts SET "+g.col+" = 0 WHERE FALSE", dbConflictsComputedDiagnostic("update", g.col), prepared, stage)
				runErr(c, "UPDATE pg_catalog.pg_stat_database_conflicts SET datname = datname, "+g.col+" = 0 WHERE FALSE", dbConflictsComputedDiagnostic("update", g.col), prepared, stage)
			}
		}

		// Untargeted INSERT targets all 8 columns and fails on the first computed column (confl_tablespace).
		for _, prepared := range []bool{false, true} {
			stage := "execute"
			if prepared {
				stage = "prepare"
			}
			runErr(c, "INSERT INTO pg_catalog.pg_stat_database_conflicts VALUES (1, 'x', 0, 0, 0, 0, 0, 0)", dbConflictsComputedDiagnostic("insert into", "confl_tablespace"), prepared, stage)
		}

		// Ordinary-role direct UPDATE/DELETE/INSERT reject with 42501.
		denied := dbConflictsDiagnostic("42501", "permission denied for view pg_stat_database_conflicts")
		for _, query := range []string{
			"UPDATE pg_catalog.pg_stat_database_conflicts SET datname = datname WHERE FALSE",
			"DELETE FROM pg_catalog.pg_stat_database_conflicts WHERE FALSE",
			"INSERT INTO pg_catalog.pg_stat_database_conflicts(datid, datname) VALUES (999999, 'x')",
		} {
			for _, prepared := range []bool{false, true} {
				runErr(plain, query, denied, prepared, "execute")
			}
		}

		// TRUNCATE rejects with 42809.
		truncDiag := dbConflictsDiagnostic("42809", `"pg_stat_database_conflicts" is not a table`)
		for _, prepared := range []bool{false, true} {
			runErr(c, "TRUNCATE pg_catalog.pg_stat_database_conflicts", truncDiag, prepared, "execute")
		}

		// COPY FROM STDIN rejects with 42809 + Hint.
		pool := p.Native
		if b.PG {
			pool = p.CopyPostgres
		}
		copyConn, err := pool.Conn(p.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer copyConn.Close()
		res, err := fixture.CopyFrom(p.Ctx, copyConn, b.PG, "COPY pg_catalog.pg_stat_database_conflicts(datid, datname) FROM STDIN", strings.NewReader("1\tx\n"))
		copyDiag := dbConflictsDiagnostic("42809", `cannot copy to view "pg_stat_database_conflicts"`)
		copyDiag.Hint = "To enable copying to a view, provide an INSTEAD OF INSERT trigger."
		fixture.AssertDiagnostic(t, err, &copyDiag)
		if res.Count != 0 || res.CommandTag != "" {
			t.Fatalf("failed COPY published effects: %+v", res)
		}

		// Read-only transaction rejects direct UPDATE/DELETE with 25006.
		for _, tc := range []struct{ query, op string }{
			{"UPDATE pg_catalog.pg_stat_database_conflicts SET datname = datname WHERE FALSE", "UPDATE"},
			{"DELETE FROM pg_catalog.pg_stat_database_conflicts WHERE FALSE", "DELETE"},
		} {
			fixture.StatisticsExec(t, p, b, c, "BEGIN READ ONLY", 0)
			runErr(c, tc.query, dbConflictsDiagnostic("25006", "cannot execute "+tc.op+" in a read-only transaction"), false, "execute")
			fixture.StatisticsExec(t, p, b, c, "ROLLBACK", 0)
		}

		// Superuser direct UPDATE/DELETE WHERE FALSE and modifying CTE affect 0 rows.
		fixture.StatisticsExec(t, p, b, c, "UPDATE pg_catalog.pg_stat_database_conflicts SET datname = datname WHERE FALSE", 0)
		fixture.StatisticsExec(t, p, b, c, "DELETE FROM pg_catalog.pg_stat_database_conflicts WHERE FALSE", 0)
		rows, err := c.QueryContext(p.Ctx, "WITH u AS (UPDATE pg_catalog.pg_stat_database_conflicts SET datname = datname WHERE FALSE RETURNING datid) SELECT * FROM u")
		if err != nil {
			t.Fatalf("modifying CTE WHERE FALSE failed: %v", err)
		}
		if rows.Next() || rows.Err() != nil {
			t.Fatalf("modifying CTE WHERE FALSE returned rows: %v", rows.Err())
		}
		rows.Close()

		// Superuser genuine direct UPDATE & DELETE on disposable database row with RETURNING and ROLLBACK.
		fixture.StatisticsExec(t, p, b, c, "BEGIN", 0)
		var retOID any
		var retName string
		if err := c.QueryRowContext(p.Ctx, "UPDATE pg_catalog.pg_stat_database_conflicts SET datname = 'dbconfl_ro_disp_renamed' WHERE datname = 'dbconfl_ro_disp' RETURNING datid, datname").Scan(&retOID, &retName); err != nil {
			t.Fatalf("direct UPDATE RETURNING failed: %v", err)
		}
		if scanOIDCell(t, retOID) <= 0 || retName != "dbconfl_ro_disp_renamed" {
			t.Fatalf("direct UPDATE RETURNING mismatch: oid=%v name=%q", retOID, retName)
		}
		fixture.StatisticsExec(t, p, b, c, "ROLLBACK", 0)

		fixture.StatisticsExec(t, p, b, c, "BEGIN", 0)
		if err := c.QueryRowContext(p.Ctx, "DELETE FROM pg_catalog.pg_stat_database_conflicts WHERE datname = 'dbconfl_ro_disp' RETURNING datid, datname").Scan(&retOID, &retName); err != nil {
			t.Fatalf("direct DELETE RETURNING failed: %v", err)
		}
		if scanOIDCell(t, retOID) <= 0 || retName != "dbconfl_ro_disp" {
			t.Fatalf("direct DELETE RETURNING mismatch: oid=%v name=%q", retOID, retName)
		}
		fixture.StatisticsExec(t, p, b, c, "ROLLBACK", 0)

		// After ROLLBACK, disposable database is still intact.
		bag := dbConflictsAssertMatchesCatalog(t, p, b, c, true)
		if _, ok := bag["dbconfl_ro_disp"]; !ok {
			t.Fatal("disposable database missing after ROLLBACK")
		}

		// Native-only retained boundaries: direct-column INSERT and computed column in WHERE/RETURNING.
		if !b.PG {
			runErr(c, "INSERT INTO pg_catalog.pg_stat_database_conflicts(datid, datname) VALUES (999999, 'x')", dbConflictsDiagnostic("0A000", "catalog source mutation is unsupported"), false, "execute")
			for _, q := range []string{
				"UPDATE pg_catalog.pg_stat_database_conflicts SET datname = datname WHERE confl_lock = 0",
				"DELETE FROM pg_catalog.pg_stat_database_conflicts WHERE confl_lock = 0",
				"UPDATE pg_catalog.pg_stat_database_conflicts SET datname = datname WHERE FALSE RETURNING confl_lock",
			} {
				_, err := c.ExecContext(p.Ctx, q)
				fixture.State(t, err, "0A000")
			}
		}
	})
}
