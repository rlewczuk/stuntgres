package reference_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"

	"stuntgres/reference/fixture"
)

// routineUpsertWaiter runs query on waiter in the background and returns once
// it waits for a row or key of holder.
func routineUpsertWaiter(t *testing.T, ctx context.Context, b fixture.Backend, waiter, holder *sql.Conn, query string) <-chan error {
	t.Helper()
	waiterPID, holderPID := 0, 0
	if b.PG {
		waiterPID, holderPID = fixture.RowPIDs(t, ctx, waiter, holder)
	}
	done := make(chan error, 1)
	go func() {
		defer fixture.TrackNativeWorker(t)()
		_, err := waiter.ExecContext(ctx, query)
		done <- err
	}()
	if b.PG {
		fixture.RowWait(t, ctx, waiterPID, holderPID)
	} else if err, completed, failure := fixture.AwaitNativeWorker(t, ctx, done, "(*relationRequest).wait("); completed || failure != nil {
		t.Fatal("upsert did not wait for the other session", err, failure)
	}
	return done
}

// Two sessions upsert one key, one of them twice in a routine.
func TestReferenceInsertConflictRoutineConcurrent(t *testing.T) {
	table := fixture.Exec("CREATE TABLE b(k int PRIMARY KEY, i int)", 0)
	routine := "DO $$BEGIN " + routineUpsertAdd("1", "1") + "; " + routineUpsertAdd("1", "10") + "; END$$"
	single := routineUpsertAdd("1", "100")
	for _, level := range []string{"READ UNCOMMITTED", "READ COMMITTED", "REPEATABLE READ", "SERIALIZABLE"} {
		stable := level == "REPEATABLE READ" || level == "SERIALIZABLE"
		for _, routineHolds := range []bool{true, false} {
			for _, commit := range []bool{true, false} {
				for _, present := range []bool{true, false} {
					t.Run(fmt.Sprintf("%s/routine_holds=%t/commit=%t/present=%t", level, routineHolds, commit, present), func(t *testing.T) {
						insertConflictScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
							ctx, cancel := context.WithTimeout(p.Ctx, fixture.Liveness)
							defer cancel()
							holder, waiter := fixture.LockConnections(t, ctx, b.DB)
							run := func(session *sql.Conn, query string) {
								t.Helper()
								if _, err := session.ExecContext(ctx, query); err != nil {
									t.Fatal(query, err)
								}
							}
							fixture.RunStep(t, ctx, holder, b.Recorder, table)
							base := int64(0)
							if present {
								base = 1000
								run(holder, "INSERT INTO b VALUES(1,1000)")
							}
							held, heldValue, waiting, waitingValue := routine, int64(11), single, int64(100)
							if !routineHolds {
								held, heldValue, waiting, waitingValue = waiting, waitingValue, held, heldValue
							}
							run(holder, "BEGIN ISOLATION LEVEL "+level)
							run(waiter, "BEGIN ISOLATION LEVEL "+level)
							run(holder, held)
							done := routineUpsertWaiter(t, ctx, b, waiter, holder, waiting)
							want := base + waitingValue
							if commit {
								want += heldValue
								run(holder, "COMMIT")
							} else {
								run(holder, "ROLLBACK")
							}
							err := <-done // bounded by ctx
							if commit && stable {
								want = base + heldValue
								fixture.State(t, err, "40001")
								run(waiter, "ROLLBACK")
							} else {
								fixture.State(t, err, "")
								run(waiter, "COMMIT")
							}
							fixture.RunStep(t, ctx, holder, b.Recorder, routineUpsertRows("k,i", "b", routineUpsertRow(1, want)))
						})
					})
				}
			}
		}
		t.Run(level+"/counter", func(t *testing.T) {
			insertConflictScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
				routineUpsertCounter(t, p, b, level)
			})
		})
	}
}

// routineUpsertCounter lets two sessions count at once, retrying serialization
// failures: no upsert is lost and none fails otherwise.
func routineUpsertCounter(t *testing.T, p *fixture.Pair, b fixture.Backend, level string) {
	const times = 25
	ctx, cancel := context.WithTimeout(p.Ctx, fixture.Liveness)
	defer cancel()
	first, second := fixture.LockConnections(t, ctx, b.DB)
	for _, query := range []string{
		"CREATE TABLE b(k int PRIMARY KEY, i int)",
		"CREATE FUNCTION f() RETURNS void LANGUAGE plpgsql AS $$BEGIN " + routineUpsertAdd("1", "1") + "; " + routineUpsertAdd("1", "1") + "; END$$",
	} {
		fixture.LockExec(t, ctx, first, query, 0)
	}
	count := func(session *sql.Conn, query string) error {
		if _, err := session.ExecContext(ctx, "SET default_transaction_isolation='"+level+"'"); err != nil {
			return err
		}
		for range times {
			for {
				_, err := session.ExecContext(ctx, query)
				var state interface{ SQLState() string }
				if err != nil && errors.As(err, &state) && state.SQLState() == "40001" {
					continue
				}
				if err != nil {
					return err
				}
				break
			}
		}
		_, err := session.ExecContext(ctx, "RESET default_transaction_isolation")
		return err
	}
	done := make(chan error, 1)
	go func() { done <- count(second, routineUpsertAdd("1", "1")) }()
	err := count(first, "DO 'BEGIN PERFORM f(); END'")
	if other := <-done; err != nil || other != nil {
		t.Fatal("concurrent upserts", err, other)
	}
	fixture.RunStep(t, ctx, first, b.Recorder, routineUpsertRows("k,i", "b", routineUpsertRow(1, 3*times)))
}
