package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceBeforeRowTriggerLockTimeout(t *testing.T) {
	const merge = "MERGE INTO t USING (VALUES(1)) s(id) ON t.id=s.id WHEN MATCHED THEN "
	for _, tc := range []struct {
		name, event, query string
		whenFalse          bool
	}{
		{"update", "UPDATE", "UPDATE t SET v=20 WHERE id=1", false},
		{"update_when_false", "UPDATE", "UPDATE t SET v=20 WHERE id=1", true},
		{"delete", "DELETE", "DELETE FROM t WHERE id=1", false},
		{"merge_update", "UPDATE", merge + "UPDATE SET v=20", false},
		{"merge_delete", "DELETE", merge + "DELETE", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mergeInsertScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, prepared bool) {
				ctx := p.Ctx
				holder, worker := fixture.LockConnections(t, ctx, b.DB)
				run := fixture.MergeRun(t, p, b, prepared)
				run(fixture.Exec("CREATE TABLE t(id INT PRIMARY KEY,v INT)", 0))
				run(fixture.Exec("INSERT INTO t VALUES(1,10)", 1))
				body := "NEW.v := NEW.v + 100; RETURN NEW;"
				after := [][]any{{int64(1), int64(120)}}
				if tc.event == "DELETE" {
					body = "RETURN OLD;"
					after = nil
				}
				when := ""
				if tc.whenFalse {
					when = " WHEN (FALSE)"
					after = [][]any{{int64(1), int64(20)}}
				}
				run(fixture.Exec("CREATE FUNCTION before_row() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN "+body+" END $$", 0))
				run(fixture.Exec("CREATE TRIGGER before_row BEFORE "+tc.event+" ON t FOR EACH ROW"+when+" EXECUTE FUNCTION before_row()", 0))
				tuple := fixture.RowLockCTID(t, ctx, holder, "SELECT ctid::text FROM t WHERE id=1")
				var waiter fixture.Executor = worker
				if prepared {
					stmt, err := worker.PrepareContext(ctx, tc.query)
					if err != nil {
						t.Fatal(err)
					}
					defer stmt.Close()
					waiter = fixture.HeldStatement{Executor: worker, Statement: stmt, SQL: tc.query}
				}
				fixture.LockExec(t, ctx, holder, "BEGIN", 0)
				fixture.RunStep(t, ctx, holder, b.Recorder, fixture.Select(
					"SELECT id FROM t WHERE id=1 FOR UPDATE", []string{"id"}, []string{"INT4"}, [][]any{{int64(1)}}))
				fixture.LockExec(t, ctx, worker, "BEGIN", 0)
				fixture.LockExec(t, ctx, worker, "SET LOCAL lock_timeout='10ms'", 0)
				result, err := waiter.ExecContext(ctx, tc.query)
				if result != nil {
					t.Fatal("timed mutation exposed a result")
				}
				want := fixture.ControlsReferenceDiagnostic("55P03", "canceling statement due to lock timeout")
				want.Context = "while locking tuple " + tuple + ` in relation "t"`
				fixture.AssertDiagnostic(t, err, &want)
				fixture.LockExec(t, ctx, worker, "ROLLBACK", 0)
				fixture.LockExec(t, ctx, holder, "ROLLBACK", 0)

				rows := func(want [][]any) fixture.Step {
					return fixture.Select("SELECT id,v FROM t", []string{"id", "v"}, []string{"INT4", "INT4"}, want)
				}
				run(rows([][]any{{int64(1), int64(10)}}))
				retry := fixture.Exec(tc.query, 1)
				if prepared {
					retry = fixture.Prepared(retry)
				}
				run(retry)
				run(rows(after))
			})
		})
	}
}
