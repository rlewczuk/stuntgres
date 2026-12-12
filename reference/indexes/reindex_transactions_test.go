package reference_test

import (
	"stuntgres"
	"stuntgres/reference/fixture"
	"testing"
)

func TestReferenceReindexTransactions(t *testing.T) {
	t.Run("own_writes_peer_isolation_and_commit", func(t *testing.T) {
		indexMaintenanceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			a, peer := fixture.LockConnections(t, p.Ctx, b.DB)
			runA := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, a, b.Recorder, s) }
			runP := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, peer, b.Recorder, s) }

			runA(fixture.Exec("CREATE TABLE rx_tx(n INT, s TEXT)", 0))
			runA(fixture.Exec("INSERT INTO rx_tx VALUES (1,'a'),(2,'b')", 2))
			runA(fixture.Exec("CREATE INDEX rx_tx_ix ON rx_tx(n)", 0))

			runA(fixture.Exec("BEGIN", 0))
			runA(fixture.Exec("INSERT INTO rx_tx VALUES (3,'c')", 1))
			runA(fixture.Exec("UPDATE rx_tx SET s='b2' WHERE n=2", 1))
			runA(fixture.Exec("DELETE FROM rx_tx WHERE n=1", 1))
			runA(fixture.Exec("REINDEX INDEX rx_tx_ix", 0))
			runA(fixture.Prepared(fixture.Exec("REINDEX TABLE rx_tx", 0)))
			// Repeated REINDEX in same transaction.
			runA(fixture.Exec("REINDEX INDEX rx_tx_ix", 0))

			// Own writes visible inside transaction.
			runA(fixture.Select("SELECT n, s FROM rx_tx ORDER BY n", []string{"n", "s"}, []string{"INT4", "TEXT"}, [][]any{
				{int64(2), "b2"}, {int64(3), "c"},
			}))
			// Peer is blocked by locks held by REINDEX while uncommitted; sees committed state after COMMIT.
			runP(fixture.Exec("SET lock_timeout = '50ms'", 0))
			runP(fixture.ImplicitError("INSERT INTO rx_tx VALUES (9,'z')", fixture.Diagnostic{Code: "55P03", Message: "canceling statement due to lock timeout", Position: "13"}))
			runP(fixture.Exec("SET lock_timeout = 0", 0))

			runA(fixture.Exec("COMMIT", 0))
			runP(fixture.Select("SELECT n, s FROM rx_tx ORDER BY n", []string{"n", "s"}, []string{"INT4", "TEXT"}, [][]any{
				{int64(2), "b2"}, {int64(3), "c"},
			}))
		})
	})

	t.Run("savepoint_and_rollback_invalid_repair", func(t *testing.T) {
		indexMaintenanceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			c := fixture.ConcurrentIndexConn(t, p, b)
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
			run(fixture.Exec("CREATE TABLE rx_sp(id INT, n INT)", 0))
			run(fixture.Exec("INSERT INTO rx_sp VALUES (1,10),(2,10)", 2))
			dup := fixture.ConcurrentIndexUnique("rx_sp", "rx_sp_u", "Key (n)=(10) is duplicated.", true)
			fixture.ConcurrentIndexError(t, p, b, c, "CREATE UNIQUE INDEX CONCURRENTLY rx_sp_u ON rx_sp(n)", dup)
			run(fixture.Exec("DELETE FROM rx_sp WHERE id = 2", 1))

			// Rollback of outer transaction restores invalid index state.
			run(fixture.Exec("BEGIN", 0))
			run(fixture.Exec("REINDEX INDEX rx_sp_u", 0))
			run(fixture.Select("SELECT indisvalid FROM pg_index WHERE indexrelid='rx_sp_u'::regclass", []string{"indisvalid"}, []string{"BOOL"}, [][]any{{true}}))
			run(fixture.Exec("ROLLBACK", 0))
			st, found := fixture.ConcurrentIndexState(t, p, b, "rx_sp_u")
			if !found || st.Valid {
				t.Fatalf("ROLLBACK did not restore invalid index: found=%v state=%+v", found, st)
			}

			// Savepoint rollback restores invalid state, then re-repair + COMMIT publishes valid index.
			run(fixture.Exec("BEGIN", 0))
			run(fixture.Exec("SAVEPOINT sp1", 0))
			run(fixture.Exec("REINDEX INDEX rx_sp_u", 0))
			run(fixture.Select("SELECT indisvalid FROM pg_index WHERE indexrelid='rx_sp_u'::regclass", []string{"indisvalid"}, []string{"BOOL"}, [][]any{{true}}))
			run(fixture.Exec("ROLLBACK TO SAVEPOINT sp1", 0))
			run(fixture.Select("SELECT indisvalid FROM pg_index WHERE indexrelid='rx_sp_u'::regclass", []string{"indisvalid"}, []string{"BOOL"}, [][]any{{false}}))
			run(fixture.Exec("REINDEX TABLE rx_sp", 0))
			run(fixture.Exec("COMMIT", 0))

			st, found = fixture.ConcurrentIndexState(t, p, b, "rx_sp_u")
			if !found || st != (stuntgres.IndexState{Ready: true, Valid: true, Live: true}) {
				t.Fatalf("COMMIT did not publish valid index: found=%v state=%+v", found, st)
			}
			run(fixture.ErrorDiagnostic("INSERT INTO rx_sp VALUES (3,10)", fixture.UniqueReferenceDuplicate("rx_sp", "rx_sp_u", "Key (n)=(10) already exists.")))
		})
	})

	t.Run("transaction_block_restrictions", func(t *testing.T) {
		indexMaintenanceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			a, _ := fixture.LockConnections(t, p.Ctx, b.DB)
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, a, b.Recorder, s) }
			run(fixture.Exec("CREATE TABLE rx_blk(n INT)", 0))
			run(fixture.Exec("CREATE INDEX rx_blk_ix ON rx_blk(n)", 0))
			run(fixture.Exec("CREATE TEMP TABLE rx_blk_tmp(n INT)", 0))
			run(fixture.Exec("CREATE INDEX rx_blk_tmp_ix ON rx_blk_tmp(n)", 0))

			// (concurrently false) is allowed inside BEGIN.
			run(fixture.Exec("BEGIN", 0))
			run(fixture.Exec("REINDEX (concurrently false) INDEX rx_blk_ix", 0))
			run(fixture.Exec("REINDEX (concurrently true, concurrently false) TABLE rx_blk", 0))
			run(fixture.Exec("COMMIT", 0))

			// CONCURRENTLY (including post-target overriding concurrently false, and TEMP) and globals fail 25001.
			blocked := []struct {
				q, msg string
			}{
				{"REINDEX INDEX CONCURRENTLY rx_blk_ix", "REINDEX CONCURRENTLY cannot run inside a transaction block"},
				{"REINDEX (concurrently true) INDEX rx_blk_ix", "REINDEX CONCURRENTLY cannot run inside a transaction block"},
				{"REINDEX (concurrently false) INDEX CONCURRENTLY rx_blk_ix", "REINDEX CONCURRENTLY cannot run inside a transaction block"},
				{"REINDEX TABLE CONCURRENTLY rx_blk_tmp", "REINDEX CONCURRENTLY cannot run inside a transaction block"},
				{"REINDEX SCHEMA public", "REINDEX SCHEMA cannot run inside a transaction block"},
				{"REINDEX DATABASE", "REINDEX DATABASE cannot run inside a transaction block"},
				{"REINDEX SYSTEM", "REINDEX SYSTEM cannot run inside a transaction block"},
				{"REINDEX (concurrently) SYSTEM", "REINDEX CONCURRENTLY cannot run inside a transaction block"},
			}
			for _, tc := range blocked {
				run(fixture.Exec("BEGIN", 0))
				run(fixture.ImplicitError(tc.q, fixture.Diagnostic{Code: "25001", Message: tc.msg}))
				run(fixture.Exec("ROLLBACK", 0))

				run(fixture.Exec("BEGIN", 0))
				run(fixture.Prepared(fixture.ImplicitError(tc.q, fixture.Diagnostic{Code: "25001", Message: tc.msg})))
				run(fixture.Exec("ROLLBACK", 0))
			}

			// Direct system catalog REINDEX inside read-write BEGIN.
			run(fixture.Exec("BEGIN", 0))
			run(fixture.Exec("REINDEX INDEX pg_class_oid_index", 0))
			run(fixture.Exec("ROLLBACK", 0))
		})
	})

	t.Run("read_only_transaction", func(t *testing.T) {
		indexMaintenanceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			a, _ := fixture.LockConnections(t, p.Ctx, b.DB)
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, a, b.Recorder, s) }
			run(fixture.Exec("CREATE TABLE rx_ro(n INT)", 0))
			run(fixture.Exec("INSERT INTO rx_ro VALUES (1),(2)", 2))
			run(fixture.Exec("CREATE INDEX rx_ro_ix ON rx_ro(n)", 0))
			run(fixture.Exec("CREATE TABLE rx_ro_noix(n INT)", 0))
			run(fixture.Exec("CREATE TEMP TABLE rx_ro_tmp(n INT)", 0))
			run(fixture.Exec("CREATE INDEX rx_ro_tmp_ix ON rx_ro_tmp(n)", 0))

			run(fixture.Exec("BEGIN READ ONLY", 0))
			run(fixture.Exec("REINDEX INDEX rx_ro_ix", 0))
			run(fixture.Exec("REINDEX TABLE rx_ro", 0))
			run(fixture.Exec("REINDEX TABLE rx_ro_noix", 0))
			run(fixture.Exec("REINDEX INDEX rx_ro_tmp_ix", 0))
			run(fixture.Exec("REINDEX INDEX pg_class_oid_index", 0))
			run(fixture.Exec("COMMIT", 0))
		})
	})
}
