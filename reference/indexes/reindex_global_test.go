package reference_test

import (
	"context"
	"stuntgres"
	"stuntgres/reference/fixture"
	"testing"
)

func TestReferenceReindexSchema(t *testing.T) {
	t.Run("isolation_ownership_and_diagnostics", func(t *testing.T) {
		fixture.SchemaReferenceCleanup(t, "rx_s1")
		fixture.SchemaReferenceCleanup(t, "rx_s2")
		fixture.SchemaReferenceCleanup(t, "rx_empty")
		fixture.RoleReferenceCleanup(t, []string{"rx_sch_owner", "rx_tbl_owner", "rx_sch_maint", "rx_sch_other"})
		indexMaintenanceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			c := fixture.ConcurrentIndexConn(t, p, b)
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }

			for _, q := range []string{
				"CREATE ROLE rx_sch_owner",
				"CREATE ROLE rx_tbl_owner",
				"CREATE ROLE rx_sch_maint",
				"CREATE ROLE rx_sch_other",
				"GRANT pg_maintain TO rx_sch_maint",
				"CREATE SCHEMA rx_s1 AUTHORIZATION rx_sch_owner",
				"CREATE SCHEMA rx_s2",
				"CREATE SCHEMA rx_empty",
				"GRANT USAGE, CREATE ON SCHEMA rx_s1 TO rx_tbl_owner",
			} {
				run(fixture.Exec(q, 0))
			}

			// Table in rx_s1 owned by rx_tbl_owner (not rx_sch_owner), with an invalid index.
			run(fixture.Exec("SET ROLE rx_tbl_owner", 0))
			run(fixture.Exec("CREATE TABLE rx_s1.t1(id INT, n INT)", 0))
			run(fixture.Exec("INSERT INTO rx_s1.t1 VALUES (1,10),(2,10)", 2))
			run(fixture.Exec("RESET ROLE", 0))
			dup1 := fixture.ControlsReferenceDiagnostic("23505", `could not create unique index "u1"`)
			dup1.Detail, dup1.Schema, dup1.Table, dup1.Constraint = "Key (n)=(10) is duplicated.", "rx_s1", "t1", "u1"
			fixture.ConcurrentIndexError(t, p, b, c, "CREATE UNIQUE INDEX CONCURRENTLY u1 ON rx_s1.t1(n)", dup1)
			run(fixture.Exec("DELETE FROM rx_s1.t1 WHERE id = 2", 1))

			// Table in rx_s2 with an invalid index that must NOT be touched by REINDEX SCHEMA rx_s1.
			run(fixture.Exec("CREATE TABLE rx_s2.t2(id INT, n INT)", 0))
			run(fixture.Exec("INSERT INTO rx_s2.t2 VALUES (1,20),(2,20)", 2))
			dup2 := fixture.ControlsReferenceDiagnostic("23505", `could not create unique index "u2"`)
			dup2.Detail, dup2.Schema, dup2.Table, dup2.Constraint = "Key (n)=(20) is duplicated.", "rx_s2", "t2", "u2"
			fixture.ConcurrentIndexError(t, p, b, c, "CREATE UNIQUE INDEX CONCURRENTLY u2 ON rx_s2.t2(n)", dup2)
			run(fixture.Exec("DELETE FROM rx_s2.t2 WHERE id = 2", 1))

			// Unauthorized role rejected with 42501.
			run(fixture.Exec("SET ROLE rx_sch_other", 0))
			run(fixture.ImplicitError("REINDEX SCHEMA rx_s1", fixture.Diagnostic{Code: "42501", Message: "must be owner of schema rx_s1"}))
			run(fixture.Prepared(fixture.ImplicitError("REINDEX SCHEMA rx_s1", fixture.Diagnostic{Code: "42501", Message: "must be owner of schema rx_s1"})))
			run(fixture.Exec("RESET ROLE", 0))

			// Schema owner rebuilds another user's table in rx_s1 without per-table MAINTAIN.
			run(fixture.Exec("SET ROLE rx_sch_owner", 0))
			run(fixture.Exec("REINDEX SCHEMA rx_s1", 0))
			run(fixture.Exec("RESET ROLE", 0))

			// rx_s1.u1 is now valid, rx_s2.u2 is still invalid.
			run(fixture.Select("SELECT indisvalid FROM pg_index WHERE indexrelid='rx_s1.u1'::regclass", []string{"indisvalid"}, []string{"BOOL"}, [][]any{{true}}))
			run(fixture.Select("SELECT indisvalid FROM pg_index WHERE indexrelid='rx_s2.u2'::regclass", []string{"indisvalid"}, []string{"BOOL"}, [][]any{{false}}))

			// Inherited pg_maintain rebuilds rx_s2 without owning it.
			run(fixture.Exec("SET ROLE rx_sch_maint", 0))
			run(fixture.Prepared(fixture.Exec("REINDEX SCHEMA rx_s2", 0)))
			run(fixture.Exec("RESET ROLE", 0))
			run(fixture.Select("SELECT indisvalid FROM pg_index WHERE indexrelid='rx_s2.u2'::regclass", []string{"indisvalid"}, []string{"BOOL"}, [][]any{{true}}))

			// Empty schema succeeds; missing schema -> 3F000; qualified schema -> 42601.
			run(fixture.Exec("REINDEX SCHEMA rx_empty", 0))
			run(fixture.ImplicitError("REINDEX SCHEMA rx_absent", fixture.Diagnostic{Code: "3F000", Message: `schema "rx_absent" does not exist`}))
			parseErr := fixture.ImplicitError("REINDEX SCHEMA a.b", fixture.Diagnostic{Code: "42601", Message: `syntax error at or near "."`, Position: "17"})
			parseErr.ErrorStage = "prepare"
			run(fixture.Prepared(parseErr))

			// Drop schemas owned by test roles before role cleanup.
			run(fixture.Exec("DROP SCHEMA rx_s1, rx_s2, rx_empty CASCADE", 0))
		})
	})

	t.Run("per_table_commit_boundary", func(t *testing.T) {
		fixture.SchemaReferenceCleanup(t, "rx_part")
		indexMaintenanceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			c := fixture.ConcurrentIndexConn(t, p, b)
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
			run(fixture.Exec("CREATE SCHEMA rx_part", 0))

			// Table a (lower OID): invalid index, deduplicated so repair succeeds.
			run(fixture.Exec("CREATE TABLE rx_part.a(id INT, n INT)", 0))
			run(fixture.Exec("INSERT INTO rx_part.a VALUES (1,1),(2,1)", 2))
			dupA := fixture.ControlsReferenceDiagnostic("23505", `could not create unique index "ua"`)
			dupA.Detail, dupA.Schema, dupA.Table, dupA.Constraint = "Key (n)=(1) is duplicated.", "rx_part", "a", "ua"
			fixture.ConcurrentIndexError(t, p, b, c, "CREATE UNIQUE INDEX CONCURRENTLY ua ON rx_part.a(n)", dupA)
			run(fixture.Exec("DELETE FROM rx_part.a WHERE id = 2", 1))

			// Table b (higher OID): invalid index with duplicate still present so repair fails.
			run(fixture.Exec("CREATE TABLE rx_part.b(id INT, n INT)", 0))
			run(fixture.Exec("INSERT INTO rx_part.b VALUES (1,9),(2,9)", 2))
			dupB := fixture.ControlsReferenceDiagnostic("23505", `could not create unique index "ub"`)
			dupB.Detail, dupB.Schema, dupB.Table, dupB.Constraint = "Key (n)=(9) is duplicated.", "rx_part", "b", "ub"
			fixture.ConcurrentIndexError(t, p, b, c, "CREATE UNIQUE INDEX CONCURRENTLY ub ON rx_part.b(n)", dupB)

			// REINDEX SCHEMA fails on b while leaving a committed as valid.
			fixture.ConcurrentIndexError(t, p, b, c, "REINDEX SCHEMA rx_part", dupB)
			run(fixture.Select("SELECT indisvalid FROM pg_index WHERE indexrelid='rx_part.ua'::regclass", []string{"indisvalid"}, []string{"BOOL"}, [][]any{{true}}))
			run(fixture.Select("SELECT indisvalid FROM pg_index WHERE indexrelid='rx_part.ub'::regclass", []string{"indisvalid"}, []string{"BOOL"}, [][]any{{false}}))
		})
	})
}

