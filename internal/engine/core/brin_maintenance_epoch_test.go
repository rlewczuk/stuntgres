package core_test

import (
	"context"
	"errors"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
)

func TestBrinMaintenanceEpochReplacement(t *testing.T) {
	e, d, retained := brinMaintenanceOwnerFixture(t)
	reader, _ := blockingUnitOwner(t, e)
	scope := pgrowlocksUnitScope(t, e, reader)
	host := brinMaintenanceHost(scope)
	if _, err := host.BrinMaintenance(brinMaintenanceRequest(d, functions.BrinDesummarizeRange, 0)); err != nil {
		t.Fatal(err)
	}
	unknown := e.Storage.IndexRoots[d.Address()]
	active := &amcheckScopedRecipeContext{Context: context.Background(), work: func() {
		if err := engine.Reset(context.Background(), e); err != nil {
			t.Fatal(err)
		}
	}}
	scope.Op.Ctx = active
	_, err := host.BrinMaintenance(brinMaintenanceRequest(d, functions.BrinSummarizeRange, 0))
	if !active.entered || !errors.Is(err, ids.ErrCatalogReplaced) {
		t.Fatal("stale maintenance crossed actual replacement", err)
	}
	if e.CatalogRead().Get(d.Address()) != nil || e.Storage.IndexRoots[d.Address()] != nil || !retained.Brin.Ranges[0].Summarized || unknown.Brin.Ranges[0].Summarized {
		t.Fatal("replaced root resurrected or retained roots changed")
	}
}
