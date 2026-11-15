package core_test

import (
	"context"
	"database/sql/driver"
	"errors"
	"reflect"
	"testing"
	"time"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqltype"
)

func TestSQLCursorHoldPublication(t *testing.T) {
	t.Run("independent_promotion_before_failure", func(t *testing.T) {
		s := cursorUnitSetup(t)
		enginetest.SessionSQL(t, s, "DECLARE old CURSOR WITH HOLD FOR SELECT i FROM unit_rows ORDER BY i")
		enginetest.SessionSQL(t, s, "COMMIT")
		enginetest.SessionSQL(t, s, "BEGIN")
		enginetest.SessionSQL(t, s, "DECLARE good CURSOR WITH HOLD FOR SELECT i FROM unit_rows ORDER BY i")
		enginetest.SessionSQL(t, s, "DECLARE bad CURSOR WITH HOLD FOR SELECT i FROM unit_rows ORDER BY i")
		enginetest.SessionSQL(t, s, "DECLARE ordinary CURSOR FOR SELECT i FROM unit_rows")
		good, bad := core.PayloadOf(s).Cursors.Entries["good"], core.PayloadOf(s).Cursors.Entries["bad"]
		goodPin, badPin, badCell := good.Source.View, bad.Source.View, core.CursorAuthority(bad)
		original, calls := core.CursorRoot(bad).Expressions[0], 0
		sentinel := errors.New("remaining projection failed")
		core.CursorRoot(bad).Expressions[0] = enginetest.QueryProbe(original.ResultUsage(), func(ctx *exec.Context) (sqltype.Value, error) {
			calls++
			if calls == 2 {
				return sqltype.Value{}, sentinel
			}
			return original.Eval(ctx)
		})
		enginetest.SessionSQL(t, s, "INSERT INTO unit_rows VALUES(4)")
		result, err := cursorUnitExecute(t, s, context.Background(), "COMMIT")
		if !errors.Is(err, sentinel) || result.Rows != nil || result.Count != 0 || calls != 2 || !core.CursorPromoted(good) || core.PayloadOf(s).Cursors.Entries["good"] != good || core.PayloadOf(s).Cursors.Entries["bad"] != nil || core.PayloadOf(s).Cursors.Entries["ordinary"] != nil || core.CursorValues(bad) != nil || bad.Source != nil || badPin.Load() != nil || goodPin.Load() != nil || badCell.Host != nil || s.Transactions.State != session.TxIdle {
			t.Fatal("failed end retracts promotion or publishes pending store", result, err, calls)
		}
		cursorUnitBatch(t, s, "FETCH ALL FROM good", [][]driver.Value{{int64(1)}, {int64(2)}, {int64(3)}})
		cursorUnitBatch(t, s, "FETCH 1 FROM old", [][]driver.Value{{int64(1)}})
		if got := enginetest.Tuples(enginetest.SessionSQL(t, s, "SELECT i FROM unit_rows ORDER BY i")); !reflect.DeepEqual(got, [][]driver.Value{{int64(1)}, {int64(2)}, {int64(3)}}) {
			t.Fatal("failed commit publishes private write", got)
		}
	})
	t.Run("promotion_before_real_ssi_publication", func(t *testing.T) {
		e := engine.New()
		s, peer := enginetest.StartSession(t, e, nil), enginetest.StartSession(t, e, nil)
		enginetest.SessionSQL(t, s, "CREATE TABLE hold_ssi(class INT,v INT)")
		enginetest.SessionSQL(t, s, "INSERT INTO hold_ssi VALUES(1,10),(2,20)")
		enginetest.SessionSQL(t, s, "CREATE SEQUENCE hold_ssi_draw START 10 CACHE 1")
		enginetest.SessionSQL(t, s, "BEGIN ISOLATION LEVEL SERIALIZABLE")
		enginetest.SessionSQL(t, peer, "BEGIN ISOLATION LEVEL SERIALIZABLE")
		enginetest.SessionSQL(t, s, "SELECT v FROM hold_ssi WHERE class=1").Rows.Close()
		enginetest.SessionSQL(t, peer, "SELECT v FROM hold_ssi WHERE class=2").Rows.Close()
		enginetest.SessionSQL(t, s, "INSERT INTO hold_ssi VALUES(2,30)")
		enginetest.SessionSQL(t, peer, "INSERT INTO hold_ssi VALUES(1,40)")
		enginetest.SessionSQL(t, s, "DECLARE h CURSOR WITH HOLD FOR SELECT nextval('hold_ssi_draw') AS n")
		c := core.PayloadOf(s).Cursors.Entries["h"]
		original, calls := core.CursorRoot(c).Expressions[0], 0
		core.CursorRoot(c).Expressions[0] = enginetest.QueryProbe(original.ResultUsage(), func(eval *exec.Context) (sqltype.Value, error) {
			calls++
			return original.Eval(eval)
		})
		enginetest.SessionSQL(t, peer, "COMMIT")
		before := serializableSnapshotPublication(e)
		target := enginetest.RoleTableRef(t, e, "hold_ssi")
		backing := e.Storage.Relations[target.Address]
		abortBacking := enginetest.CaptureHeapAbort(backing)
		created := s.Transactions.Writes[target.Address]
		roles := e.RoleStore.Published
		result, err := cursorUnitExecute(t, s, context.Background(), "COMMIT")
		serializableUnitDiagnostic(t, err, "Canceled on identification as a pivot, during commit attempt.")
		after := serializableSnapshotPublication(e)
		enginetest.AssertHeapAbort(t, backing, abortBacking, 1, created...)
		// The snapshot's generation includes physical slots. Assert that exact
		// disposal above, then retain the full committed storage/index comparison.
		targetAfter := after.storage[target.Address]
		targetAfter.generation = before.storage[target.Address].generation
		after.storage[target.Address] = targetAfter
		if result.Rows != nil || calls != 1 || !core.CursorPromoted(c) || core.CursorCount(c) != 1 || c.Source != nil || core.CursorAuthority(c) != nil || e.Catalog.State != before.catalog || e.RoleStore.Published != roles || e.Visibility.CommitSeq() != before.frontier || !reflect.DeepEqual(before.storage, after.storage) || !reflect.DeepEqual(before.indexes, after.indexes) {
			t.Fatal("final SSI failure retracts export or publishes private storage", result, calls)
		}
		cursorUnitBatch(t, s, "FETCH ALL FROM h", [][]driver.Value{{int64(10)}})
		cursorUnitBatch(t, s, "FETCH ALL FROM h", [][]driver.Value{})
		if calls != 1 {
			t.Fatal("post-publication-failure FETCH reevaluates sequence target", calls)
		}
		if got := enginetest.Tuples(enginetest.SessionSQL(t, s, "SELECT last_value,is_called FROM hold_ssi_draw")); !reflect.DeepEqual(got, [][]driver.Value{{int64(10), true}}) {
			t.Fatal("failed publication changes consumed sequence effects", got)
		}
	})
	t.Run("implicit_install_is_not_completion", func(t *testing.T) {
		s := cursorUnitSetup(t)
		enginetest.SessionSQL(t, s, "ROLLBACK")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		op, err := s.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer op.Done()
		scope, err := core.EngineOf(s).StartStatement(op)
		if err != nil {
			t.Fatal(err)
		}
		defer scope.Finish(context.Canceled)
		result, err := scope.Execute(enginetest.Statement(t, "DECLARE implicit_h CURSOR WITH HOLD FOR SELECT i FROM unit_rows"), 0, nil)
		if err != nil || result.Rows != nil || scope.Completed || !core.ScopeSessionCompleted(scope) {
			t.Fatal("installation classified as external completion", result, err)
		}
		c := core.PayloadOf(s).Cursors.Entries["implicit_h"]
		pin, cell := c.Source.View, core.CursorAuthority(c)
		cancel()
		if err := scope.Finish(nil); !errors.Is(err, context.Canceled) {
			t.Fatal("implicit materialization cancellation suppressed", err)
		}
		if core.PayloadOf(s).Cursors.Entries["implicit_h"] != nil || pin.Load() != nil || cell.Host != nil || s.Transactions.State != session.TxIdle {
			t.Fatal("failed implicit declaration retains producer")
		}
	})
	t.Run("late_cancel_keeps_successful_export", func(t *testing.T) {
		s := cursorUnitSetup(t)
		enginetest.SessionSQL(t, s, "DECLARE h CURSOR WITH HOLD FOR SELECT i FROM unit_rows ORDER BY i")
		enginetest.SessionSQL(t, s, "INSERT INTO unit_rows VALUES(4)")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		op, err := s.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		result, err := core.EngineOf(s).Commit(op, s.Transactions.Ref)
		if err != nil || !result.Committed {
			op.Done()
			t.Fatal(result, err)
		}
		cancel()
		op.Done()
		cursorUnitBatch(t, s, "FETCH ALL FROM h", [][]driver.Value{{int64(1)}, {int64(2)}, {int64(3)}})
		if got := enginetest.Tuples(enginetest.SessionSQL(t, s, "SELECT i FROM unit_rows ORDER BY i")); len(got) != 4 {
			t.Fatal("late cancel retracts durable publication", got)
		}
	})
}

