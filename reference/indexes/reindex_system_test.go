package reference_test

import (
	"context"
	"stuntgres/reference/fixture"
	"testing"
)

func TestReferenceReindexSystem(t *testing.T) {
	t.Run("direct_and_global_system_reindex", func(t *testing.T) {
		fixture.RoleReferenceCleanup(t, []string{"rx_sys_postrole"})
		indexMaintenanceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			var notices []fixture.Diagnostic
			_, conn, rec := fixture.NoticeReferencePool(t, p, b.PG, &notices)
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, conn, rec, s) }

			dbName, _ := reindexCurrentDB(t, p.Ctx, conn)
			run(fixture.Exec("CREATE TABLE rx_sys_u(n INT)", 0))
			run(fixture.Exec("INSERT INTO rx_sys_u VALUES (42)", 1))
			run(fixture.Exec("CREATE INDEX rx_sys_u_ix ON rx_sys_u(n)", 0))

			// Direct system catalog index and table reindex (direct & prepared).
			for _, q := range []string{
				"REINDEX INDEX pg_class_oid_index",
				"REINDEX TABLE pg_class",
				"REINDEX SYSTEM",
				"REINDEX SYSTEM " + reindexQuoteIdent(dbName),
				"REINDEX SCHEMA pg_catalog",
			} {
				run(fixture.Exec(q, 0))
				run(fixture.Prepared(fixture.Exec(q, 0)))
			}

			// Mismatched database name -> 0A000; qualified name -> 42601.
			run(fixture.ImplicitError("REINDEX SYSTEM rx_other_db", fixture.Diagnostic{Code: "0A000", Message: "can only reindex the currently open database"}))
			parseErr := fixture.ImplicitError("REINDEX SYSTEM a.b", fixture.Diagnostic{Code: "42601", Message: `syntax error at or near "."`, Position: "17"})
			parseErr.ErrorStage = "prepare"
			run(fixture.Prepared(parseErr))

			// System catalogs cannot be reindexed concurrently.
			run(fixture.ImplicitError("REINDEX SYSTEM CONCURRENTLY", fixture.Diagnostic{Code: "0A000", Message: "cannot reindex system catalogs concurrently"}))
			run(fixture.ImplicitError("REINDEX INDEX CONCURRENTLY pg_class_oid_index", fixture.Diagnostic{Code: "0A000", Message: "cannot reindex system catalogs concurrently"}))
			run(fixture.ImplicitError("REINDEX TABLE CONCURRENTLY pg_class", fixture.Diagnostic{Code: "0A000", Message: "cannot reindex system catalogs concurrently"}))

			// SCHEMA pg_catalog CONCURRENTLY skips system catalogs with WARNING 0A000.
			notices = nil
			run(fixture.Exec("REINDEX SCHEMA CONCURRENTLY pg_catalog", 0))
			reindexAssertNotices(t, b.PG, notices, []fixture.Diagnostic{
				{Severity: "WARNING", SeverityUnlocalized: "WARNING", Code: "0A000", Message: "cannot reindex system catalogs concurrently, skipping all"},
			}, false)

			// User data intact and subsequent DDL + role mutations reflected in rebuilt catalog roots.
			run(fixture.Select("SELECT n FROM rx_sys_u", []string{"n"}, []string{"INT4"}, [][]any{{int64(42)}}))
			run(fixture.Exec("CREATE TABLE rx_sys_after(k INT)", 0))
			run(fixture.Exec("CREATE ROLE rx_sys_postrole", 0))
			run(fixture.Select("SELECT relname FROM pg_class WHERE relname='rx_sys_after'", []string{"relname"}, []string{"NAME"}, [][]any{{"rx_sys_after"}}))
			run(fixture.Select("SELECT rolname FROM pg_roles WHERE rolname='rx_sys_postrole'", []string{"rolname"}, []string{"NAME"}, [][]any{{"rx_sys_postrole"}}))
		})
	})

	t.Run("system_privileges_and_shared_catalogs", func(t *testing.T) {
		fixture.RoleReferenceCleanup(t, []string{"rx_sys_dbowner", "rx_sys_maint", "rx_sys_plain"})
		indexMaintenanceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			a, _ := fixture.LockConnections(t, p.Ctx, b.DB)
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
				"CREATE ROLE rx_sys_dbowner",
				"CREATE ROLE rx_sys_maint",
				"CREATE ROLE rx_sys_plain",
				"GRANT pg_maintain TO rx_sys_maint",
			} {
				run(fixture.Exec(q, 0))
			}

			// Plain role rejected on SYSTEM and direct system catalog.
			run(fixture.Exec("SET ROLE rx_sys_plain", 0))
			run(fixture.ImplicitError("REINDEX SYSTEM", fixture.Diagnostic{Code: "42501", Message: "must be owner of database " + dbName}))
			run(fixture.ImplicitError("REINDEX INDEX pg_class_oid_index", fixture.Diagnostic{Code: "42501", Message: "permission denied for index pg_class_oid_index"}))
			run(fixture.Exec("RESET ROLE", 0))

			// Non-superuser DB owner succeeds on REINDEX SYSTEM (skips shared catalogs lacking MAINTAIN).
			ownerRestored = false
			run(fixture.Exec("ALTER DATABASE "+reindexQuoteIdent(dbName)+" OWNER TO rx_sys_dbowner", 0))
			run(fixture.Exec("SET ROLE rx_sys_dbowner", 0))
			run(fixture.Exec("REINDEX SYSTEM", 0))
			run(fixture.Exec("RESET ROLE", 0))
			run(fixture.Exec(restoreOwner, 0))
			ownerRestored = true

			// Inherited pg_maintain succeeds on REINDEX SYSTEM and direct local & shared catalog indexes.
			run(fixture.Exec("SET ROLE rx_sys_maint", 0))
			run(fixture.Exec("REINDEX SYSTEM", 0))
			run(fixture.Exec("REINDEX INDEX pg_class_oid_index", 0))
			run(fixture.Exec("REINDEX INDEX pg_authid_oid_index", 0))
			run(fixture.Exec("RESET ROLE", 0))
		})
	})
}
