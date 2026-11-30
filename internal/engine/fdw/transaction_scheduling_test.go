package fdw

import (
	"context"
	"errors"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqlstate"
)

func TestFDWSettlementScheduling(t *testing.T) {
	commitOnly := SettlementPolicy{StockPostgres: true, ParallelCommit: true}
	abortOnly := SettlementPolicy{StockPostgres: true, ParallelAbort: true}
	stockDefault := SettlementPolicy{StockPostgres: true}
	both := SettlementPolicy{StockPostgres: true, ParallelCommit: true, ParallelAbort: true}
	// Option bits alone cannot opt a generic provider into stock scheduling.
	untrusted := SettlementPolicy{ParallelCommit: true, ParallelAbort: true}
	firstErr, laterErr := errors.New("first enlisted"), errors.New("later enlisted")
	for _, tc := range []struct {
		name   string
		action SettlementAction
		wire   string
		on     SettlementPolicy
		off    SettlementPolicy
	}{
		{"Commit", settleCommit, "commit", commitOnly, abortOnly},
		{"Rollback", settleRollback, "rollback", abortOnly, commitOnly},
		{"Release", ReleaseMark, "release:stuntgres_sql_7", commitOnly, abortOnly},
		{"RollbackTo", RollbackToMark, "rollback:stuntgres_sql_7", abortOnly, commitOnly},
		{"AbortedRelease", ReleaseAbortedMark, "release:stuntgres_sql_7", abortOnly, commitOnly},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newScheduleTest(t)
			abort := tc.action == settleRollback || tc.action == RollbackToMark || tc.action == ReleaseAbortedMark
			first, generic, disabled, last := newSettlementGate(), newSettlementGate(), newSettlementGate(), newSettlementGate()
			var cleaned atomic.Int32
			hook := func(g *settlementGate, prior *settlementGate) scheduledCallback {
				return func(ctx context.Context, command string) error {
					if catalog.ExternalSQLContextCapability(ctx) != nil {
						t.Error("owner settlement retained a statement capability")
					}
					if command == tc.wire {
						if prior != nil && !prior.exited() {
							t.Errorf("%s dispatched before the preceding inline callback finished", command)
						}
						if ctx.Err() != nil || (ctx.Done() == nil) != abort {
							t.Errorf("%s received the wrong cancellation policy: %v", command, ctx.Err())
						}
						return g.call(t, h.stop, ctx)
					}
					if command != "rollback" || tc.action == settleCommit || tc.action == settleRollback {
						t.Errorf("unexpected callback %q", command)
						return nil
					}
					if !first.exited() || !last.exited() {
						t.Error("mark failure cleanup overlapped a mark command")
					}
					if ctx.Err() != nil {
						t.Errorf("cleanup context: %v", ctx.Err())
					}
					cleaned.Add(1)
					return nil
				}
			}
			var owner Transaction
			owner.Enlist(scheduleParticipant(tc.on, hook(first, nil)))
			owner.Enlist(scheduleParticipant(untrusted, hook(generic, nil)))
			owner.Enlist(scheduleParticipant(tc.off, hook(disabled, generic)))
			owner.Enlist(scheduleParticipant(tc.on, hook(last, disabled)))
			ctx := catalog.ExternalSQLExecutionContext(t.Context(), new(settlementTestCapability))
			if abort {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			}
			done := h.run(&owner, ctx, tc.action)
			scheduleReceive(t, h.stop, first.entered)
			scheduleReceive(t, h.stop, generic.entered)
			assertWaiting(t, disabled.entered, "disabled callback entered before generic callback finished")
			assertWaiting(t, last.entered, "later enabled callback bypassed the generic callback")
			generic.release <- nil
			scheduleReceive(t, h.stop, disabled.entered)
			assertWaiting(t, last.entered, "opposite option was treated as enabled")
			disabled.release <- nil
			scheduleReceive(t, h.stop, last.entered)
			last.release <- laterErr
			scheduleReceive(t, h.stop, last.left)
			assertWaiting(t, done, "owner returned before earliest worker finished")
			if cleaned.Load() != 0 {
				t.Fatal("cleanup ran before earliest worker finished")
			}
			first.release <- firstErr
			if err := scheduleReceive(t, h.stop, done); !errors.Is(err, firstErr) {
				t.Fatalf("settlement error = %v, want %v", err, firstErr)
			}
			wantPending := tc.action != settleCommit && tc.action != settleRollback
			var want int32
			if wantPending {
				want = 2 // Only the generic and disabled peers still need rollback.
				for _, i := range []int{0, 2, 3} {
					if p := owner.participants[i]; !p.lost || !p.Closed {
						t.Errorf("stock participant %d did not retain its loss", i)
					}
				}
			}
			if got := cleaned.Load(); got != want || owner.Pending() != wantPending {
				t.Fatalf("after failure: %d fallback rollbacks, want %d; pending = %v, want %v", got, want, owner.Pending(), wantPending)
			}
		})
	}

	for _, tc := range []struct {
		name   string
		action SettlementAction
	}{
		{"CommitStop", settleCommit},
		{"ReleaseStop", ReleaseMark},
		{"RollbackToStop", RollbackToMark},
		{"AbortedReleaseStop", ReleaseAbortedMark},
	} {
		t.Run(tc.name, func(t *testing.T) {
			action := tc.action
			h := newScheduleTest(t)
			worker, inline := newSettlementGate(), newSettlementGate()
			workerPolicy := commitOnly
			if action == RollbackToMark || action == ReleaseAbortedMark {
				workerPolicy = abortOnly
			}
			var workerCleaned atomic.Int32
			var cleaned []string // Only serial cleanup callbacks write this, after the join.
			hook := func(name string, gate *settlementGate) scheduledCallback {
				return func(ctx context.Context, command string) error {
					if command == "rollback" {
						if !worker.exited() || !inline.exited() {
							t.Error("fallback began before all started commands joined")
						}
						if name == "worker" && workerPolicy.ParallelAbort {
							workerCleaned.Add(1)
						} else {
							cleaned = append(cleaned, name)
						}
						return nil
					}
					if gate == nil {
						t.Errorf("dispatched %q on %s after an inline failure", command, name)
						return nil
					}
					return gate.call(t, h.stop, ctx)
				}
			}
			var owner Transaction
			workerPolicy.StockServerName = "worker"
			owner.Enlist(scheduleParticipant(workerPolicy, hook("worker", worker)))
			owner.Enlist(scheduleParticipant(stockDefault, hook("inline", inline)))
			owner.Enlist(scheduleParticipant(commitOnly, hook("unattempted", nil)))
			done := h.run(&owner, t.Context(), action)
			scheduleReceive(t, h.stop, worker.entered)
			scheduleReceive(t, h.stop, inline.entered)
			inline.release <- laterErr
			scheduleReceive(t, h.stop, inline.left)
			assertWaiting(t, done, "inline error returned before the worker finished")
			worker.release <- nil
			err := scheduleReceive(t, h.stop, done)
			want := []string{"worker", "unattempted"}
			wantWorkerCleanup := int32(0)
			if action == settleCommit {
				want = []string{"unattempted"}
			} else if workerPolicy.ParallelAbort {
				// Full rollback opts the worker in, but the inline
				// participants must still settle in enrollment order.
				wantWorkerCleanup = 1
				want = []string{"unattempted"}
			}
			wantPending := action != settleCommit
			if !errors.Is(err, laterErr) || !reflect.DeepEqual(cleaned, want) || workerCleaned.Load() != wantWorkerCleanup || owner.Pending() != wantPending {
				t.Fatalf("error = %v, inline cleanups = %v, worker cleanups = %d; want %v, %v, %d; pending = %v, want %v",
					err, cleaned, workerCleaned.Load(), laterErr, want, wantWorkerCleanup, owner.Pending(), wantPending)
			}
			if wantPending {
				for _, recovering := range []SettlementAction{RollbackToMark, ReleaseAbortedMark} {
					if err := owner.Savepoint(t.Context(), recovering, 7); err != nil {
						t.Fatal(err)
					}
				}
				for _, normal := range []SettlementAction{CreateMark, ReleaseMark} {
					assertStockLoss(t, owner.Savepoint(t.Context(), normal, 7), "worker")
				}
				assertStockLoss(t, owner.Commit(t.Context()), "worker")
				if !reflect.DeepEqual(cleaned, want) || workerCleaned.Load() != wantWorkerCleanup {
					t.Fatal("recovery or commit called a lost link")
				}
			}
		})
	}

	t.Run("LostLaterBlocksCommitBeforeDispatch", func(t *testing.T) {
		ctx := t.Context()
		var owner Transaction
		var calls []string
		owner.Enlist(scheduleParticipant(commitOnly, func(_ context.Context, command string) error {
			calls = append(calls, command)
			return nil
		}))
		lost := scheduleParticipant(SettlementPolicy{StockPostgres: true, StockServerName: "lost"}, func(_ context.Context, command string) error {
			calls = append(calls, command)
			return laterErr
		})
		owner.Enlist(lost)
		if err := lost.BeginStatement(ctx); !errors.Is(err, laterErr) {
			t.Fatalf("begin statement error = %v, want %v", err, laterErr)
		}
		if err := EndStatements(ctx, []*Participant{lost}, laterErr); err != laterErr {
			t.Fatalf("end statement error = %v, want original failure", err)
		}
		assertStockLoss(t, lost.CheckUsable(), "lost")
		assertStockLoss(t, owner.Commit(ctx), "lost")
		if want := []string{"begin"}; !reflect.DeepEqual(calls, want) {
			t.Fatalf("callbacks after preflight = %q, want %q", calls, want)
		}
		owner.Retire()
		if err := Rollback(ctx, owner.TakeCleanup()); err != nil {
			t.Fatal(err)
		}
		if want := []string{"begin", "rollback"}; !reflect.DeepEqual(calls, want) || owner.HasParticipants() || owner.Pending() {
			t.Fatalf("after disposal: calls = %q, want %q; pending = %v", calls, want, owner.Pending())
		}
	})

	t.Run("RollbackContinuesPastInlineError", func(t *testing.T) {
		h := newScheduleTest(t)
		worker := newSettlementGate()
		var owner Transaction
		owner.Enlist(scheduleParticipant(SettlementPolicy{}, func(context.Context, string) error { return firstErr }))
		owner.Enlist(scheduleParticipant(abortOnly, func(ctx context.Context, _ string) error { return worker.call(t, h.stop, ctx) }))
		done := h.run(&owner, t.Context(), settleRollback)
		scheduleReceive(t, h.stop, worker.entered)
		worker.release <- laterErr
		if err := scheduleReceive(t, h.stop, done); !errors.Is(err, firstErr) || owner.Pending() {
			t.Fatalf("error = %v, want %v; pending = %v", err, firstErr, owner.Pending())
		}
	})

	t.Run("CancelJoinsBeforeAbort", func(t *testing.T) {
		h := newScheduleTest(t)
		first, last, inline := newSettlementGate(), newSettlementGate(), newSettlementGate()
		var owner Transaction
		var cleaned bool // Written by the single unattempted participant.
		for _, g := range []*settlementGate{first, last} {
			owner.Enlist(scheduleParticipant(commitOnly, func(ctx context.Context, command string) error {
				if command != "commit" {
					t.Errorf("attempted commit was retried or compensated: %s", command)
					return nil
				}
				return g.call(t, h.stop, ctx)
			}))
		}
		owner.Enlist(scheduleParticipant(SettlementPolicy{}, func(ctx context.Context, command string) error {
			if command != "commit" {
				t.Errorf("inline commit was compensated: %s", command)
				return nil
			}
			return inline.call(t, h.stop, ctx)
		}))
		owner.Enlist(scheduleParticipant(stockDefault, func(ctx context.Context, command string) error {
			if command != "rollback" || ctx.Err() != nil || ctx.Done() != nil || !first.exited() || !last.exited() || !inline.exited() {
				t.Errorf("cleanup did not follow join with cancellation detached: %s, context error %v", command, ctx.Err())
			}
			cleaned = true
			return nil
		}))
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := h.run(&owner, ctx, settleCommit)
		contexts := []context.Context{
			scheduleReceive(t, h.stop, first.entered),
			scheduleReceive(t, h.stop, last.entered),
			scheduleReceive(t, h.stop, inline.entered),
		}
		cancel()
		for _, commandCtx := range contexts {
			if commandCtx.Err() != context.Canceled {
				t.Fatalf("commit did not receive cancellation: %v", commandCtx.Err())
			}
		}
		inline.release <- contexts[2].Err()
		last.release <- contexts[1].Err()
		scheduleReceive(t, h.stop, last.left)
		assertWaiting(t, done, "owner returned on cancel with a command still active")
		first.release <- contexts[0].Err()
		if err := scheduleReceive(t, h.stop, done); !errors.Is(err, context.Canceled) || !cleaned || owner.Pending() {
			t.Fatalf("error = %v, want context.Canceled; cleaned = %v, pending = %v", err, cleaned, owner.Pending())
		}
	})

	t.Run("SerialPaths", func(t *testing.T) {
		var calls []string
		var owner Transaction
		for i, policy := range []SettlementPolicy{stockDefault, {}, both} {
			tx := &fakeSavepointTx{fakeTx{log: &calls, name: []string{"a:", "b:", "c:"}[i]}}
			owner.Enlist(&Participant{Tx: tx, policy: policy, Capabilities: catalog.ForeignTransactionCapabilities{Savepoints: true}})
		}
		ctx := t.Context()
		if err := owner.Savepoint(ctx, CreateMark, 7); err != nil {
			t.Fatal(err)
		}
		if err := EndStatements(ctx, owner.participants, nil); err != nil {
			t.Fatal(err)
		}
		want := []string{"a:save:stuntgres_sql_7", "b:save:stuntgres_sql_7", "c:save:stuntgres_sql_7", "a:end-success", "b:end-success", "c:end-success"}
		if !reflect.DeepEqual(calls, want) {
			t.Fatalf("calls = %q, want %q", calls, want)
		}

		calls = nil
		owner = Transaction{}
		for i, policy := range []SettlementPolicy{stockDefault, {}, stockDefault} {
			tx := &fakeSavepointTx{fakeTx{log: &calls, name: []string{"a:", "b:", "c:"}[i]}}
			if i == 1 {
				tx.fail = "rollback:stuntgres_sql_7"
			}
			owner.Enlist(&Participant{Tx: tx, policy: policy, Capabilities: catalog.ForeignTransactionCapabilities{Savepoints: true}})
		}
		if err := owner.Savepoint(ctx, RollbackToMark, 7); err == nil {
			t.Fatal("generic mark failure was not returned")
		}
		want = []string{"a:rollback:stuntgres_sql_7", "b:rollback:stuntgres_sql_7", "a:rollback", "b:rollback", "c:rollback"}
		if !reflect.DeepEqual(calls, want) {
			t.Fatalf("calls = %q, want %q", calls, want)
		}
	})

	t.Run("MarkPreflightAndPrepareParticipation", func(t *testing.T) {
		var owner Transaction
		if got := owner.PrepareParticipation(); got != session.NoForeignParticipation {
			t.Fatalf("empty owner: %v", got)
		}
		first := scheduleParticipant(SettlementPolicy{}, func(context.Context, string) error {
			t.Error("callback ran before preflight finished")
			return nil
		})
		owner.Enlist(first)
		if got := owner.PrepareParticipation(); got != session.GenericForeignParticipation {
			t.Fatalf("generic owner: %v", got)
		}
		owner.Enlist(&Participant{policy: stockDefault})
		if got := owner.PrepareParticipation(); got != session.PostgresFDWParticipation {
			t.Fatalf("mixed owner with stock default options: %v", got)
		}
		if err := owner.Savepoint(t.Context(), ReleaseMark, 7); err == nil {
			t.Fatal("savepoint was released without support from all participants")
		}
	})

	t.Run("RetireAbortedKeepsStockLoss", func(t *testing.T) {
		ctx := t.Context()
		var owner Transaction
		var calls []string
		first := scheduleParticipant(SettlementPolicy{StockPostgres: true, StockServerName: "first"}, func(_ context.Context, command string) error {
			calls = append(calls, "first:"+command)
			return nil
		})
		generic := scheduleParticipant(SettlementPolicy{}, func(_ context.Context, command string) error {
			calls = append(calls, "generic:"+command)
			return nil
		})
		generic.Capabilities.Savepoints = false
		last := scheduleParticipant(stockDefault, func(_ context.Context, command string) error {
			calls = append(calls, "last:"+command)
			return nil
		})
		for _, p := range []*Participant{first, generic, last} {
			owner.Enlist(p)
		}
		if err := owner.Savepoint(ctx, RollbackToMark, 7); err == nil || len(calls) != 0 {
			t.Fatalf("preflight error = %v; callbacks = %q", err, calls)
		}
		owner.RetireAborted()
		cleanup := owner.TakeCleanup()
		if len(calls) != 0 || !reflect.DeepEqual(cleanup, []*Participant{first, generic, last}) ||
			!reflect.DeepEqual(owner.participants, []*Participant{first, last}) {
			t.Fatal("early retirement did not retain stock and queue the open links in enrollment order")
		}
		if err := Rollback(ctx, cleanup); err != nil {
			t.Fatal(err)
		}
		if err := owner.Savepoint(ctx, RollbackToMark, 7); err != nil {
			t.Fatal(err)
		}
		if owner.PrepareParticipation() != session.PostgresFDWParticipation || !owner.Pending() {
			t.Fatal("stock loss no longer counted as participation after drain")
		}
		assertStockLoss(t, owner.Commit(ctx), "first")
		owner.RetireAborted()
		if len(owner.TakeCleanup()) != 0 {
			t.Fatal("early retirement queued closed stock again")
		}
		if want := []string{"first:rollback", "generic:rollback", "last:rollback"}; !reflect.DeepEqual(calls, want) {
			t.Fatalf("after cleanup: calls = %q, want %q", calls, want)
		}
	})
}

