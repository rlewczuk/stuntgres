package reference_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"math"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferencePGStatDatabaseConflictsNativeControls(t *testing.T) {
	dbs := []string{"dbconfl_ctrl_peer", "dbconfl_ctrl_clone", "dbconfl_ctrl_dest"}
	fixture.DatabaseReferenceCleanup(t, &dbs)

	fixture.StatisticsScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		// Dual-mode baseline: fresh primary has zero recovery conflicts.
		dbConflictsAssertMatchesCatalog(t, p, b, c, true)

		if b.PG {
			return
		}

		var currentDB string
		if err := c.QueryRowContext(p.Ctx, "SELECT current_database()").Scan(&currentDB); err != nil {
			t.Fatal(err)
		}
		fixture.StatisticsExec(t, p, b, c, "CREATE DATABASE dbconfl_ctrl_peer", 0)
		fixture.StatisticsExec(t, p, b, c, "CREATE TABLE dbconfl_sentinel(v integer)", 0)
		fixture.StatisticsExec(t, p, b, c, "INSERT INTO dbconfl_sentinel VALUES (37)", 1)
		fixture.StatisticsExec(t, p, b, c, "SET stats_fetch_consistency=none", 0)

		// Vector (2,3,5,7,11,13) -> exact 6 cells and pg_stat_database.conflicts = 41.
		vec := stuntgres.DatabaseRecoveryConflicts{
			Tablespace:        2,
			Lock:              3,
			Snapshot:          5,
			BufferPin:         7,
			Deadlock:          11,
			ActiveLogicalSlot: 13,
		}
		if err := stuntgres.SetDatabaseRecoveryConflicts(p.Ctx, p.Native, currentDB, vec); err != nil {
			t.Fatal(err)
		}
		bag := dbConflictsQueryAll(t, p, b, c, dbConflictsSQL)
		got := bag[currentDB]
		if got.tablespace != 2 || got.lock != 3 || got.snapshot != 5 || got.bufferpin != 7 || got.deadlock != 11 || got.activeLogicalSlot != 13 {
			t.Fatalf("vector mismatch: %+v", got)
		}
		if !bag["dbconfl_ctrl_peer"].isAllZero() {
			t.Fatalf("peer database contaminated: %+v", bag["dbconfl_ctrl_peer"])
		}
		var agg int64
		if err := c.QueryRowContext(p.Ctx, "SELECT conflicts FROM pg_catalog.pg_stat_database WHERE datname = current_database()").Scan(&agg); err != nil {
			t.Fatal(err)
		}
		if agg != 41 {
			t.Fatalf("pg_stat_database.conflicts: got %d, want 41", agg)
		}

		// Six one-hot vectors including ActiveLogicalSlot.
		oneHots := []stuntgres.DatabaseRecoveryConflicts{
			{Tablespace: 1},
			{Lock: 1},
			{Snapshot: 1},
			{BufferPin: 1},
			{Deadlock: 1},
			{ActiveLogicalSlot: 1},
		}
		for i, oh := range oneHots {
			if err := stuntgres.SetDatabaseRecoveryConflicts(p.Ctx, p.Native, currentDB, oh); err != nil {
				t.Fatalf("one-hot %d failed: %v", i, err)
			}
			if err := c.QueryRowContext(p.Ctx, "SELECT conflicts FROM pg_catalog.pg_stat_database WHERE datname = current_database()").Scan(&agg); err != nil {
				t.Fatal(err)
			}
			if agg != 1 {
				t.Fatalf("one-hot %d aggregate: got %d, want 1", i, agg)
			}
		}

		// Re-install (2,3,5,7,11,13) and peer (1,0,0,0,0,0), then test snapshots & retained Rows.
		if err := stuntgres.SetDatabaseRecoveryConflicts(p.Ctx, p.Native, currentDB, vec); err != nil {
			t.Fatal(err)
		}
		if err := stuntgres.SetDatabaseRecoveryConflicts(p.Ctx, p.Native, "dbconfl_ctrl_peer", stuntgres.DatabaseRecoveryConflicts{Tablespace: 1}); err != nil {
			t.Fatal(err)
		}
		retained, err := c.QueryContext(p.Ctx, dbConflictsSQL)
		if err != nil {
			t.Fatal(err)
		}
		defer retained.Close()

		// Snapshot mode retains cut captured by an earlier cumulative source (pg_stat_bgwriter).
		snapConn, err := b.DB.Conn(p.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer snapConn.Close()
		fixture.StatisticsExec(t, p, b, snapConn, "SET stats_fetch_consistency=snapshot", 0)
		fixture.StatisticsExec(t, p, b, snapConn, "BEGIN", 0)
		var bg int64
		if err := snapConn.QueryRowContext(p.Ctx, "SELECT buffers_clean FROM pg_catalog.pg_stat_bgwriter").Scan(&bg); err != nil {
			t.Fatal(err)
		}

		// Zero-clear clears only the six counters without invalidating snapshot reader or retained Rows.
		var resetBefore sql.NullTime
		if err := c.QueryRowContext(p.Ctx, "SELECT stats_reset FROM pg_catalog.pg_stat_database WHERE datname = current_database()").Scan(&resetBefore); err != nil {
			t.Fatal(err)
		}
		if err := stuntgres.SetDatabaseRecoveryConflicts(p.Ctx, p.Native, currentDB, stuntgres.DatabaseRecoveryConflicts{}); err != nil {
			t.Fatal(err)
		}
		var resetAfter sql.NullTime
		if err := c.QueryRowContext(p.Ctx, "SELECT stats_reset FROM pg_catalog.pg_stat_database WHERE datname = current_database()").Scan(&resetAfter); err != nil {
			t.Fatal(err)
		}
		if resetBefore != resetAfter {
			t.Fatalf("zero-clear modified stats_reset: %v -> %v", resetBefore, resetAfter)
		}
		if !dbConflictsQueryAll(t, p, b, c, dbConflictsSQL)[currentDB].isAllZero() {
			t.Fatal("none-mode reader did not see zero-clear")
		}
		snapBag := dbConflictsQueryAll(t, p, b, snapConn, dbConflictsSQL)
		if snapBag[currentDB].deadlock != 11 {
			t.Fatalf("snapshot reader lost cross-source captured conflicts: %+v", snapBag[currentDB])
		}
		fixture.StatisticsExec(t, p, b, snapConn, "ROLLBACK", 0)

		// Retained Rows still hold pre-clear vector.
		for _, r := range dbConflictsReadRows(t, retained, false) {
			if r.datname == currentDB && r.deadlock != 11 {
				t.Fatalf("retained Rows mutated after zero-clear: %+v", r)
			}
		}

		// Re-install vector and test invalid inputs leave state untouched.
		if err := stuntgres.SetDatabaseRecoveryConflicts(p.Ctx, p.Native, currentDB, vec); err != nil {
			t.Fatal(err)
		}
		if err := stuntgres.SetDatabaseRecoveryConflicts(p.Ctx, nil, currentDB, vec); err == nil {
			t.Fatal("expected error for nil DB")
		}
		if err := stuntgres.SetDatabaseRecoveryConflicts(p.Ctx, b.DB, currentDB, vec); err == nil {
			t.Fatal("expected error for wrapped DB")
		}
		if err := stuntgres.SetDatabaseRecoveryConflicts(p.Ctx, p.Native, "no_such_db_ctrl", vec); err == nil {
			t.Fatal("expected error for unknown database")
		}
		if err := stuntgres.SetDatabaseRecoveryConflicts(p.Ctx, p.Native, currentDB, stuntgres.DatabaseRecoveryConflicts{Lock: -1}); err == nil {
			t.Fatal("expected error for negative counter")
		}
		if err := stuntgres.SetDatabaseRecoveryConflicts(p.Ctx, p.Native, currentDB, stuntgres.DatabaseRecoveryConflicts{Tablespace: math.MaxInt64, Lock: 1}); err == nil {
			t.Fatal("expected error for int64 overflow")
		}
		cancelCtx, cancel := context.WithCancel(p.Ctx)
		cancel()
		if err := stuntgres.SetDatabaseRecoveryConflicts(cancelCtx, p.Native, currentDB, stuntgres.DatabaseRecoveryConflicts{}); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if dbConflictsQueryAll(t, p, b, c, dbConflictsSQL)[currentDB].deadlock != 11 {
			t.Fatal("rejected setter mutated state")
		}

		// Template clone starts at 0.
		fixture.StatisticsExec(t, p, b, c, "CREATE DATABASE dbconfl_ctrl_clone TEMPLATE template0", 0)
		if !dbConflictsQueryAll(t, p, b, c, dbConflictsSQL)["dbconfl_ctrl_clone"].isAllZero() {
			t.Fatal("template clone did not start at 0")
		}

		// Dump omits monitoring history; failed Restore preserves vector+sentinel;
		// successful Reset/Restore clears target not peer.
		var dump bytes.Buffer
		if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
			t.Fatal(err)
		}
		if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader("INVALID SQL SYNTAX;;;")); err == nil {
			t.Fatal("expected invalid Restore to fail")
		}
		if dbConflictsQueryAll(t, p, b, c, dbConflictsSQL)[currentDB].deadlock != 11 {
			t.Fatal("failed Restore cleared conflicts")
		}
		var sentinel int64
		if err := c.QueryRowContext(p.Ctx, "SELECT v FROM dbconfl_sentinel").Scan(&sentinel); err != nil || sentinel != 37 {
			t.Fatalf("failed Restore damaged sentinel: %d (%v)", sentinel, err)
		}

		// Successful Reset clears target's conflicts while leaving peer untouched.
		if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
			t.Fatal(err)
		}
		afterReset := dbConflictsQueryAll(t, p, b, c, dbConflictsSQL)
		if !afterReset[currentDB].isAllZero() {
			t.Fatalf("Reset did not clear target conflicts: %+v", afterReset[currentDB])
		}
		if afterReset["dbconfl_ctrl_peer"].tablespace != 1 {
			t.Fatalf("Reset disturbed peer conflicts: %+v", afterReset["dbconfl_ctrl_peer"])
		}

		// Restore imports sentinel data without importing conflict history.
		if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(dump.Bytes())); err != nil {
			t.Fatal(err)
		}
		if err := c.QueryRowContext(p.Ctx, "SELECT v FROM dbconfl_sentinel").Scan(&sentinel); err != nil || sentinel != 37 {
			t.Fatalf("Restore did not restore sentinel: %d (%v)", sentinel, err)
		}
		if !dbConflictsQueryAll(t, p, b, c, dbConflictsSQL)[currentDB].isAllZero() {
			t.Fatal("Restore imported conflict history")
		}
	})
}