func TestReferenceReindexDatabase(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"rx_db_owner", "rx_db_maint", "rx_db_noinh", "rx_db_other"})
	indexMaintenanceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		a, peer := fixture.LockConnections(t, p.Ctx, b.DB)
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, a, b.Recorder, s) }

		dbName, origOwner := reindexCurrentDB(t, p.Ctx, a)
		restoreOwner := "ALTER DATABASE " + reindexQuoteIdent(dbName) + " OWNER TO " + reindexQuoteIdent(origOwner)
		ownerRestored := true
		t.Cleanup(func() {
			if ownerRestored {
				return
			}
			_, _ = a.ExecContext(context.Background(), "RESET ROLE")
			_, _ = a.ExecContext(context.Background(), restoreOwner)
		})

		for _, q := range []string{
			"CREATE ROLE rx_db_owner",
			"CREATE ROLE rx_db_maint",
			"CREATE ROLE rx_db_noinh NOINHERIT",
			"CREATE ROLE rx_db_other",
			"GRANT pg_maintain TO rx_db_maint",
			"GRANT pg_maintain TO rx_db_noinh",
			"CREATE TABLE rx_dbt(n INT)",
			"CREATE INDEX rx_dbt_ix ON rx_dbt(n)",
		} {
			run(fixture.Exec(q, 0))
		}
		run(fixture.Exec("INSERT INTO rx_dbt VALUES (1),(2)", 2))
		// Peer temp table must be skipped cleanly by REINDEX DATABASE.
		fixture.LockExec(t, p.Ctx, peer, "CREATE TEMP TABLE rx_peer_tmp(n INT)", 0)
		fixture.LockExec(t, p.Ctx, peer, "CREATE INDEX rx_peer_tmp_ix ON rx_peer_tmp(n)", 0)

		// Omitted and exact current DB name succeed (direct & prepared).
		run(fixture.Exec("REINDEX DATABASE", 0))
		run(fixture.Prepared(fixture.Exec("REINDEX DATABASE", 0)))
		named := "REINDEX DATABASE " + reindexQuoteIdent(dbName)
		run(fixture.Exec(named, 0))
		run(fixture.Prepared(fixture.Exec(named, 0)))

		// Mismatched name -> 0A000; qualified name -> 42601.
		run(fixture.ImplicitError("REINDEX DATABASE rx_other_db", fixture.Diagnostic{Code: "0A000", Message: "can only reindex the currently open database"}))
		parseErr := fixture.ImplicitError("REINDEX DATABASE a.b", fixture.Diagnostic{Code: "42601", Message: `syntax error at or near "."`, Position: "19"})
		parseErr.ErrorStage = "prepare"
		run(fixture.Prepared(parseErr))

		// Unauthorized role and NOINHERIT role without SET ROLE fail 42501.
		deny := fixture.Diagnostic{Code: "42501", Message: "must be owner of database " + dbName}
		run(fixture.Exec("SET ROLE rx_db_other", 0))
		run(fixture.ImplicitError("REINDEX DATABASE", deny))
		run(fixture.Exec("RESET ROLE", 0))
		run(fixture.Exec("SET ROLE rx_db_noinh", 0))
		run(fixture.ImplicitError("REINDEX DATABASE", deny))
		run(fixture.Exec("RESET ROLE", 0))

		// Inherited pg_maintain succeeds.
		run(fixture.Exec("SET ROLE rx_db_maint", 0))
		run(fixture.Exec("REINDEX DATABASE", 0))
		run(fixture.Exec("RESET ROLE", 0))

		// Non-superuser database owner succeeds.
		ownerRestored = false
		run(fixture.Exec("ALTER DATABASE "+reindexQuoteIdent(dbName)+" OWNER TO rx_db_owner", 0))
		run(fixture.Exec("SET ROLE rx_db_owner", 0))
		run(fixture.Exec("REINDEX DATABASE", 0))
		run(fixture.Exec("RESET ROLE", 0))
		run(fixture.Exec(restoreOwner, 0))
		ownerRestored = true
	})
}