func assertStockLoss(t *testing.T, err error, server string) {
	t.Helper()
	var diagnostic *sqlstate.Error
	if !errors.As(err, &diagnostic) || diagnostic.Code != "08000" ||
		diagnostic.Message != `connection to server "`+server+`" cannot be used due to abort cleanup failure` ||
		diagnostic.Detail != "" || diagnostic.Context != "" {
		t.Fatalf("error = %#v, want stock abort cleanup failure for %q", err, server)
	}
}

type settlementTestCapability struct{ catalog.ExternalSQLSession }

type scheduledCallback func(context.Context, string) error

func (f scheduledCallback) BeginStatement(ctx context.Context) error       { return f(ctx, "begin") }
func (f scheduledCallback) EndStatement(ctx context.Context, _ bool) error { return f(ctx, "end") }
func (f scheduledCallback) Commit(ctx context.Context) error               { return f(ctx, "commit") }
func (f scheduledCallback) Rollback(ctx context.Context) error             { return f(ctx, "rollback") }
func (f scheduledCallback) Savepoint(ctx context.Context, n string) error {
	return f(ctx, "save:"+n)
}
func (f scheduledCallback) RollbackTo(ctx context.Context, n string) error {
	return f(ctx, "rollback:"+n)
}
func (f scheduledCallback) Release(ctx context.Context, n string) error {
	return f(ctx, "release:"+n)
}

