package core_test

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/storage"
)

func TestBrinMaintenanceTransactions(t *testing.T) {
	e, d, original := brinMaintenanceOwnerFixture(t)
	reader, _ := blockingUnitOwner(t, e)
	scope := pgrowlocksUnitScope(t, e, reader)
	if _, err := brinMaintenanceHost(scope).BrinMaintenance(brinMaintenanceRequest(d, functions.BrinDesummarizeRange, 0)); err != nil {
		t.Fatal(err)
	}
	completed := e.Storage.IndexRoots[d.Address()]
	if err := scope.Finish(context.Canceled); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	scope.Op.Done()
	enginetest.SessionSQL(t, reader, "ROLLBACK")
	if e.Storage.IndexRoots[d.Address()] != completed || completed.Brin.Ranges[0].Summarized || !original.Brin.Ranges[0].Summarized {
		t.Fatal("rollback undid completed storage maintenance")
	}
	// A surviving private incarnation shares its maintenance authority across
	// real savepoint journals; commit must install the latest cell, not Root.
	enginetest.SessionSQL(t, reader, "BEGIN")
	enginetest.SessionSQL(t, reader, "CREATE INDEX private_bx ON t USING brin(n)")
	enginetest.SessionSQL(t, reader, "SAVEPOINT private_built")
	e.Mu.Lock()
	private := e.PrivateCatalogLocked(reader.Transactions.Journal())
	e.Mu.Unlock()
	ref := enginetest.CatalogRef(t, e, private, "private_bx")
	candidate := index.JournalIndexesOrZero(reader.Transactions.Journal()).Candidates[ref.Address]
	if candidate.Maintenance == nil {
		t.Fatal("private build lacks incarnation")
	}
	enginetest.SessionSQL(t, reader, "SELECT brin_desummarize_range('private_bx',0)")
	latest := candidate.Maintenance.Root
	enginetest.SessionSQL(t, reader, "ROLLBACK TO private_built")
	rolled := index.JournalIndexesOrZero(reader.Transactions.Journal()).Candidates[ref.Address]
	if rolled.Maintenance != candidate.Maintenance || index.EffectiveRoot(e.Storage.IndexRoots, reader.Transactions.Journal(), ref.Address) != latest || latest.Brin.Ranges[0].Summarized {
		t.Fatal("savepoint restored stale private root")
	}
	enginetest.SessionSQL(t, reader, "COMMIT")
	if installed := e.Storage.IndexRoots[ref.Address]; installed == nil || installed.Brin.Ranges[0].Summarized {
		t.Fatal("commit overwrote latest private maintenance")
	}
}

func TestBrinMaintenanceReplacement(t *testing.T) {
	e, d, _ := brinMaintenanceOwnerFixture(t)
	reader, _ := blockingUnitOwner(t, e)
	scope := pgrowlocksUnitScope(t, e, reader)
	host := brinMaintenanceHost(scope)
	if _, err := host.BrinMaintenance(brinMaintenanceRequest(d, functions.BrinDesummarizeRange, 0)); err != nil {
		t.Fatal(err)
	}
	old := e.Storage.IndexRoots[d.Address()]
	var published *storage.IndexRoot
	active := &amcheckScopedRecipeContext{Context: context.Background(), work: func() {
		// SUE permits real RowExclusive DML. Its publication must win over the
		// maintenance candidate captured before this callback.
		enginetest.Run(t, e, "INSERT INTO t VALUES(99)")
		e.Mu.Lock()
		published = e.Storage.IndexRoots[d.Address()]
		e.Mu.Unlock()
	}}
	scope.Op.Ctx = active
	_, err := host.BrinMaintenance(brinMaintenanceRequest(d, functions.BrinSummarizeRange, 0))
	var conflict catalog.Conflict
	if !active.entered || !errors.As(err, &conflict) {
		t.Fatal("stale detached candidate was not rejected", err)
	}
	if published == old || e.Storage.IndexRoots[d.Address()] != published || len(e.Storage.Relations[d.SQLIndex.Parent].Versions) != 6 || published.Brin.Ranges[0].Summarized {
		t.Fatal("maintenance overwrote concurrent DML")
	}
}

func TestBrinMaintenanceAuthorization(t *testing.T) {
	for _, role := range []string{"brin_owner", "brin_member", "brin_other"} {
		t.Run(role, func(t *testing.T) {
			e, d, root := brinMaintenanceOwnerFixture(t)
			for _, q := range []string{"CREATE ROLE brin_owner", "CREATE ROLE brin_member INHERIT", "CREATE ROLE brin_other", "GRANT brin_owner TO brin_member", "ALTER TABLE t OWNER TO brin_owner", "GRANT MAINTAIN ON t TO brin_other"} {
				enginetest.Run(t, e, q)
			}
			reader, _ := blockingUnitOwner(t, e)
			enginetest.SessionSQL(t, reader, "SET SESSION AUTHORIZATION "+role)
			scope := pgrowlocksUnitScope(t, e, reader)
			_, err := brinMaintenanceHost(scope).BrinMaintenance(brinMaintenanceRequest(d, functions.BrinDesummarizeRange, 0))
			if role == "brin_other" {
				if err == nil || e.Storage.IndexRoots[d.Address()] != root {
					t.Fatal("MAINTAIN-only changed owner storage", err)
				}
			} else if err != nil || e.Storage.IndexRoots[d.Address()] == root {
				t.Fatal("owner inheritance not admitted", err)
			}
		})
	}
}

func TestBrinMaintenanceDumpRestore(t *testing.T) {
	e, d, original := brinMaintenanceOwnerFixture(t)
	enginetest.Run(t, e, "SELECT brin_desummarize_range('bx',0)")
	enginetest.Run(t, e, "SELECT brin_desummarize_range('bx',4)")
	enginetest.Run(t, e, "ALTER INDEX bx SET(pages_per_range=1)")
	var dump bytes.Buffer
	if err := engine.Dump(context.Background(), e, &dump); err != nil {
		t.Fatal(err)
	}
	destination := engine.New()
	if err := engine.Restore(context.Background(), destination, &dump); err != nil {
		t.Fatal(err)
	}
	ref := enginetest.CatalogRef(t, destination, destination.CatalogRead(), "bx")
	root := destination.Storage.IndexRoots[ref.Address]
	if root == nil || root.Brin == nil || root == original || root.Brin.Storage == original.Brin.Storage || root.Brin.EffectivePagesPerRange != 2 || root.Brin.Ranges[0].Summarized || !root.Brin.Ranges[1].Summarized || root.Brin.Ranges[2].Summarized {
		t.Fatal("replacement lost effective width/unknown state or retained source authority")
	}
	if descriptor := destination.CatalogRead().MustRelation(ref.Address); descriptor.Address().ClassID != ids.RelationClassID {
		t.Fatal(descriptor)
	} else {
		width := 128
		for _, o := range descriptor.StorageOptions.Base {
			if o.Name == "pages_per_range" {
				width = int(o.Integer)
			}
		}
		if width != 1 {
			t.Fatal("lexical intent lost", width)
		}
	}
	if !original.Brin.Ranges[0].Summarized || e.Storage.IndexRoots[d.Address()] == root {
		t.Fatal("source root mutated")
	}
}
