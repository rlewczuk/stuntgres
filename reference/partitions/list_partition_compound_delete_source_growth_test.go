package reference_test

import (
	"context"
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceListPartitionCompoundDeleteInheritedSourceSnapshot(t *testing.T) {
	const actor = "source_growth_actor"
	fixture.RoleReferenceCleanup(t, []string{actor})
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			run := listCompoundDeleteRun(t, p, b, b.DB)
			for _, q := range []string{
				"CREATE ROLE " + actor,
				"GRANT USAGE ON SCHEMA public TO " + actor,
				"CREATE TABLE growth_target(id int) PARTITION BY LIST(id)",
				"CREATE TABLE growth_target_leaf PARTITION OF growth_target FOR VALUES IN (1,2)",
				"CREATE TABLE growth_source(id int)",
				"CREATE TABLE growth_old() INHERITS (growth_source)",
				"CREATE TABLE growth_new(id int)",
				"CREATE TABLE growth_policy_gate(id int)",
				"ALTER TABLE growth_source ENABLE ROW LEVEL SECURITY",
				"CREATE POLICY growth_visible ON growth_source USING (EXISTS (SELECT 1 FROM growth_policy_gate g WHERE g.id=growth_source.id))",
				"GRANT SELECT, DELETE ON growth_target TO " + actor,
				"GRANT SELECT ON growth_source, growth_policy_gate TO " + actor,
			} {
				run(fixture.Exec(q, 0))
			}
			run(fixture.Exec("INSERT INTO growth_target VALUES (1),(2)", 2))
			run(fixture.Exec("INSERT INTO growth_old VALUES (1)", 1))
			run(fixture.Exec("INSERT INTO growth_new VALUES (2)", 1))
			run(fixture.Exec("INSERT INTO growth_policy_gate VALUES (1),(2)", 2))

			holderConn, workerConn := fixture.LockConnections(t, p.Ctx, b.DB)
			var holderPID, workerPID int
			var gateOID int64
			if b.PG {
				holderPID = fixture.LockPID(t, p.Ctx, holderConn)
				workerPID = fixture.LockPID(t, p.Ctx, workerConn)
				gateOID = fixture.LockOID(t, p.Ctx, "growth_policy_gate")
			}
			holder, err := holderConn.BeginTx(p.Ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = holder.Rollback() })
			worker, err := workerConn.BeginTx(p.Ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = worker.Rollback() })
			as := listCompoundDeleteRun(t, p, b, worker)
			as(fixture.Exec("SET LOCAL ROLE "+actor, 0))
			fixture.LockExec(t, p.Ctx, holder, "LOCK TABLE growth_policy_gate IN ACCESS EXCLUSIVE MODE", 0)

			finished := make(chan struct{})
			join := fixture.LockOperation(t, p.Ctx, func(ctx context.Context) fixture.RelationOutcome {
				defer close(finished)
				result, err := worker.ExecContext(ctx, "DELETE FROM growth_target d USING growth_source s WHERE s.id=d.id")
				return fixture.RelationOutcome{Result: result, Err: err}
			})
			fixture.RelationLockPending(t, p, b, workerPID, holderPID, gateOID, "AccessShareLock", finished)

			// Change only the source topology while the helper open is waiting.
			// The new child's row was committed before the DELETE began.
			ctx, cancel := context.WithTimeout(p.Ctx, fixture.Liveness)
			defer cancel()
			fixture.RunStep(t, ctx, b.DB, b.Recorder, fixture.Exec("ALTER TABLE growth_new INHERIT growth_source", 0))
			if err := holder.Rollback(); err != nil {
				t.Fatal(err)
			}
			outcome := join()
			if outcome.Err != nil {
				t.Fatal(outcome.Err)
			}

			// Native has already checked the source topology before importing its
			// policy. PostgreSQL takes the policy sublink lock in rewrite, before
			// the planner expands the source from the current inheritance catalog.
			affected, survivors := int64(1), [][]any{{int64(2)}}
			if b.PG {
				affected, survivors = 2, nil
			}
			fixture.LockAffected(t, outcome.Result, affected)
			as(fixture.Select("SELECT id FROM growth_source ORDER BY id", []string{"id"}, []string{"INT4"}, [][]any{{int64(1)}, {int64(2)}}))
			if err := worker.Commit(); err != nil {
				t.Fatal(err)
			}
			run(fixture.Select("SELECT id FROM growth_target ORDER BY id", []string{"id"}, []string{"INT4"}, survivors))
		})
	}
}
