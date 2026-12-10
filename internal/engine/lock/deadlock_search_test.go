package lock

import (
	"context"
	"testing"
	"time"
)

// Test-only reachability closure is deliberately independent of detector DFS
// and constraint sorting. It enumerates every queue order, not detector choices.
type deadlockModelWait struct {
	owner     int
	exclusive bool
}
type deadlockModelQueue struct {
	holders []deadlockModelWait
	waits   []deadlockModelWait
}

func deadlockModelAcyclic(queues []deadlockModelQueue, n int) bool {
	edges := make([][]bool, n)
	for i := range edges {
		edges[i] = make([]bool, n)
	}
	for _, q := range queues {
		for i, w := range q.waits {
			for _, h := range q.holders {
				if w.owner != h.owner && (w.exclusive || h.exclusive) {
					edges[w.owner][h.owner] = true
				}
			}
			for _, before := range q.waits[:i] {
				if w.owner != before.owner && (w.exclusive || before.exclusive) {
					edges[w.owner][before.owner] = true
				}
			}
		}
	}
	for k := range n {
		for i := range n {
			for j := range n {
				edges[i][j] = edges[i][j] || edges[i][k] && edges[k][j]
			}
		}
	}
	for i := range n {
		if edges[i][i] {
			return false
		}
	}
	return true
}
func deadlockModelResolvable(queues []deadlockModelQueue, n int) bool {
	var visit func(int) bool
	visit = func(index int) bool {
		if index == len(queues) {
			return deadlockModelAcyclic(queues, n)
		}
		waits := queues[index].waits
		var permute func(int) bool
		permute = func(i int) bool {
			if i == len(waits) {
				return visit(index + 1)
			}
			for j := i; j < len(waits); j++ {
				waits[i], waits[j] = waits[j], waits[i]
				found := permute(i + 1)
				waits[i], waits[j] = waits[j], waits[i]
				if found {
					return true
				}
			}
			return false
		}
		return permute(0)
	}
	return visit(0)
}

// Build a pending snapshot with multiple private waits for one owner. A timed
// enqueue must repair both soft cycles without waiting for or aborting members
// of the disjoint hard cycle.
func TestRelationDeadlockSoftGlobalSearch(t *testing.T) {
	model := []deadlockModelQueue{
		{holders: []deadlockModelWait{{0, false}}, waits: []deadlockModelWait{{1, true}, {2, false}}},
		{holders: []deadlockModelWait{{2, false}}, waits: []deadlockModelWait{{3, true}, {0, false}}},
		{holders: []deadlockModelWait{{0, true}}, waits: []deadlockModelWait{{2, true}}},
	}
	if deadlockModelAcyclic(model, 4) || !deadlockModelResolvable(model, 4) {
		t.Fatal("independent model must be cyclic but resolvable")
	}
	// Reversing only C before B on x leaves C->A->D->C on y/z.
	model[0].waits[0], model[0].waits[1] = model[0].waits[1], model[0].waits[0]
	if deadlockModelAcyclic(model, 4) {
		t.Fatal("first reversal must leave another cycle")
	}
	model[0].waits[0], model[0].waits[1] = model[0].waits[1], model[0].waits[0]
	f := newLockFixture(t)
	tickets := make([]*Ticket, 4)
	for i := range tickets {
		tickets[i] = f.tx()
	}
	resources := []Resource{f.relation(), f.relation(), f.relation()}
	f.request(tickets[0], resources[0], AccessShare)
	f.request(tickets[2], resources[1], AccessShare)
	f.request(tickets[0], resources[2], AccessExclusive)
	ctx, cancel := context.WithTimeout(context.Background(), lockLiveness)
	t.Cleanup(cancel)
	u, v := f.tx(), f.tx()
	x, y := f.relation(), f.relation()
	f.request(u, x, AccessExclusive)
	f.request(v, y, AccessExclusive)
	policy := Policy{DeadlockDelay: time.Hour}
	hardA := deferredWait(t, f.m, ctx, u, y, policy)
	hardB := deferredWait(t, f.m, ctx, v, x, policy)
	var requests []*relationRequest
	f.m.mu.Lock()
	enqueue := func(owner, resource int, mode Mode) {
		entry := f.m.entries[resources[resource]]
		r := &relationRequest{ticket: tickets[owner], provenance: tickets[owner].Ref(), ctx: ctx, mode: mode, done: make(chan struct{}), ref: resources[resource], entry: entry}
		entry.pending = append(entry.pending, r)
		tickets[owner].resources[resources[resource]] = struct{}{}
		requests = append(requests, r)
	}
	enqueue(1, 0, AccessExclusive)
	enqueue(3, 1, AccessExclusive)
	enqueue(0, 1, AccessShare)
	enqueue(2, 2, AccessExclusive)
	f.m.mu.Unlock()
	closing, err := f.m.StartAcquire(ctx, tickets[2], resources[0], AccessShare, policy)
	if err != nil {
		t.Fatal(err)
	}
	requests = append(requests, closing)
	if hardA.Terminal() || hardB.Terminal() {
		t.Fatal("repair of a soft cycle aborted a member of the disjoint cycle")
	}
	actual := make([]deadlockModelQueue, 3)
	f.m.mu.Lock()
	for i, resource := range resources {
		entry := f.m.entries[resource]
		for ticket, mode := range entry.holders {
			for owner, candidate := range tickets {
				if ticket == candidate {
					actual[i].holders = append(actual[i].holders, deadlockModelWait{owner, mode.Mode&AccessExclusive != 0})
				}
			}
		}
		for _, r := range entry.pending {
			for owner, candidate := range tickets {
				if r.ticket == candidate {
					actual[i].waits = append(actual[i].waits, deadlockModelWait{owner, r.mode&AccessExclusive != 0})
				}
			}
		}
	}
	for _, r := range requests {
		if r != nil && r.terminal && r.Err() != nil {
			t.Errorf("avoidable victim: %v", r.Err())
		}
	}
	f.m.mu.Unlock()
	if !deadlockModelAcyclic(actual, 4) {
		t.Fatal("accepted queue arrangement still has a cycle")
	}
	for _, ticket := range tickets {
		f.m.End(ticket)
	}
	for _, r := range requests {
		if r != nil {
			select {
			case <-r.Done():
			case <-time.After(lockLiveness):
				t.Fatal("ended request not notified")
			}
		}
	}
	f.m.End(u)
	f.m.End(v)
	f.empty()
}

