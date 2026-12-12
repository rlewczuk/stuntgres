package lock

import (
	"context"
	"errors"
	"testing"
)

func TestRelationContributionBrinSelfConflict(t *testing.T) {
	for _, ordinary := range []string{"none", "before", "during"} {
		t.Run(ordinary, func(t *testing.T) {
			f := newLockFixture(t)
			owner, peer := f.tx(), f.tx()
			resource := f.relation()
			if ordinary == "before" {
				if r := f.request(owner, resource, ShareUpdateExclusive); r != nil {
					t.Fatal("ordinary setup queued")
				}
			}
			var outer, inner RelationContribution
			scopedRelationGrant(t, f.m, owner, resource, ShareUpdateExclusive, &outer)
			scopedRelationGrant(t, f.m, owner, resource, ShareUpdateExclusive, &inner)
			waiter := f.request(peer, resource, ShareUpdateExclusive)
			if waiter == nil {
				t.Fatal("BRIN mode failed self-conflict")
			}
			if ordinary == "during" {
				if r := f.request(owner, resource, ShareUpdateExclusive); r != nil {
					t.Fatal("ordinary reentry queued")
				}
			}
			f.m.ReleaseRelation(&outer)
			f.m.ReleaseRelation(&outer)
			select {
			case <-waiter.Done():
				t.Fatal("inner lost")
			default:
			}
			f.m.ReleaseRelation(&inner)
			if ordinary != "none" {
				select {
				case <-waiter.Done():
					t.Fatal("ordinary lost")
				default:
				}
				f.m.End(owner)
			}
			if err := f.result(waiter); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRelationContributionBrinQueueGeneration(t *testing.T) {
	f := newLockFixture(t)
	owner, blocker, peer := f.tx(), f.tx(), f.tx()
	resource := f.relation()
	if r := f.request(blocker, resource, ShareUpdateExclusive); r != nil {
		t.Fatal("blocker queued")
	}
	var initial, canceled RelationContribution
	scopedRelationGrant(t, f.m, owner, resource, AccessShare, &initial)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request, err := f.m.StartAcquireRelation(ctx, owner, resource, ShareUpdateExclusive, Policy{}, &canceled)
	if err != nil || request == nil {
		t.Fatal("missing real SUE queue", err)
	}
	f.m.ReleaseRelation(&initial)
	f.m.mu.Lock()
	_, tracked := owner.resources[resource]
	f.m.mu.Unlock()
	if !tracked {
		t.Fatal("pending generation lost")
	}
	cancel()
	if err := f.result(request); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	f.m.ReleaseRelation(&canceled)
	f.m.End(blocker)
	var fresh RelationContribution
	scopedRelationGrant(t, f.m, owner, resource, ShareUpdateExclusive, &fresh)
	waiter := f.request(peer, resource, ShareUpdateExclusive)
	if waiter == nil {
		t.Fatal("fresh scope failed self-conflict")
	}
	f.m.ReleaseRelation(&initial)
	f.m.ReleaseRelation(&canceled)
	select {
	case <-waiter.Done():
		t.Fatal("stale release removed fresh grant")
	default:
	}
	f.m.ReleaseRelation(&fresh)
	if err := f.result(waiter); err != nil {
		t.Fatal(err)
	}
}

func TestRelationContributionBrinAdmission(t *testing.T) {
	f := newLockFixture(t)
	owner := f.tx()
	resource := f.relation()
	for _, mode := range []Mode{AccessShare, Share, RowExclusive, AccessExclusive, ShareUpdateExclusive} {
		var scope RelationContribution
		scopedRelationGrant(t, f.m, owner, resource, mode, &scope)
		f.m.ReleaseRelation(&scope)
	}
	for _, mode := range []Mode{Exclusive, ShareRowExclusive, Share | ShareUpdateExclusive, 0} {
		var scope RelationContribution
		request, err := f.m.StartAcquireRelation(context.Background(), owner, resource, mode, Policy{}, &scope)
		if err == nil || request != nil || scope.granted {
			t.Fatal("invalid mode admitted", mode, err)
		}
	}
	bad := resource
	bad.Row = 1
	var scope RelationContribution
	if request, err := f.m.StartAcquireRelation(context.Background(), owner, bad, ShareUpdateExclusive, Policy{}, &scope); err == nil || request != nil || scope.granted {
		t.Fatal("row resource admitted", err)
	}
	if request, err := f.m.StartAcquireRelation(context.Background(), owner, resource, ShareUpdateExclusive, Policy{}, nil); err == nil || request != nil {
		t.Fatal("nil scope admitted", err)
	}
}