func TestReferenceReindexPrivileges(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"rx_priv_actor"})
	indexMaintenanceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		a, waiter := fixture.LockConnections(t, p.Ctx, b.DB)
		admin, _ := fixture.LockConnections(t, p.Ctx, b.DB)
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, a, b.Recorder, s) }

		run(fixture.Exec("CREATE USER rx_priv_actor", 0))
		run(fixture.Exec("CREATE TABLE rx_priv(n INT)", 0))
		run(fixture.Exec("INSERT INTO rx_priv VALUES (1)", 1))
		run(fixture.Exec("CREATE INDEX rx_priv_ix ON rx_priv(n)", 0))
		run(fixture.Exec("GRANT USAGE ON SCHEMA public TO rx_priv_actor", 0))
		run(fixture.Exec("GRANT MAINTAIN ON rx_priv TO rx_priv_actor", 0))

		// Hold ROW EXCLUSIVE lock on rx_priv so waiter blocks on SHARE.
		fixture.LockExec(t, p.Ctx, a, "BEGIN", 0)
		fixture.LockExec(t, p.Ctx, a, "INSERT INTO rx_priv VALUES (2)", 1)

		fixture.LockExec(t, p.Ctx, waiter, "SET ROLE rx_priv_actor", 0)
		var holderPID, waiterPID int
		if b.PG {
			holderPID = fixture.LockPID(t, p.Ctx, a)
			waiterPID = fixture.LockPID(t, p.Ctx, waiter)
		}
		done := fixture.RowAsync(t, p.Ctx, waiter, "REINDEX INDEX rx_priv_ix", true, false)
		if b.PG {
			fixture.LockWaitBehind(t, p.Ctx, waiterPID, holderPID, fixture.LockOID(t, p.Ctx, "rx_priv"), "ShareLock")
		}

		// Revoke MAINTAIN while waiter is queued, then release lock.
		fixture.LockExec(t, p.Ctx, admin, "REVOKE MAINTAIN ON rx_priv FROM rx_priv_actor", 0)
		fixture.LockExec(t, p.Ctx, a, "COMMIT", 0)

		res := fixture.LockResult(t, done)
		want := fixture.ControlsReferenceDiagnostic("42501", "permission denied for index rx_priv_ix")
		fixture.AssertDiagnostic(t, res.Err, &want)
		fixture.LockExec(t, p.Ctx, waiter, "RESET ROLE", 0)

		st, found := fixture.ConcurrentIndexState(t, p, b, "rx_priv_ix")
		if !found || st != (stuntgres.IndexState{Ready: true, Valid: true, Live: true}) {
			t.Fatalf("expected unchanged valid index, got found=%v state=%+v", found, st)
		}
	})
}