func TestSQLCursorHoldCancellation(t *testing.T) {
	for _, sequenceWait := range []bool{false, true} {
		name := "projection"
		if sequenceWait {
			name = "sequence_wait"
		}
		t.Run(name, func(t *testing.T) {
			e := engine.New()
			s := enginetest.StartSession(t, e, nil)
			holder := enginetest.StartSession(t, e, nil)
			enginetest.SessionSQL(t, s, "CREATE TABLE unit_rows(i INT NOT NULL)")
			enginetest.SessionSQL(t, s, "INSERT INTO unit_rows VALUES(1),(2),(3)")
			enginetest.SessionSQL(t, s, "CREATE SEQUENCE hold_draw START 10 CACHE 1")
			enginetest.SessionSQL(t, s, "DECLARE old CURSOR WITH HOLD FOR SELECT i FROM unit_rows ORDER BY i")
			enginetest.SessionSQL(t, s, "BEGIN")
			query := "SELECT i FROM unit_rows ORDER BY i"
			if sequenceWait {
				query = "SELECT nextval('hold_draw') AS n FROM unit_rows"
			}
			enginetest.SessionSQL(t, s, "DECLARE h CURSOR WITH HOLD FOR "+query)
			c, ref := core.PayloadOf(s).Cursors.Entries["h"], s.Transactions.Ref
			ticket := s.Transactions.Ticket
			pin, cell := c.Source.View, core.CursorAuthority(c)
			enginetest.SessionSQL(t, s, "INSERT INTO unit_rows VALUES(4)")
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			entered := make(chan struct{})
			if sequenceWait {
				holderRef := enginetest.TransactionBegin(t, holder)
				enginetest.SessionSQL(t, holder, "ALTER SEQUENCE hold_draw RESTART 20")
				defer enginetest.TransactionEnd(t, holder, holderRef, false)
			} else {
				original, calls := core.CursorRoot(c).Expressions[0], 0
				core.CursorRoot(c).Expressions[0] = enginetest.QueryProbe(original.ResultUsage(), func(eval *exec.Context) (sqltype.Value, error) {
					calls++
					if calls == 2 {
						close(entered)
						<-eval.Context.Done()
						return sqltype.Value{}, eval.Context.Err()
					}
					return original.Eval(eval)
				})
			}
			done := make(chan error, 1)
			joined := false
			defer func() {
				cancel()
				if !joined {
					enginetest.LockAwait(t, done, context.Canceled)
				}
			}()
			go func() {
				op, err := s.Acquire(ctx)
				if err == nil {
					_, err = e.Commit(op, ref)
					op.Done()
				}
				done <- err
			}()
			if sequenceWait {
				enginetest.LockPending(t, e, 1)
				lockState := e.Locks.Inspect()
				var pending *lock.Waiter
				for _, entry := range lockState.Resources {
					for i := range entry.Pending {
						pending = &entry.Pending[i]
					}
				}
				correct := pending != nil && pending.Provenance == ref && pending.Ticket == ticket
				if !correct {
					t.Fatal("materialization does not wait under original transaction ticket")
				}
			} else {
				select {
				case <-entered:
				case err := <-done:
					joined = true
					t.Fatal("commit finished before actual projection barrier", err)
				case <-ctx.Done():
					t.Fatal("projection never entered", ctx.Err())
				}
			}
			cancel()
			enginetest.LockAwait(t, done, context.Canceled)
			joined = true
			if core.CursorPromoted(c) || core.CursorValues(c) != nil || c.Source != nil || core.CursorQueryStage(c) != nil || pin.Load() != nil || cell.Host != nil || core.PayloadOf(s).Cursors.Entries["h"] != nil || s.Transactions.Ticket != nil || s.Transactions.State != session.TxIdle {
				t.Fatal("canceled commit retains partial store/producer/admission")
			}
			s.Mu.Lock()
			retired := s.Timeouts.Authority == (ids.TxRef{}) && s.Timeouts.Transaction.Deadline.IsZero()
			s.Mu.Unlock()
			if !retired {
				t.Fatal("failed materialization retains transaction timeout authority")
			}
			cursorUnitBatch(t, s, "FETCH 1 FROM old", [][]driver.Value{{int64(1)}})
			if got := enginetest.Tuples(enginetest.SessionSQL(t, s, "SELECT i FROM unit_rows ORDER BY i")); !reflect.DeepEqual(got, [][]driver.Value{{int64(1)}, {int64(2)}, {int64(3)}}) {
				t.Fatal("canceled commit publishes private write", got)
			}
			s.RequestEnd(session.CleanClose)
			if err := s.WaitEnd(context.Background()); err != nil || len(core.PayloadOf(s).Cursors.Entries) != 0 {
				t.Fatal("session end retains old exported store", err)
			}
		})
	}
}
