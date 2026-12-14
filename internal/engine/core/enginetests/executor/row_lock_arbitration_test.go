package executor_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqlstate"
)

func TestRowLockRelationAuthority(t *testing.T) {
	for _, clause := range rowLockTestClauses {
		t.Run(clause, func(t *testing.T) {
			e, a, b, _ := rowLockEngineFixture(t)
			ar := enginetest.TransactionBegin(t, a)
			op := enginetest.TransactionOperation(t, a)
			ast := enginetest.Statement(t, "SELECT v FROM t WHERE id=99 "+clause)
			if _, err := e.Describe(op, ast); err != nil {
				t.Fatal(err)
			}
			op.Done()
			lockState := e.Locks.Inspect()
			rowHolds := 0
			relationHolds := 0
			for resource, entry := range lockState.Resources {
				held := entry.Holders[a.Transactions.Ticket].Mode
				if resource.Row != 0 && held != 0 {
					rowHolds++
				}
				if resource.Row == 0 && held == lock.RowShare {
					relationHolds++
				}
			}
			if rowHolds != 0 || relationHolds != 1 {
				t.Fatal("prepare authority", rowHolds, relationHolds)
			}
			enginetest.TransactionRows(t, a, "SELECT v FROM t WHERE id=99 "+clause)
			br := enginetest.TransactionBegin(t, b)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := enginetest.LockAsync(e, b, ctx, "LOCK TABLE t IN ACCESS EXCLUSIVE MODE", false)
			enginetest.LockPending(t, e, 1)
			cancel()
			enginetest.LockAwait(t, done, context.Canceled)
			enginetest.TransactionEnd(t, b, br, false)
			enginetest.TransactionEnd(t, a, ar, false)
			enginetest.LockEmpty(t, e)
		})
	}
}
func TestRowLockTimeouts(t *testing.T) {
	for _, setting := range []string{"lock_timeout", "statement_timeout"} {
		t.Run(setting, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e, a, b, _ := rowLockEngineFixture(t)
				tuple := enginetest.RowLockCTID(t, a, "SELECT ctid::text FROM t WHERE id=1")
				ar := enginetest.TransactionBegin(t, a)
				enginetest.TransactionRows(t, a, "SELECT v FROM t WHERE id=1 FOR UPDATE", 10)
				enginetest.SessionSQL(t, b, "SET "+setting+"='20ms'")
				ast := enginetest.Statement(t, "SELECT v FROM t WHERE id=1 FOR KEY SHARE")
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				op, _, err := b.AcquireCommand(ctx)
				if err != nil {
					t.Fatal(err)
				}
				done := make(chan deleteOutcome, 1)
				go func() {
					result, err := e.Execute(op, ast, 0, nil)
					err = op.CommandError(err)
					op.Done()
					done <- deleteOutcome{result, err}
					close(done)
				}()
				t.Cleanup(func() {
					cancel()
					select {
					case remaining := <-done:
						if remaining.result.Rows != nil {
							remaining.result.Rows.Close()
						}
					case <-time.After(5 * time.Second):
						t.Error("SQL timeout waiter did not join")
					}
				})
				synctest.Wait()
				if !rowLockPending(e, a.Transactions.Ticket, lock.ForKeyShare) {
					t.Fatal("exact row request not queued")
				}
				var outcome deleteOutcome
				select {
				case outcome = <-done:
				case <-ctx.Done():
					t.Fatal("SQL timeout did not precede bounded caller deadline", ctx.Err())
				}
				code, message := "55P03", "canceling statement due to lock timeout"
				if setting == "statement_timeout" {
					code, message = "57014", "canceling statement due to statement timeout"
				}
				want := sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: code, Message: message, Context: `while locking tuple ` + tuple + ` in relation "t"`}
				var diagnostic *sqlstate.Error
				if !errors.As(outcome.err, &diagnostic) || *diagnostic != want {
					t.Fatalf("diagnostic = %#v (%v), want %#v", diagnostic, outcome.err, want)
				}
				enginetest.SessionSQL(t, b, "RESET "+setting)
				enginetest.TransactionEnd(t, a, ar, false)
				enginetest.LockEmpty(t, e)
			})
		})
	}
}

