package reference_test

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceForeignActionsConcurrentDDL(t *testing.T) {
	foreignActionsScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
		run(fixture.Exec("CREATE TABLE p(id INT PRIMARY KEY)", 0))
		run(fixture.Exec("CREATE TABLE c(pid INT REFERENCES p ON DELETE CASCADE,note TEXT)", 0))
		run(fixture.Exec("INSERT INTO p VALUES(1),(2)", 2))
		run(fixture.Exec("INSERT INTO c VALUES(1,'first'),(2,'second')", 2))
		a, z := fixture.LockConnections(t, p.Ctx, b.DB)
		holderPID, waiterPID := foreignActionsPIDs(t, p, b, a, z)
		ddl, err := b.DB.Conn(p.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer ddl.Close()
		fixture.LockExec(t, p.Ctx, ddl, "SET lock_timeout='100ms'", 0)
		holder, err := a.BeginTx(p.Ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer holder.Rollback()
		fixture.RowAffected(t, p.Ctx, holder, "UPDATE c SET note='latest' WHERE pid=1", false, 1)
		// Rollback-to restores the child and preserves the earlier row holder.
		fixture.LockExec(t, p.Ctx, holder, "SAVEPOINT drop_boundary", 0)
		fixture.LockExec(t, p.Ctx, holder, "DROP TABLE c", 0)
		fixture.LockExec(t, p.Ctx, holder, "ROLLBACK TO drop_boundary", 0)
		q := "DELETE FROM p WHERE id=$1"
		stmt, err := z.PrepareContext(p.Ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		defer stmt.Close()
		started := make(chan struct{})
		join := fixture.LockOperation(t, p.Ctx, func(ctx context.Context) fixture.RelationOutcome {
			close(started)
			r, e := stmt.ExecContext(ctx, 1)
			return fixture.RelationOutcome{Result: r, Err: e}
		})
		<-started
		foreignActionsWait(t, p, b, waiterPID, holderPID)
		// DROP cannot bypass the admitted child RX owners on either backend.
		fixture.RunStep(t, p.Ctx, ddl, b.Recorder, fixture.ForeignKeyFail("DROP TABLE c", fixture.ForeignKeyError("55P03", "canceling statement due to lock timeout", "", "", ""), false))
		fixture.LockExec(t, p.Ctx, ddl, "SET lock_timeout=0", 0)
		if err = holder.Commit(); err != nil {
			t.Fatal(err)
		}
		o := join()
		if o.Err != nil {
			t.Fatal(o.Err)
		}
		fixture.LockAffected(t, o.Result, 1)
		run(foreignKeyIntRows("SELECT pid FROM c", "pid", 2))
		run(fixture.Exec("DROP TABLE c", 0))
		run(fixture.Exec("CREATE TABLE c(pid INT CONSTRAINT replacement_fk REFERENCES p ON DELETE RESTRICT)", 0))
		run(fixture.Exec("INSERT INTO c VALUES(2)", 1))
		s := fixture.ForeignKeyFail(q, foreignActionsRestrict("p", "c", "replacement_fk", `Key (id)=(2) is referenced from table "c".`), false)
		s.Args = []any{2}
		fixture.RunStep(t, p.Ctx, fixture.HeldStatement{Executor: z, Statement: stmt, SQL: q}, b.Recorder, s)
		run(foreignKeyIntRows("SELECT id FROM p", "id", 2))
		run(foreignKeyIntRows("SELECT pid FROM c", "pid", 2))
	})
}

func TestReferenceForeignActionsCancellationDeadlock(t *testing.T) {
	foreignActionsScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
		run(fixture.Exec("CREATE TABLE p(id INT PRIMARY KEY)", 0))
		run(fixture.Exec("CREATE TABLE c(id INT PRIMARY KEY,pid INT REFERENCES p ON DELETE CASCADE,note TEXT)", 0))
		run(fixture.Exec("INSERT INTO p VALUES(1),(2)", 2))
		run(fixture.Exec("INSERT INTO c VALUES(10,1,'first'),(20,2,'second')", 2))
		a, z := fixture.LockConnections(t, p.Ctx, b.DB)
		parentTuple := fixture.RowLockCTID(t, p.Ctx, a, "SELECT ctid::text FROM p WHERE id=1")
		var cascadeContext string
		if b.PG {
			childTuple := fixture.RowLockCTID(t, p.Ctx, a, "SELECT ctid::text FROM c WHERE id=20")
			cascadeContext = "while deleting tuple " + childTuple + ` in relation "c"`
			fixture.LockExec(t, p.Ctx, a, "SET deadlock_timeout='100ms'", 0)
			fixture.LockExec(t, p.Ctx, z, "SET deadlock_timeout='100ms'", 0)
		}
		x, err := a.BeginTx(p.Ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer x.Rollback()
		y, err := z.BeginTx(p.Ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer y.Rollback()
		fixture.RowAffected(t, p.Ctx, x, "DELETE FROM p WHERE id=1", false, 1)
		fixture.RowAffected(t, p.Ctx, y, "UPDATE c SET note='held' WHERE id=20", false, 1)
		var pids [2]int
		var xids [2]string
		if b.PG {
			for i, tx := range []*sql.Tx{x, y} {
				if err := tx.QueryRowContext(p.Ctx, "SELECT pg_backend_pid(),pg_current_xact_id()::text").Scan(&pids[i], &xids[i]); err != nil {
					t.Fatal(err)
				}
			}
		}
		first := fixture.LockOperation(t, p.Ctx, func(ctx context.Context) fixture.RelationOutcome {
			return fixture.RowExecute(ctx, x, "DELETE FROM p WHERE id=2", true)
		})
		foreignActionsWait(t, p, b, pids[0], pids[1])
		second := fixture.LockOperation(t, p.Ctx, func(ctx context.Context) fixture.RelationOutcome {
			return fixture.RowExecute(ctx, y, "DELETE FROM p WHERE id=1", true)
		})
		out := [2]fixture.RelationOutcome{first(), second()}
		victim := -1
		for i, o := range out {
			if o.Err != nil {
				if victim != -1 {
					t.Fatal("both owners failed", out[0].Err, out[1].Err)
				}
				victim = i
			} else {
				fixture.LockAffected(t, o.Result, 1)
			}
		}
		if victim < 0 {
			t.Fatal("action deadlock had no victim")
		}
		want := fixture.ForeignKeyError("40P01", "deadlock detected", "", "", "")
		want.Hint = "See server log for query details."
		want.Context = "while deleting tuple " + parentTuple + ` in relation "p"`
		if victim == 0 {
			want.Context = cascadeContext // Native's internal wait adds only the SPI frame.
			want = foreignActionsContext(want, foreignActionsSQL("c", "pid", "CASCADE", "DELETE"))
		}
		if b.PG {
			other := 1 - victim
			want.Detail = fmt.Sprintf("Process %d waits for ShareLock on transaction %s; blocked by process %d.\nProcess %d waits for ShareLock on transaction %s; blocked by process %d.", pids[victim], xids[other], pids[other], pids[other], xids[victim], pids[victim])
			fixture.AssertDiagnostic(t, out[victim].Err, &want)
		} else {
			fixture.DeadlockPublicErrorWithContext(t, out[victim].Err, "", want.Context)
		}
		if victim == 0 {
			if err = x.Rollback(); err != nil {
				t.Fatal(err)
			}
			if err = y.Commit(); err != nil {
				t.Fatal(err)
			}
			run(foreignKeyIntRows("SELECT id FROM p", "id", 2))
			run(fixture.Select("SELECT id,pid,note FROM c", []string{"id", "pid", "note"}, []string{"INT4", "INT4", "TEXT"}, [][]any{{int64(20), int64(2), "held"}}))
		} else {
			if err = y.Rollback(); err != nil {
				t.Fatal(err)
			}
			if err = x.Commit(); err != nil {
				t.Fatal(err)
			}
			run(foreignKeyIntRows("SELECT id FROM p", "id"))
			run(foreignKeyIntRows("SELECT id FROM c", "id"))
		}
	})
}
