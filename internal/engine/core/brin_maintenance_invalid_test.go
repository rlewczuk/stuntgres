package core_test

import (
	"errors"
	"reflect"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/sqlstate"
)

func TestBrinMaintenanceInvalid(t *testing.T) {
	t.Run("permanent", func(t *testing.T) {
		e, descriptor, root := brinMaintenanceOwnerFixture(t)
		e.Mu.Lock()
		state := catalog.CloneState(e.Catalog.State)
		copy, definition := *descriptor, *descriptor.SQLIndex
		definition.Valid = false
		copy.SQLIndex = &definition
		copy.ObjectRevision++
		state.SetDescriptor(descriptor.Address(), &copy)
		e.Catalog.PublishLocked(state)
		e.Mu.Unlock()
		reader, ticket := blockingUnitOwner(t, e)
		scope := pgrowlocksUnitScope(t, e, reader)
		before := e.Locks.Checkpoint(ticket)
		for _, kind := range []functions.BrinMaintenanceKind{functions.BrinSummarizeNew, functions.BrinSummarizeRange, functions.BrinDesummarizeRange} {
			count, err := brinMaintenanceHost(scope).BrinMaintenance(brinMaintenanceRequest(&copy, kind, 0))
			if err != nil || count != 0 || e.Storage.IndexRoots[descriptor.Address()] != root || !reflect.DeepEqual(before, e.Locks.Checkpoint(ticket)) {
				t.Fatal("invalid index entered storage maintenance", count, err)
			}
		}
	})

	t.Run("foreign_temp", func(t *testing.T) {
		e := engine.New()
		owner := enginetest.StartSession(t, e, nil)
		enginetest.SessionSQL(t, owner, "CREATE TEMP TABLE tt(n INT)")
		enginetest.SessionSQL(t, owner, "INSERT INTO tt VALUES (1),(9)")
		enginetest.SessionSQL(t, owner, "CREATE INDEX tbx ON tt USING brin(n)")
		var descriptor *catalog.Relation
		for _, rel := range e.CatalogRead().Indexes() {
			if rel.Name() == "tbx" {
				descriptor = rel
				break
			}
		}
		if descriptor == nil {
			t.Fatal("missing temp BRIN index tbx")
		}
		root := e.Storage.IndexRoots[descriptor.Address()]
		reader, ticket := blockingUnitOwner(t, e)
		scope := pgrowlocksUnitScope(t, e, reader)
		_, err := brinMaintenanceHost(scope).BrinMaintenance(brinMaintenanceRequest(descriptor, functions.BrinSummarizeNew, 0))
		var diagnostic *sqlstate.Error
		if !errors.As(err, &diagnostic) || diagnostic.Code != "0A000" || diagnostic.Message != "cannot access temporary tables of other sessions" {
			t.Fatalf("valid foreign TEMP BRIN error = %v, want 0A000", err)
		}
		e.Mu.Lock()
		state := catalog.CloneState(e.Catalog.State)
		copy, definition := *descriptor, *descriptor.SQLIndex
		definition.Valid = false
		copy.SQLIndex = &definition
		copy.ObjectRevision++
		state.SetDescriptor(descriptor.Address(), &copy)
		e.Catalog.PublishLocked(state)
		e.Mu.Unlock()
		before := e.Locks.Checkpoint(ticket)
		for _, kind := range []functions.BrinMaintenanceKind{functions.BrinSummarizeNew, functions.BrinSummarizeRange, functions.BrinDesummarizeRange} {
			count, err := brinMaintenanceHost(scope).BrinMaintenance(brinMaintenanceRequest(&copy, kind, 0))
			if err != nil || count != 0 || e.Storage.IndexRoots[descriptor.Address()] != root || !reflect.DeepEqual(before, e.Locks.Checkpoint(ticket)) {
				t.Fatal("invalid foreign TEMP index did not short-circuit before 0A000", kind, count, err)
			}
		}
	})
}