func rowLockPending(e *core.Engine, holder *lock.Ticket, mode lock.Mode) bool {
	lockState := e.Locks.Inspect()
	for resource, entry := range lockState.Resources {
		if resource.Row == 0 || entry.Holders[holder].Mode == 0 {
			continue
		}
		for _, request := range entry.Pending {
			if request.Mode == mode && !request.Terminal && request.Ticket != holder {
				return true
			}
		}
	}
	return false
}
func TestRowLockDeadlock(t *testing.T) {
	e, a, b, _ := rowLockEngineFixture(t)
	row1 := enginetest.RowLockCTID(t, a, "SELECT ctid::text FROM t WHERE id=1")
	row2 := enginetest.RowLockCTID(t, b, "SELECT ctid::text FROM t WHERE id=2")
	ar, br := enginetest.TransactionBegin(t, a), enginetest.TransactionBegin(t, b)
	enginetest.TransactionRows(t, a, "SELECT v FROM t WHERE id=1 FOR KEY SHARE", 10)
	enginetest.TransactionRows(t, b, "SELECT v FROM t WHERE id=2 FOR UPDATE", 20)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	first := deleteAsync(t, a, ctx, "SELECT v FROM t WHERE id=2 FOR KEY SHARE")
	rowLockQueued(t, e, b.Transactions.Ticket, lock.ForKeyShare)
	second := deleteAsync(t, b, ctx, "SELECT v FROM t WHERE id=1 FOR UPDATE")
	var outcome deleteOutcome
	var remaining <-chan deleteOutcome
	var tuple, otherTuple string
	select {
	case outcome = <-first:
		remaining = second
		tuple, otherTuple = row2, row1
	case outcome = <-second:
		remaining = first
		tuple, otherTuple = row1, row2
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var survivor deleteOutcome
	select {
	case survivor = <-remaining:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// Finish releases the victim's locks before its worker reports the error;
	// the successful survivor may therefore be received first. Join both and
	// identify the victim by its error, not channel completion order.
	if outcome.err == nil {
		outcome, survivor = survivor, outcome
		tuple = otherTuple
	}
	if outcome.result.Rows != nil {
		defer outcome.result.Rows.Close()
	}
	if survivor.result.Rows != nil {
		defer survivor.result.Rows.Close()
	}
	var diagnostic *sqlstate.Error
	wantContext := `while locking tuple ` + tuple + ` in relation "t"`
	if !errors.As(outcome.err, &diagnostic) || diagnostic.Code != "40P01" || diagnostic.Message != "deadlock detected" || diagnostic.Hint != "See server log for query details." || diagnostic.Position != "" || diagnostic.Context != wantContext || !strings.Contains(diagnostic.Detail, "waits for KeyShare on relation ") || !strings.Contains(diagnostic.Detail, "waits for Update on relation ") {
		t.Fatal(outcome.err, diagnostic)
	}
	if outcome.result.Rows != nil {
		outcome.result.Rows.Close()
		t.Fatal("deadlock exposed cursor")
	}
	if survivor.err != nil {
		t.Fatal(survivor.err)
	}
	if survivor.result.Rows == nil {
		t.Fatal("missing survivor result")
	}
	survivor.result.Rows.Close()
	enginetest.TransactionEnd(t, a, ar, false)
	enginetest.TransactionEnd(t, b, br, false)
	enginetest.LockEmpty(t, e)
}

func deleteAsync(t *testing.T, s *session.Session, ctx context.Context, query string) <-chan deleteOutcome {
	t.Helper()
	ast := enginetest.Statement(t, query)
	done := make(chan deleteOutcome, 1)
	go func() {
		op, err := s.Acquire(ctx)
		var result core.Result
		if err == nil {
			result, err = core.EngineOf(s).Execute(op, ast, 0, nil)
			op.Done()
		}
		done <- deleteOutcome{result, err}
	}()
	return done
}