func TestRelationDeadlockSoftSiblingCycle(t *testing.T) {
	f := newLockFixture(t)
	a, b, c, u := f.tx(), f.tx(), f.tx(), f.tx()
	x, y, z, w := f.relation(), f.relation(), f.relation(), f.relation()
	f.request(a, x, AccessShare)
	f.request(c, y, AccessExclusive)
	f.request(c, z, AccessExclusive)
	f.request(u, w, AccessExclusive)
	ctx := context.Background()
	policy := Policy{DeadlockDelay: time.Hour}
	// C's initial wait belongs to the hard cycle C -> U -> C. None of
	// those holder dependencies can be changed by reordering the x queue.
	hardC := deferredWait(t, f.m, ctx, c, w, policy)
	hardU := deferredWait(t, f.m, ctx, u, z, policy)
	pendingA := deferredWait(t, f.m, ctx, a, y, policy)
	pendingB := deferredWait(t, f.m, ctx, b, x, policy)
	// A second C wait closes the soft C -> B -> A -> C cycle. Moving
	// it ahead of B lets it acquire x without affecting C's harder wait.
	repaired, err := f.m.StartAcquire(ctx, c, x, AccessShare, policy)
	if err != nil || repaired == nil || !repaired.Terminal() || repaired.Err() != nil ||
		!f.m.Holds(c, x, AccessShare) || pendingA.Terminal() || pendingB.Terminal() {
		t.Fatal("the sibling's hard cycle vetoed the checking wait's soft repair")
	}
	if hardC.Terminal() || hardU.Terminal() {
		t.Fatal("repair selected a victim in the unchanged hard cycle")
	}
	f.m.End(u)
	if err := f.result(hardC); err != nil {
		t.Fatal("hard wait did not acquire after its blocker ended:", err)
	}
	f.m.End(c)
	if err := f.result(pendingA); err != nil {
		t.Fatal("A did not acquire after C ended:", err)
	}
	f.m.End(a)
	if err := f.result(pendingB); err != nil {
		t.Fatal("B did not follow the original holder:", err)
	}
	f.m.End(b)
	f.empty()
}

func TestRelationDeadlockSoftRepairBeyondHardEndpoint(t *testing.T) {
	f := newLockFixture(t)
	a, b, c, d := f.tx(), f.tx(), f.tx(), f.tx()
	x, y, z := f.relation(), f.relation(), f.relation()
	f.request(a, x, AccessShare)
	f.request(a, z, Share)
	f.request(c, y, AccessExclusive)
	ctx := context.Background()
	policy := Policy{DeadlockDelay: time.Hour}
	pendingA := deferredWait(t, f.m, ctx, a, y, policy)
	pendingB := deferredWait(t, f.m, ctx, b, x, policy)
	queue := func(ticket *Ticket, ref Resource, mode Mode) *relationRequest {
		t.Helper()
		r, err := f.m.StartAcquire(ctx, ticket, ref, mode, policy)
		if err != nil || r == nil {
			t.Fatalf("queued acquisition returned %v, %v", r, err)
		}
		return r
	}
	pendingD := queue(d, z, ShareRowExclusive)
	pendingC := queue(c, z, RowExclusive)
	// C(z) has both a hard edge to A and a soft edge to D, in that order.
	// Moving C(x) before B fixes its own cycle. The hard C(z)->A->C(z)
	// must not conceal the independently repairable C(z)->D->A->C(z).
	repair := queue(c, x, AccessShare)
	if !repair.Terminal() || repair.Err() != nil || pendingA.Terminal() || pendingC.Terminal() || pendingD.Terminal() {
		t.Fatal("repair did not grant only the compatible checking wait")
	}
	f.m.End(a)
	if !f.m.Holds(c, z, RowExclusive) || pendingD.Terminal() {
		t.Fatal("hard cycle masked repair of the second soft cycle")
	}
	f.m.End(c)
	if err := f.result(pendingB); err != nil {
		t.Fatal(err)
	}
	if err := f.result(pendingD); err != nil {
		t.Fatal(err)
	}
	f.m.End(b)
	f.m.End(d)
	f.empty()
}

