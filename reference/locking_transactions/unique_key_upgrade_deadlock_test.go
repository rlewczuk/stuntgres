package reference_test

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"testing"

	"stuntgres/reference/fixture"
)

// Two KEY SHARE holders of one row both change its unique key. Neither can
// upgrade past the other, so exactly one is the deadlock victim, and its wait
// reports the row it was updating.
func TestReferenceUniqueKeyUpgradeDeadlock(t *testing.T) {
	const change = "UPDATE t SET k=2,v=v+1 WHERE k=1"
	for _, prepared := range []bool{false, true} {
		t.Run(fmt.Sprintf("prepared=%t", prepared), func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, backend := range p.Backends() {
				t.Run(backend.Name, func(t *testing.T) {
					a, b := fixture.LockConnections(t, p.Ctx, backend.DB)
					fixture.LockExec(t, p.Ctx, a, "CREATE TABLE t(k INT CONSTRAINT u UNIQUE,v INT)", 0)
					fixture.LockExec(t, p.Ctx, a, "INSERT INTO t VALUES(1,0)", 1)
					tuple := fixture.RowLockCTID(t, p.Ctx, a, "SELECT ctid::text FROM t")
					conns := []*sql.Conn{a, b}
					xids := make([]string, len(conns))
					for i, conn := range conns {
						fixture.LockExec(t, p.Ctx, conn, "BEGIN", 0)
						fixture.RunStep(t, p.Ctx, conn, backend.Recorder, fixture.Select("SELECT k FROM t FOR KEY SHARE", []string{"k"}, []string{"INT4"}, [][]any{{int64(1)}}))
						if err := conn.QueryRowContext(p.Ctx, "SELECT pg_current_xact_id()::text").Scan(&xids[i]); err != nil {
							t.Fatal(err)
						}
					}
					pids := make([]int, len(conns))
					if backend.PG {
						pids[0], pids[1] = fixture.RowPIDs(t, p.Ctx, a, b)
					}
					upgrade := func(conn fixture.Executor) func() fixture.RelationOutcome {
						return fixture.LockOperation(t, p.Ctx, func(ctx context.Context) fixture.RelationOutcome {
							return fixture.RowExecute(ctx, conn, change, prepared)
						})
					}
					first := upgrade(a)
					if backend.PG {
						fixture.RowWait(t, p.Ctx, pids[0], pids[1])
					}
					second := upgrade(b)
					outcomes := []fixture.RelationOutcome{first(), second()}
					if (outcomes[0].Err == nil) == (outcomes[1].Err == nil) {
						t.Fatal("want exactly one deadlock victim and one successful updater", outcomes)
					}
					victim := 0
					if outcomes[0].Err == nil {
						victim = 1
					}
					survivor := 1 - victim
					if outcomes[victim].Result != nil {
						t.Fatal("deadlock victim returned a result")
					}
					fixture.LockAffected(t, outcomes[survivor].Result, 1)
					fixture.State(t, outcomes[victim].Err, "40P01")
					want := fixture.ControlsReferenceDiagnostic("40P01", "deadlock detected")
					want.Hint = "See server log for query details."
					want.Context = "while updating tuple " + tuple + ` in relation "t"`
					if backend.PG {
						want.Detail = fmt.Sprintf("Process %d waits for ShareLock on transaction %s; blocked by process %d.\nProcess %d waits for ShareLock on transaction %s; blocked by process %d.",
							pids[victim], xids[survivor], pids[survivor], pids[survivor], xids[victim], pids[victim])
					} else {
						want.Detail = uniqueKeyUpgradeNativeDetail(t, outcomes[victim].Err)
					}
					fixture.AssertDiagnostic(t, outcomes[victim].Err, &want)
					fixture.RunStep(t, p.Ctx, conns[victim], backend.Recorder, fixture.ImplicitError("SELECT k FROM t", fixture.TransactionAborted()))
					fixture.LockExec(t, p.Ctx, conns[victim], "ROLLBACK", 0)
					fixture.LockExec(t, p.Ctx, conns[survivor], "COMMIT", 0)
					fixture.RunStep(t, p.Ctx, conns[victim], backend.Recorder, fixture.Select("SELECT k,v FROM t", []string{"k", "v"}, []string{"INT4", "INT4"}, [][]any{{int64(2), int64(1)}}))
				})
			}
		})
	}
}

// Native edges name opaque transaction and session identities. The closed
// two-edge cycle over one row, with its upgrade modes, is mandatory.
func uniqueKeyUpgradeNativeDetail(t *testing.T, err error) string {
	t.Helper()
	detail := fixture.ExtractDiagnostic(t, err).Detail
	party := `transaction ([0-9]+ \(session [0-9]+, epoch [0-9]+\))`
	edge := `(?i:` + party + `) waits for (NoKeyUpdate|Update) on relation ([0-9]+) \(class 1259, sub-ID 0, epoch ([0-9]+)\) row ([0-9]+); blocked by ` + party + `\.`
	m := regexp.MustCompile(`^` + edge + "\n" + edge + `$`).FindStringSubmatch(detail)
	if m == nil || m[1] == m[6] || m[1] != m[12] || m[7] != m[6] ||
		m[2] == m[8] || m[3] != m[9] || m[4] != m[10] || m[5] != m[11] {
		t.Fatalf("want a closed two-edge upgrade cycle over one row: %q", detail)
	}
	return detail
}
