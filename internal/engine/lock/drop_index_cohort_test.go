package lock

import (
	"slices"
	"testing"
)

func TestConcurrentDropRelationHolders(t *testing.T) {
	f := newLockFixture(t)
	heap, index := f.relation(), f.relation()
	drop, reader, writer, late, queued := f.tx(), f.tx(), f.tx(), f.tx(), f.tx()
	grant := func(owner *Ticket, resource Resource, mode Mode) {
		t.Helper()
		if request := f.request(owner, resource, mode); request != nil {
			t.Fatalf("mode %v queued instead of acquiring immediately", mode)
		}
	}
	grant(drop, heap, ShareUpdateExclusive)
	grant(drop, index, ShareUpdateExclusive)
	grant(reader, heap, AccessShare)
	grant(writer, heap, RowExclusive)

	first, err := f.m.RelationHolders(drop, heap.ObjectRef, AccessExclusive)
	if err != nil || len(first) != 2 || !slices.Contains(first, reader) || !slices.Contains(first, writer) {
		t.Fatalf("first heap cohort = %v, %v", first, err)
	}
	grant(late, heap, RowExclusive)
	if request := f.request(queued, heap, AccessExclusive); request == nil {
		t.Fatal("competing exclusive acquisition was not queued")
	}
	wait := f.request(drop, CompletionOf(reader), TransactionCompletion)
	if wait == nil {
		t.Fatal("drop did not wait for the reader's transaction")
	}
	f.m.Restore(reader, nil)
	if wait.Terminal() {
		t.Fatal("relation grant retirement completed the transaction wait")
	}
	f.m.End(reader)
	if err := f.result(wait); err != nil {
		t.Fatal(err)
	}
	f.m.End(writer)

	second, err := f.m.RelationHolders(drop, heap.ObjectRef, AccessExclusive)
	if err != nil || len(second) != 1 || second[0] != late || slices.Contains(first, late) {
		t.Fatalf("second heap cohort = %v, %v; first = %v", second, err, first)
	}
	locks := f.m.Inspect().Resources
	heapLocks, indexLocks := locks[heap], locks[index]
	if heapLocks.Holders[drop].Mode != ShareUpdateExclusive || indexLocks.Holders[drop].Mode != ShareUpdateExclusive || len(heapLocks.Pending) != 1 || heapLocks.Pending[0].Ticket != queued {
		t.Fatal("the cohort changed SUE grants or enqueued a heap lock")
	}
}

func TestConcurrentDropPhaseLocks(t *testing.T) {
	f := newLockFixture(t)
	heap, index := f.relation(), f.relation()
	drop := f.advisoryParticipant()
	sessionKey := Resource{Kind: AdvisoryBigintResource, Database: f.domain, Low: 1}
	transactionKey := Resource{Kind: AdvisoryBigintResource, Database: f.domain, Low: 2}
	f.advisoryGrant(drop, sessionKey, AdvisoryExclusive)
	sessionHold := f.advisoryHold(drop, sessionKey)
	grant := func(owner *Ticket, resource Resource, mode Mode) {
		t.Helper()
		if r := f.request(owner, resource, mode); r != nil {
			t.Fatalf("mode %v queued instead of acquiring immediately", mode)
		}
	}
	grant(drop.tx, heap, ShareUpdateExclusive)
	grant(drop.tx, index, ShareUpdateExclusive)
	grant(drop.tx, index, AccessShare)
	grant(drop.tx, transactionKey, AdvisoryExclusive)

	f.m.Restore(drop.tx, Checkpoint{
		heap:  {Mode: ShareUpdateExclusive},
		index: {Mode: ShareUpdateExclusive},
	})
	state := f.m.Inspect()
	if state.Owners[drop.tx.Ref()] != drop.tx || len(state.Journals[drop.tx]) != 2 {
		t.Fatal("phase cleanup changed the owner or did not retain exactly two transaction grants")
	}
	assertMode := func(resource Resource, want Mode) {
		t.Helper()
		var got Mode
		if entry := f.m.Inspect().Resources[resource]; entry != nil {
			got = entry.Holders[drop.tx].Mode
		}
		if got != want {
			t.Fatalf("resource %v mode = %v, want %v", resource, got, want)
		}
	}
	assertMode(heap, ShareUpdateExclusive)
	assertMode(index, ShareUpdateExclusive)
	assertMode(transactionKey, 0)
	if got := f.advisoryHold(drop, sessionKey); got != sessionHold {
		t.Fatalf("phase cleanup changed session advisory grant: %v, want %v", got, sessionHold)
	}

	var scoped RelationContribution
	scopedRelationGrant(t, f.m, drop.tx, index, AccessShare, &scoped)
	reader := f.tx()
	grant(reader, index, AccessShare)
	upgrade := f.request(drop.tx, index, AccessExclusive)
	if upgrade == nil {
		t.Fatal("index AX did not wait for the reader")
	}
	if err := f.m.ReleaseConcurrentDropIndexSUE(drop.tx, index.ObjectRef); err == nil {
		t.Fatal("phase SUE retired while index AX was still pending")
	}
	assertMode(index, ShareUpdateExclusive|AccessShare)
	f.m.End(reader)
	if err := f.result(upgrade); err != nil {
		t.Fatal(err)
	}
	if err := f.m.ReleaseConcurrentDropIndexSUE(drop.tx, index.ObjectRef); err != nil {
		t.Fatal(err)
	}
	assertMode(heap, ShareUpdateExclusive)
	assertMode(index, AccessExclusive|AccessShare)
	f.m.ReleaseRelation(&scoped)
	assertMode(index, AccessExclusive)
}
