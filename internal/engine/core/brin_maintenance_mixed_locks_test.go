package core_test

import (
	"context"
	"reflect"
	"testing"

	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/lock"
)

func TestBrinMaintenanceLocksMixed(t *testing.T) {
	for _, ordinaryAt := range []string{"none", "parent", "index", "both"} {
		t.Run(ordinaryAt, func(t *testing.T) {
			e, d, _ := brinMaintenanceOwnerFixture(t)
			reader, ticket := blockingUnitOwner(t, e)
			scope := pgrowlocksUnitScope(t, e, reader)
			heap := lock.Resource{ObjectRef: e.Catalog.Domain.Ref(e.Catalog.State.Epoch(), d.SQLIndex.Parent)}
			idx := lock.Resource{ObjectRef: e.Catalog.Domain.Ref(e.Catalog.State.Epoch(), d.Address())}
			for _, resource := range []lock.Resource{heap, idx} {
				if ordinaryAt == "both" || ordinaryAt == "parent" && resource == heap || ordinaryAt == "index" && resource == idx {
					if wait, err := e.Locks.StartAcquire(context.Background(), ticket, resource, lock.ShareUpdateExclusive, lock.Policy{}); err != nil || wait != nil {
						t.Fatal(wait, err)
					}
				}
			}
			beforeOuter := e.Locks.Checkpoint(ticket)
			var outerHeap, outerIndex lock.RelationContribution
			for _, entry := range []struct {
				resource     lock.Resource
				contribution *lock.RelationContribution
			}{{heap, &outerHeap}, {idx, &outerIndex}} {
				wait, err := e.Locks.StartAcquireRelation(context.Background(), ticket, entry.resource, lock.ShareUpdateExclusive, lock.Policy{}, entry.contribution)
				if err != nil || wait != nil {
					t.Fatal(wait, err)
				}
			}
			defer e.Locks.ReleaseRelation(&outerHeap)
			defer e.Locks.ReleaseRelation(&outerIndex)
			beforeInner := e.Locks.Checkpoint(ticket)
			if _, err := brinMaintenanceHost(scope).BrinMaintenance(brinMaintenanceRequest(d, functions.BrinDesummarizeRange, 0)); err != nil {
				t.Fatal(err)
			}
			if !e.Locks.HasRelationMode(ticket, heap, lock.ShareUpdateExclusive) || !e.Locks.HasRelationMode(ticket, idx, lock.ShareUpdateExclusive) || !reflect.DeepEqual(beforeInner, e.Locks.Checkpoint(ticket)) {
				t.Fatal("inner invocation changed outer or ordinary ownership")
			}
			e.Locks.ReleaseRelation(&outerHeap)
			e.Locks.ReleaseRelation(&outerIndex)
			if !reflect.DeepEqual(beforeOuter, e.Locks.Checkpoint(ticket)) {
				t.Fatal("outer release did not restore ordinary checkpoint")
			}
			for _, resource := range []lock.Resource{heap, idx} {
				want := ordinaryAt == "both" || ordinaryAt == "parent" && resource == heap || ordinaryAt == "index" && resource == idx
				if e.Locks.HasRelationMode(ticket, resource, lock.ShareUpdateExclusive) != want {
					t.Fatal("outer release removed ordinary or leaked callable ownership")
				}
			}
		})
	}
}