func TestRelationDeadlockSoftRepairIgnoresCyclePastArticulation(t *testing.T) {
	testRelationDeadlockSoftRepairWithOldCycle(t, false, 0)
}

func TestRelationDeadlockSoftRepairSurvivesOlderEndpointCycle(t *testing.T) {
	testRelationDeadlockSoftRepairWithOldCycle(t, true, 0)
}

func TestRelationDeadlockSoftRepairBoundsOlderEndpointSearch(t *testing.T) {
	testRelationDeadlockSoftRepairWithOldCycle(t, false, 13)
}

func testRelationDeadlockSoftRepairWithOldCycle(t *testing.T, attached bool, hardPeers int) {
	t.Helper()
	f := newLockFixture(t)
	a, b, c, u, p, e := f.tx(), f.tx(), f.tx(), f.tx(), f.tx(), f.tx()
	older := u
	if attached {
		older = c
	}
	x, y, z, w := f.relation(), f.relation(), f.relation(), f.relation()
	up, pe, eu, shared := f.relation(), f.relation(), f.relation(), f.relation()
	f.request(a, x, AccessShare)
	f.request(c, y, AccessExclusive)
	f.request(c, z, AccessExclusive)
	f.request(u, w, AccessExclusive)
	f.request(p, up, AccessExclusive)
	f.request(e, pe, AccessExclusive)
	f.request(older, eu, AccessExclusive)
	f.request(e, shared, AccessShare)
	ctx := context.Background()
	policy := Policy{DeadlockDelay: time.Hour}
	deferredWait(t, f.m, ctx, c, w, policy)
	deferredWait(t, f.m, ctx, u, z, policy)
	deferredWait(t, f.m, ctx, older, up, policy)
	deferredWait(t, f.m, ctx, p, pe, policy)
	deferredWait(t, f.m, ctx, e, eu, policy)
	oldHead := deferredWait(t, f.m, ctx, p, shared, policy)
	oldWait, err := f.m.StartAcquire(ctx, older, shared, AccessShare, policy)
	if err != nil || oldWait == nil || oldWait.Terminal() {
		t.Fatal("expected the older soft wait to remain behind P's request:", err)
	}
	deferredWait(t, f.m, ctx, a, y, policy)
	deferredWait(t, f.m, ctx, b, x, policy)
	owners := []*Ticket{a, b, c, u, p, e}
	var upgrades []*relationRequest
	if hardPeers > 0 {
		// All upgrade waiters hold a share lock on the same relation. Their
		// hard edges give C many return paths, but no path through the older
		// soft edge can return to C without repeating the articulation U.
		clique := f.relation()
		holders := []*Ticket{c}
		for range hardPeers {
			holders = append(holders, f.tx())
		}
		owners = append(owners, holders[1:]...)
		for _, holder := range holders {
			f.request(holder, clique, AccessShare)
		}
		for _, holder := range holders {
			upgrades = append(upgrades, deferredWait(t, f.m, ctx, holder, clique, policy))
		}
	}
	// If the old cycle attaches through U, visiting its soft edge requires
	// repeating U to return to the x reversal endpoint. If it attaches at C
	// itself, it shares the endpoint, but no ordering can repair it.
	repair, err := f.m.StartAcquire(ctx, c, x, AccessShare, policy)
	if err != nil || repair == nil || !repair.Terminal() || repair.Err() != nil ||
		!f.m.Holds(c, x, AccessShare) || oldHead.Terminal() || oldWait.Terminal() {
		t.Fatal("an unrelated old cycle vetoed the independent compatible grant")
	}
	for _, upgrade := range upgrades {
		if upgrade.Terminal() {
			t.Fatal("repair completed a wait in the unrelated hard cycle")
		}
	}
	for _, owner := range owners {
		f.m.End(owner)
	}
	f.empty()
}
