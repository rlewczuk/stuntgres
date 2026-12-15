package reference_test

import (
	"context"
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferencePartitionExplicitLock(t *testing.T) {
	lockModesScenarioBackends(t, func(t *testing.T, _ *fixture.Pair, ctx context.Context, backend fixture.Backend, holder, probe *sql.Conn) {
		run := func(query string) {
			fixture.RunStep(t, ctx, holder, backend.Recorder, fixture.Exec(query, 0))
		}
		run("CREATE TABLE p (k int) PARTITION BY RANGE(k)")
		run("CREATE TABLE c PARTITION OF p FOR VALUES FROM (0) TO (1)")
		run("BEGIN")
		run("LOCK TABLE p IN ACCESS EXCLUSIVE MODE")
		lockModesProbe(t, ctx, probe, "LOCK TABLE ONLY p NOWAIT", "55P03", `could not obtain lock on relation "p"`)
		lockModesProbe(t, ctx, probe, "LOCK TABLE c NOWAIT", "55P03", `could not obtain lock on relation "c"`)
		run("COMMIT")
		lockModesProbe(t, ctx, probe, "LOCK TABLE p NOWAIT", "", "")

		run("BEGIN")
		run("DO $$ BEGIN LOCK TABLE p IN ACCESS EXCLUSIVE MODE; END $$")
		lockModesProbe(t, ctx, probe, "LOCK TABLE c NOWAIT", "55P03", `could not obtain lock on relation "c"`)
		run("ROLLBACK")
		lockModesProbe(t, ctx, probe, "LOCK TABLE p NOWAIT", "", "")

		run("BEGIN")
		run("LOCK TABLE ONLY p IN ACCESS EXCLUSIVE MODE")
		lockModesProbe(t, ctx, probe, "LOCK TABLE ONLY p NOWAIT", "55P03", `could not obtain lock on relation "p"`)
		lockModesProbe(t, ctx, probe, "LOCK TABLE c NOWAIT", "", "")
		run("ROLLBACK")

		run("BEGIN")
		run("LOCK TABLE c IN ACCESS EXCLUSIVE MODE")
		lockModesProbe(t, ctx, probe, "LOCK TABLE ONLY p NOWAIT", "", "")
		lockModesProbe(t, ctx, probe, "LOCK TABLE p NOWAIT", "55P03", `could not obtain lock on relation "c"`)
		run("ROLLBACK")

		run("CREATE TABLE empty_parent (k int) PARTITION BY RANGE(k)")
		run("BEGIN")
		run("LOCK TABLE empty_parent IN ACCESS EXCLUSIVE MODE")
		lockModesProbe(t, ctx, probe, "LOCK TABLE empty_parent NOWAIT", "55P03", `could not obtain lock on relation "empty_parent"`)
		run("COMMIT")
		fixture.RunStep(t, ctx, probe, backend.Recorder, fixture.Exec("INSERT INTO p VALUES (0)", 1))
		fixture.RunStep(t, ctx, probe, backend.Recorder, fixture.Select("SELECT k FROM c", []string{"k"}, []string{"INT4"}, [][]any{{int64(0)}}))
	})
}

func TestReferencePartitionExplicitLockAuthority(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"partition_lock_actor"})
	lockModesScenarioBackends(t, func(t *testing.T, _ *fixture.Pair, ctx context.Context, backend fixture.Backend, owner, actor *sql.Conn) {
		for _, query := range []string{
			"CREATE TABLE lock_root (k int) PARTITION BY RANGE(k)",
			"CREATE TABLE lock_first PARTITION OF lock_root FOR VALUES FROM (0) TO (1)",
			"CREATE TABLE lock_branch PARTITION OF lock_root FOR VALUES FROM (1) TO (3) PARTITION BY RANGE(k)",
			"CREATE TABLE lock_nested PARTITION OF lock_branch FOR VALUES FROM (1) TO (2)",
			"CREATE VIEW lock_only_view AS SELECT k FROM ONLY lock_root",
			"CREATE ROLE partition_lock_actor",
			"ALTER SCHEMA public OWNER TO partition_lock_actor",
			"GRANT UPDATE ON lock_root, lock_only_view TO partition_lock_actor",
		} {
			lockModesExec(t, ctx, owner, query)
		}
		lockModesExec(t, ctx, actor, "SET SESSION AUTHORIZATION partition_lock_actor")
		lockModesExec(t, ctx, actor, "BEGIN")
		fixture.RunStep(t, ctx, actor, backend.Recorder, fixture.Prepared(fixture.Exec("LOCK TABLE lock_root IN ACCESS EXCLUSIVE MODE", 0)))
		lockModesProbe(t, ctx, owner, "LOCK TABLE lock_first NOWAIT", "55P03", `could not obtain lock on relation "lock_first"`)
		lockModesProbe(t, ctx, owner, "LOCK TABLE ONLY lock_branch NOWAIT", "55P03", `could not obtain lock on relation "lock_branch"`)
		lockModesProbe(t, ctx, owner, "LOCK TABLE lock_nested NOWAIT", "55P03", `could not obtain lock on relation "lock_nested"`)
		lockModesExec(t, ctx, actor, "ROLLBACK")
		lockModesProbe(t, ctx, actor, "LOCK TABLE lock_first NOWAIT", "42501", "permission denied for table lock_first")

		lockModesExec(t, ctx, actor, "BEGIN")
		lockModesExec(t, ctx, actor, "LOCK TABLE lock_only_view")
		lockModesProbe(t, ctx, owner, "LOCK TABLE ONLY lock_root NOWAIT", "55P03", `could not obtain lock on relation "lock_root"`)
		lockModesProbe(t, ctx, owner, "LOCK TABLE lock_first NOWAIT", "", "")
		lockModesExec(t, ctx, actor, "ROLLBACK")

		lockModesExec(t, ctx, owner, "BEGIN")
		lockModesExec(t, ctx, owner, "LOCK TABLE lock_nested")
		lockModesExec(t, ctx, actor, "BEGIN")
		fixture.RunStep(t, ctx, actor, backend.Recorder, fixture.ImplicitError("LOCK TABLE lock_root NOWAIT",
			fixture.ControlsReferenceDiagnostic("55P03", `could not obtain lock on relation "lock_nested"`)))
		// Check cleanup while the actor still has an aborted transaction.
		lockModesExec(t, ctx, owner, "LOCK TABLE ONLY lock_root, lock_first, ONLY lock_branch NOWAIT")
		lockModesExec(t, ctx, actor, "ROLLBACK")
		lockModesExec(t, ctx, owner, "ROLLBACK")
		lockModesProbe(t, ctx, actor, "LOCK TABLE lock_root NOWAIT", "", "")
	})
}