func scheduleParticipant(policy SettlementPolicy, f scheduledCallback) *Participant {
	return &Participant{Tx: f, policy: policy, Capabilities: catalog.ForeignTransactionCapabilities{Savepoints: true}}
}

type settlementGate struct {
	entered chan context.Context
	release chan error
	left    chan struct{}
	called  atomic.Bool
}

func newSettlementGate() *settlementGate {
	return &settlementGate{entered: make(chan context.Context, 1), release: make(chan error, 1), left: make(chan struct{})}
}

func (g *settlementGate) call(t *testing.T, stop, ctx context.Context) error {
	if !g.called.CompareAndSwap(false, true) {
		err := errors.New("test settlement callback invoked twice")
		t.Error(err)
		return err
	}
	defer close(g.left)
	g.entered <- ctx
	select {
	case err := <-g.release:
		return err
	case <-stop.Done():
		return stop.Err()
	}
}

func (g *settlementGate) exited() bool {
	select {
	case <-g.left:
		return true
	default:
		return false
	}
}

type scheduleTest struct {
	t      *testing.T
	stop   context.Context
	cancel context.CancelFunc
}

const scheduleDeadline = 3 * time.Second

func newScheduleTest(t *testing.T) scheduleTest {
	ctx, cancel := context.WithTimeout(t.Context(), scheduleDeadline)
	t.Cleanup(cancel)
	return scheduleTest{t, ctx, cancel}
}

func (h scheduleTest) run(owner *Transaction, ctx context.Context, action SettlementAction) <-chan error {
	result := make(chan error, 1)
	joined := make(chan struct{})
	h.t.Cleanup(func() {
		h.cancel() // Releases every gate even if a witness reports a fatal error.
		select {
		case <-joined:
		case <-time.After(scheduleDeadline):
			h.t.Error("settlement did not stop during cleanup")
		}
	})
	go func() {
		defer close(joined)
		switch action {
		case settleCommit:
			result <- owner.Commit(ctx)
		case settleRollback:
			result <- Rollback(ctx, owner.participants)
		default:
			result <- owner.Savepoint(ctx, action, 7)
		}
	}()
	return result
}

func scheduleReceive[T any](t *testing.T, ctx context.Context, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-ctx.Done():
		t.Fatalf("settlement barrier: %v", ctx.Err())
		var zero T
		return zero
	}
}

func assertWaiting[T any](t *testing.T, ch <-chan T, reason string) {
	t.Helper()
	select {
	case <-ch:
		t.Fatal(reason)
	default:
	}
}
