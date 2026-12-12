package core_test

import (
	"errors"
	"testing"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/sqlstate"
)

func TestBrinMaintenanceParent(t *testing.T) {
	e, d, root := brinMaintenanceOwnerFixture(t)
	e.Mu.Lock()
	state := catalog.CloneState(e.Catalog.State)
	state.RemoveDescriptor(d.SQLIndex.Parent)
	// Direct owner seam deliberately represents a broken predecessor; SQL DDL
	// cannot create it because ordinary dependency publication is atomic.
	e.Catalog.PublishLocked(state)
	e.Mu.Unlock()
	reader, _ := blockingUnitOwner(t, e)
	scope := pgrowlocksUnitScope(t, e, reader)
	_, err := brinMaintenanceHost(scope).BrinMaintenance(brinMaintenanceRequest(d, functions.BrinSummarizeRange, 0))
	var diagnostic *sqlstate.Error
	if !errors.As(err, &diagnostic) || diagnostic.Code != "42P01" || diagnostic.Message != `could not open parent table of index "bx"` || e.Storage.IndexRoots[d.Address()] != root {
		t.Fatal("missing parent consistency guard", err)
	}
}

func TestBrinMaintenancePartitioned(t *testing.T) {
	e, d, _ := brinMaintenanceOwnerFixture(t)
	enginetest.Run(t, e, "CREATE ROLE brin_nonowner")
	e.Mu.Lock()
	state := catalog.CloneState(e.Catalog.State)
	parent := *e.Catalog.State.MustRelation(d.SQLIndex.Parent)
	parent.Partition = &catalog.PartitionDefinition{}
	parent.ObjectRevision++
	state.SetDescriptor(d.SQLIndex.Parent, &parent)
	e.Catalog.PublishLocked(state)
	delete(e.Storage.Relations, d.SQLIndex.Parent)
	delete(e.Storage.IndexRoots, d.Address())
	e.Mu.Unlock()
	for _, role := range []string{"", "brin_nonowner"} {
		name := "owner"
		if role != "" {
			name = role
		}
		t.Run(name, func(t *testing.T) {
			reader, _ := blockingUnitOwner(t, e)
			if role != "" {
				enginetest.SessionSQL(t, reader, "SET SESSION AUTHORIZATION "+role)
			}
			scope := pgrowlocksUnitScope(t, e, reader)
			for _, kind := range []functions.BrinMaintenanceKind{functions.BrinSummarizeNew, functions.BrinSummarizeRange, functions.BrinDesummarizeRange} {
				_, err := brinMaintenanceHost(scope).BrinMaintenance(brinMaintenanceRequest(d, kind, 0))
				var diagnostic *sqlstate.Error
				if !errors.As(err, &diagnostic) || diagnostic.Code != "42809" || diagnostic.Message != `"bx" is not a BRIN index` {
					t.Fatalf("partitioned BRIN (%v) err = %v, want 42809", kind, err)
				}
			}
		})
	}
}
