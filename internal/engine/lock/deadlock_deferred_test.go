package lock

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqlstate"
)

func deferredWait(t *testing.T, m *Manager, ctx context.Context, ticket *Ticket, ref Resource, policy Policy) *relationRequest {
	t.Helper()
	r, err := m.StartAcquire(ctx, ticket, ref, AccessExclusive, policy)
	if err != nil || r == nil {
		t.Fatalf("blocked acquisition: request=%v, error=%v", r, err)
	}
	return r
}

// Deliver the same wake transition as the scheduler at a chosen instant. Hour-
// long deadlines keep the real timer out of these deterministic transitions.
func advanceDeferredWait(m *Manager, r *relationRequest, at time.Time) {
	var notify *relationRequest
	m.mu.Lock()
	m.wakeWait(r, at, &notify)
	m.mu.Unlock()
	notifyRequests(notify)
}

func TestRelationDeadlockDeferredMember(t *testing.T) {
	f := newLockFixture(t)
	a, b, outsider := f.tx(), f.tx(), f.tx()
	x, y, z := f.relation(), f.relation(), f.relation()
	f.request(a, x, AccessExclusive)
	f.request(b, y, AccessExclusive)
	f.request(outsider, z, AccessExclusive)
	ctx := context.Background()
	policy := Policy{DeadlockDelay: time.Hour}
	first := deferredWait(t, f.m, ctx, a, y, policy)
	closer := deferredWait(t, f.m, ctx, b, x, policy)
	// Same ticket as the first wait, but this request is not a cycle edge.
	sibling := deferredWait(t, f.m, ctx, a, z, policy)
	if first.Terminal() || closer.Terminal() || sibling.Terminal() {
		t.Fatal("an enqueue selected a deadlock victim")
	}
	advanceDeferredWait(f.m, sibling, sibling.deadlockAt)
	advanceDeferredWait(f.m, first, first.deadlockAt.Add(-time.Nanosecond))
	if first.Terminal() || closer.Terminal() || sibling.Terminal() {
		t.Fatal("a nonmember check or a check before the deadline aborted a wait")
	}
	advanceDeferredWait(f.m, first, first.deadlockAt)
	var d *sqlstate.Error
	if err := f.result(first); !errors.As(err, &d) || d.Code != "40P01" || d.Detail == "" {
		t.Fatalf("checking wait did not report its cycle: %v", err)
	}
	if closer.Terminal() || sibling.Terminal() || !first.Released() {
		t.Fatal("the checking member was not the sole retired request")
	}
	f.m.End(a)
	if err := f.result(closer); err != nil {
		t.Fatal("survivor did not acquire after victim cleanup:", err)
	}
	if err := f.result(sibling); !errors.Is(err, ErrOwnerEnded) {
		t.Fatal("nonmember did not retain owner-end outcome:", err)
	}
	f.m.End(b)
	f.m.End(outsider)
	f.empty()
}

func TestRelationDeadlockDeferredOneShot(t *testing.T) {
	f := newLockFixture(t)
	a, b := f.tx(), f.tx()
	x, y := f.relation(), f.relation()
	f.request(a, x, AccessExclusive)
	f.request(b, y, AccessExclusive)
	ctx := context.Background()
	policy := Policy{DeadlockDelay: time.Hour, Timeout: 2 * time.Hour}
	first := deferredWait(t, f.m, ctx, a, y, policy)
	at, timer := first.deadlockAt, first.timer
	advanceDeferredWait(f.m, first, at)
	if first.Terminal() || !first.deadlockAt.IsZero() || first.timer != timer || timer == nil {
		t.Fatal("an acyclic check failed, repeated, or replaced the request timer")
	}
	closer := deferredWait(t, f.m, ctx, b, x, policy)
	advanceDeferredWait(f.m, first, at.Add(time.Minute))
	if first.Terminal() || closer.Terminal() {
		t.Fatal("an acyclic request checked twice and aborted a new cycle")
	}
	advanceDeferredWait(f.m, first, first.deadline)
	var d *sqlstate.Error
	if err := f.result(first); !errors.As(err, &d) || d.Code != "55P03" || !first.Released() {
		t.Fatalf("original lock deadline did not retire the request after its check: %v", err)
	}
	f.m.End(a)
	if err := f.result(closer); err != nil {
		t.Fatal("waiter did not acquire after timeout cleanup:", err)
	}
	f.m.End(b)
	f.empty()
}

func TestRelationDeadlockDeferredTimerHandoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newLockFixture(t)
		holder, waiter := f.tx(), f.tx()
		x := f.relation()
		f.request(holder, x, AccessExclusive)
		pending := deferredWait(t, f.m, context.Background(), waiter, x, Policy{
			DeadlockDelay: time.Second,
			Timeout:       2 * time.Second,
		})
		f.m.mu.Lock()
		checkAt, deadline, timer := pending.deadlockAt, pending.deadline, pending.timer
		f.m.mu.Unlock()
		if !checkAt.After(time.Now()) || !deadline.After(checkAt) || timer == nil {
			t.Fatal("blocked request did not schedule a check before its lock deadline")
		}

		// Advance only the virtual clock: both wakes must come from the request's timer.
		time.Sleep(time.Until(checkAt))
		synctest.Wait()
		f.m.mu.Lock()
		pendingAfterCheck := !pending.terminal && pending.deadlockAt.IsZero()
		f.m.mu.Unlock()
		if !pendingAfterCheck {
			t.Fatal("the timer did not consume the acyclic check and leave the request pending")
		}
		if pending.timer != timer || !pending.deadline.Equal(deadline) {
			t.Fatal("the check changed the request's timer or original lock deadline")
		}

		time.Sleep(time.Until(deadline.Add(-time.Nanosecond)))
		synctest.Wait()
		if pending.Terminal() {
			t.Fatal("the request ended before its original lock deadline")
		}
		time.Sleep(time.Until(deadline))
		synctest.Wait()
		select {
		case <-pending.Done():
			var d *sqlstate.Error
			if err := pending.Err(); !errors.As(err, &d) || d.Code != "55P03" {
				t.Fatalf("original lock deadline returned %v, want 55P03", err)
			}
		default:
			t.Fatal("the timer did not end the wait at its original lock deadline")
		}
		if !f.m.Holds(holder, x, AccessExclusive) || f.m.Holds(waiter, x, AccessExclusive) {
			t.Fatal("the lock timeout changed ownership of the blocked relation")
		}
		f.m.End(waiter)
		f.m.End(holder)
		f.empty()
	})
}

func TestRelationDeadlockDeferredTimerRetirement(t *testing.T) {
	for _, how := range []string{"grant", "cancel", "timeout", "end", "fence"} {
		t.Run(how, func(t *testing.T) {
			f := newLockFixture(t)
			a, b := f.tx(), f.tx()
			x := f.relation()
			f.request(a, x, AccessExclusive)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			pending := deferredWait(t, f.m, ctx, b, x, Policy{DeadlockDelay: 2 * time.Hour, Timeout: time.Hour})
			at := pending.deadlockAt
			var want error
			switch how {
			case "grant":
				f.m.End(a)
			case "cancel":
				cancel()
				want = context.Canceled
			case "timeout":
				advanceDeferredWait(f.m, pending, pending.deadline)
				var d *sqlstate.Error
				if err := f.result(pending); !errors.As(err, &d) || d.Code != "55P03" {
					t.Fatalf("earlier lock deadline: %v", err)
				}
				want = d
			case "end":
				f.m.End(b)
				want = ErrOwnerEnded
			case "fence":
				f.m.Fence(f.domain, f.epoch+1)
				want = ids.ErrCatalogReplaced
			}
			got := f.result(pending)
			if !errors.Is(got, want) || !pending.Released() {
				t.Fatalf("terminal request: error=%v (want %v), released=%v", got, want, pending.Released())
			}
			advanceDeferredWait(f.m, pending, at)
			f.m.End(a)
			if got != pending.Err() || f.m.Holds(b, x, AccessExclusive) != (how == "grant") {
				t.Fatal("a retired timer changed the outcome or granted a failed request")
			}
			f.m.End(b)
			f.empty()
		})
	}
}

func TestRelationDeadlockDeferredFastPaths(t *testing.T) {
	f := newLockFixture(t)
	a, b := f.tx(), f.tx()
	x := f.relation()
	f.request(a, x, AccessExclusive)
	ctx := context.Background()
	policy := Policy{DeadlockDelay: time.Hour}
	if got := testing.AllocsPerRun(100, func() {
		r, err := f.m.StartAcquire(ctx, a, x, AccessExclusive, policy)
		if r != nil || err != nil {
			t.Fatalf("reentry returned a wait: %v, %v", r, err)
		}
	}); got != 0 {
		t.Errorf("immediate reentry allocated %g objects", got)
	}
	policy.NoWait = true // Both NOWAIT and try-lock/SKIP LOCKED use this manager path.
	if got := testing.AllocsPerRun(100, func() {
		r, err := f.m.StartAcquire(ctx, b, x, AccessExclusive, policy)
		if r != nil || !errors.Is(err, ErrUnavailable) {
			t.Fatalf("nonblocking acquisition returned %v, %v", r, err)
		}
	}); got != 0 {
		t.Errorf("nonblocking conflict allocated %g objects", got)
	}
}
