package lock

import (
	"context"
	"errors"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqlstate"
	"testing"
	"time"
)

func TestRelationDeadlockGraphFeeder(t *testing.T) {
	f := newLockFixture(t)
	tickets := []*Ticket{f.tx(), f.tx(), f.tx()}
	x := f.relation()
	y := f.relation()
	f.request(tickets[0], x, AccessExclusive)
	f.request(tickets[1], y, AccessExclusive)
	ctx := context.Background()
	policy := Policy{DeadlockDelay: time.Hour}
	pending := []*relationRequest{
		deferredWait(t, f.m, ctx, tickets[0], y, policy),
		deferredWait(t, f.m, ctx, tickets[1], x, policy),
	}
	feeder := deferredWait(t, f.m, ctx, tickets[2], x, policy)
	advanceDeferredWait(f.m, feeder, feeder.deadlockAt)
	if pending[0].Terminal() || pending[1].Terminal() || feeder.Terminal() {
		t.Fatal("a request reaching someone else's cycle selected a victim")
	}
	const victim = 1
	advanceDeferredWait(f.m, pending[victim], pending[victim].deadlockAt)
	var d *sqlstate.Error
	if err := f.result(pending[victim]); !errors.As(err, &d) || d.Code != "40P01" {
		t.Fatal("cycle member's own check did not diagnose the cycle:", err)
	}
	f.m.End(tickets[victim])
	if err := f.result(pending[1-victim]); err != nil {
		t.Fatal(err)
	}
	f.m.End(tickets[1-victim])
	if err := f.result(feeder); err != nil {
		t.Fatal(err)
	}
	f.m.End(tickets[2])
	f.empty()
}

func TestRelationDeadlockLifecycleFirstTerminal(t *testing.T) {
	f := newLockFixture(t)
	at, bt := f.tx(), f.tx()
	x := f.relation()
	y := f.relation()
	f.request(at, x, AccessExclusive)
	f.request(bt, y, AccessExclusive)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	one, err := f.m.StartAcquire(ctx, at, y, AccessExclusive, Policy{Timeout: time.Minute})
	if err != nil || one == nil {
		t.Fatal(err)
	}
	two := f.request(bt, x, AccessExclusive)
	f.m.mu.Lock()
	victim := two
	survivor := one
	victimTicket := bt
	if one.terminal {
		victim = one
		survivor = two
		victimTicket = at
	}
	f.m.mu.Unlock()
	original := f.result(victim)
	var d *sqlstate.Error
	if !errors.As(original, &d) || d.Code != "40P01" {
		t.Fatal(original)
	}
	// Explicitly trigger cancellation/end/epoch retirement after the first
	// terminal result. None may replace the error or double-close notification.
	cancel()
	f.m.End(victimTicket)
	f.m.Fence(f.domain, at.Ref().Epoch()+1)
	if again := f.result(victim); again != original {
		t.Fatalf("first terminal error replaced: %v -> %v", original, again)
	}
	select {
	case <-survivor.Done():
	case <-time.After(lockLiveness):
		t.Fatal("survivor terminal cleanup missing")
	}
	f.empty()
	copied := *at
	if _, err := f.m.StartAcquire(context.Background(), &copied, x, AccessShare, Policy{}); !errors.Is(err, ids.ErrCatalogReplaced) {
		t.Fatal("retired copied ticket accepted", err)
	}
}

func TestRelationDeadlockGraphAllHolders(t *testing.T) {
	f := newLockFixture(t)
	at, bt, ct := f.tx(), f.tx(), f.tx()
	x := f.relation()
	y := f.relation()
	f.request(at, x, AccessShare)
	f.request(bt, x, AccessShare)
	f.request(ct, y, AccessExclusive)
	cr := f.request(ct, x, AccessExclusive)
	ar := f.request(at, y, AccessExclusive)
	f.m.mu.Lock()
	av, cv := ar.terminal, cr.terminal
	f.m.mu.Unlock()
	if av == cv {
		t.Fatal("exactly one A/C cycle member must fail")
	}
	victim, survivor := ar, cr
	victimTicket, survivorTicket := at, ct
	if cv {
		victim, survivor = cr, ar
		victimTicket, survivorTicket = ct, at
	}
	var d *sqlstate.Error
	if err := f.result(victim); !errors.As(err, &d) || d.Code != "40P01" {
		t.Fatal(err)
	}
	f.m.End(victimTicket)
	f.m.End(bt)
	if err := f.result(survivor); err != nil {
		t.Fatal(err)
	}
	f.m.End(survivorTicket)
	f.empty()
}
