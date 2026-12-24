package core_test

import (
	"context"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
)

func pgDatabaseRebuildCell(t *testing.T, ctx context.Context, e *core.Engine) (*index.CatalogCell, *index.CatalogRoot, *index.CatalogRoot) {
	t.Helper()
	rb, err := e.PrepareCatalogIndexRebuild(ctx, ids.DatabaseClassID)
	if err != nil {
		t.Fatalf("PrepareCatalogIndexRebuild(pg_database): %v", err)
	}
	if err := rb.Validate(ctx); err != nil {
		t.Fatalf("Validate(pg_database): %v", err)
	}
	if err := rb.Install(); err != nil {
		t.Fatalf("Install(pg_database): %v", err)
	}
	cell := rb.Cell()
	nameRoot, err := cell.Root(ctx, 2671)
	if err != nil {
		t.Fatalf("Root(2671): %v", err)
	}
	oidRoot, err := cell.Root(ctx, 2672)
	if err != nil {
		t.Fatalf("Root(2672): %v", err)
	}
	return cell, nameRoot, oidRoot
}

func pgDatabaseRootHasName(root *index.CatalogRoot, want string) bool {
	for _, entry := range root.Entries {
		if s, err := entry.Keys[0].Text(); err == nil && s == want {
			return true
		}
	}
	return false
}

func pgDatabaseRootHasOID(root *index.CatalogRoot, want uint32) bool {
	for _, entry := range root.Entries {
		if id, err := entry.Keys[0].OID(); err == nil && id == want {
			return true
		}
	}
	return false
}

func TestPGDatabaseIdentityDMLPublicationAndRoots(t *testing.T) {
	t.Run("roots_commit_rollback_and_retained_immutability", func(t *testing.T) {
		ctx := t.Context()
		e := engine.New()
		enginetest.Run(t, e, "CREATE DATABASE id_unit_a")

		beforeState := e.Catalog.State
		beforeCell, beforeNameRoot, beforeOIDRoot := pgDatabaseRebuildCell(t, ctx, e)
		beforeFrontier := e.CatalogIndexes
		origAddr := e.CatalogRead().NameAddress(ids.NameKey{ClassID: ids.DatabaseClassID, Name: "id_unit_a"})
		if origAddr == (ids.ObjectAddress{}) {
			t.Fatal("missing id_unit_a descriptor")
		}
		if !pgDatabaseRootHasName(beforeNameRoot, "id_unit_a") || !pgDatabaseRootHasOID(beforeOIDRoot, uint32(origAddr.ObjectID)) {
			t.Fatal("initial pg_database roots missing id_unit_a")
		}

		// Private transaction UPDATE must not mutate published catalog or roots,
		// and ROLLBACK must leave published state and frontier untouched.
		own := enginetest.StartSession(t, e, nil)
		tx := enginetest.TransactionBegin(t, own)
		enginetest.SessionSQL(t, own, "UPDATE pg_database SET oid = 990201, datname = 'id_unit_a_priv' WHERE datname = 'id_unit_a'")
		if e.Catalog.State != beforeState {
			t.Fatal("uncommitted raw pg_database UPDATE leaked to published catalog")
		}
		if !own.Transactions.Journal().RawDatabaseDML {
			t.Fatal("expected RawDatabaseDML flag on private transaction journal")
		}
		enginetest.TransactionEnd(t, own, tx, false)
		if e.Catalog.State != beforeState || e.CatalogIndexes != beforeFrontier {
			t.Fatal("rollback perturbed published catalog or frontier")
		}
		if !pgDatabaseRootHasName(beforeNameRoot, "id_unit_a") || pgDatabaseRootHasName(beforeNameRoot, "id_unit_a_priv") {
			t.Fatal("rollback perturbed retained datname root")
		}

		// Committed raw UPDATE advances catalog state and system-index roots while
		// previously retained CatalogCell / CatalogRoot generations remain immutable.
		enginetest.Run(t, e, "UPDATE pg_database SET oid = 990202, datname = 'id_unit_a_pub' WHERE datname = 'id_unit_a'")
		if e.Catalog.State == beforeState {
			t.Fatal("committed raw pg_database UPDATE did not advance published state")
		}
		afterCell, afterNameRoot, afterOIDRoot := pgDatabaseRebuildCell(t, ctx, e)
		if afterCell == beforeCell || afterNameRoot.Serial == beforeNameRoot.Serial || afterOIDRoot.Serial == beforeOIDRoot.Serial {
			t.Fatal("committed raw pg_database UPDATE reused old cell or root serial")
		}
		if !pgDatabaseRootHasName(afterNameRoot, "id_unit_a_pub") || pgDatabaseRootHasName(afterNameRoot, "id_unit_a") {
			t.Fatal("new datname root did not reflect committed rename")
		}
		if !pgDatabaseRootHasOID(afterOIDRoot, 990202) || pgDatabaseRootHasOID(afterOIDRoot, uint32(origAddr.ObjectID)) {
			t.Fatal("new oid root did not reflect committed oid update")
		}
		if !pgDatabaseRootHasName(beforeNameRoot, "id_unit_a") || pgDatabaseRootHasName(beforeNameRoot, "id_unit_a_pub") {
			t.Fatal("retained datname root was mutated by later commit")
		}
		if !pgDatabaseRootHasOID(beforeOIDRoot, uint32(origAddr.ObjectID)) || pgDatabaseRootHasOID(beforeOIDRoot, 990202) {
			t.Fatal("retained oid root was mutated by later commit")
		}
		enginetest.LockEmpty(t, e)
	})

	t.Run("cluster_targets_and_lifecycle_isolation_on_raw_dml", func(t *testing.T) {
		ctx := t.Context()
		e := engine.New()
		enginetest.Run(t, e, "CREATE DATABASE id_unit_life")
		target, err := e.SelectDatabase(ctx, "id_unit_life")
		if err != nil {
			t.Fatal(err)
		}
		enginetest.Run(t, target, "CREATE TABLE public.life_u(v integer)")
		enginetest.Run(t, target, "INSERT INTO public.life_u VALUES (37)")

		tableRef := enginetest.RoleTableRef(t, target, "life_u")
		origStore := target.Storage.Relations[tableRef.Address]
		origTargetPtr := e.Cluster.Targets["id_unit_life"]
		origTargetCount := len(e.Cluster.Targets)
		origDBName := target.DatabaseName
		origAddr := target.Catalog.DatabaseAddress()

		// Raw OID + datname UPDATE on the attached database itself must not mutate
		// Cluster.Targets, target.DatabaseName, storage, or RoleRead, and later
		// unrelated DDL must still publish cleanly.
		enginetest.Run(t, target, "UPDATE pg_database SET oid = 990211, datname = 'id_unit_life_ren' WHERE datname = 'id_unit_life'")
		if e.Cluster.Targets["id_unit_life"] != origTargetPtr || len(e.Cluster.Targets) != origTargetCount || target.DatabaseName != origDBName {
			t.Fatal("raw UPDATE mutated Cluster.Targets or DatabaseName")
		}
		if target.Storage.Relations[tableRef.Address] != origStore {
			t.Fatal("raw UPDATE replaced or dropped local table storage")
		}
		if target.Roles().LookupRef("postgres").ID() == 0 {
			t.Fatal("RoleRead broke after re-OIDing attached database")
		}
		enginetest.Run(t, target, "CREATE TABLE public.life_after_reoid(v integer)")

		// Raw DELETE of the attached database row must project across peer catalogs
		// without destroying Cluster.Targets, storage, RoleRead, DDL, or RestoreStage.
		enginetest.Run(t, target, "DELETE FROM pg_database WHERE oid = 990211")
		if e.Cluster.Targets["id_unit_life"] != origTargetPtr || len(e.Cluster.Targets) != origTargetCount || target.DatabaseName != origDBName {
			t.Fatal("raw DELETE mutated Cluster.Targets or DatabaseName")
		}
		if target.Storage.Relations[tableRef.Address] != origStore {
			t.Fatal("raw DELETE replaced or dropped local table storage")
		}
		if _, ok := e.CatalogRead().Database(ids.ObjectAddress{ClassID: ids.DatabaseClassID, ObjectID: 990211}); ok {
			t.Fatal("raw DELETE did not project removal to default peer engine")
		}
		if _, ok := target.CatalogRead().Database(origAddr); ok {
			t.Fatal("unexpected stale original database descriptor in target")
		}
		if target.Roles().LookupRef("postgres").ID() == 0 {
			t.Fatal("RoleRead broke after deleting attached database row")
		}
		enginetest.Run(t, target, "SELECT oid, datname FROM pg_database")
		enginetest.Run(t, target, "CREATE TABLE public.life_after_del(v integer)")
		if _, err := target.RestoreStage(); err != nil {
			t.Fatalf("RestoreStage failed after deleting attached database row: %v", err)
		}
		enginetest.LockEmpty(t, e)
		enginetest.LockEmpty(t, target)
	})

	t.Run("concurrent_peer_conflict_fence_preserves_peer_heap_and_roots", func(t *testing.T) {
		ctx := t.Context()
		e := engine.New()
		enginetest.Run(t, e, "CREATE DATABASE id_unit_c1")
		enginetest.Run(t, e, "CREATE TABLE public.peer_heap(v integer)")
		heapRef := enginetest.RoleTableRef(t, e, "peer_heap")

		txA := enginetest.StartSession(t, e, nil)
		txRefA := enginetest.TransactionBegin(t, txA)
		enginetest.SessionSQL(t, txA, "UPDATE pg_database SET datname = 'id_unit_c1_a' WHERE datname = 'id_unit_c1'")

		// Concurrent peer commits a table row and publishes a conflicting pg_database rename.
		enginetest.Run(t, e, "INSERT INTO public.peer_heap VALUES (101)")
		e.Mu.Lock()
		c1Addr := e.Catalog.State.NameAddress(ids.NameKey{ClassID: ids.DatabaseClassID, Name: "id_unit_c1"})
		next := catalog.CloneState(e.Catalog.State)
		db := *next.MustDatabase(c1Addr)
		next.UnbindName(catalog.DescriptorNameKey(&db))
		db.ObjectName = "id_unit_c1_b"
		db.ObjectRevision++
		next.SetDescriptor(c1Addr, &db)
		next.BindName(catalog.DescriptorNameKey(&db), c1Addr)
		e.Catalog.PublishLocked(next)
		e.Mu.Unlock()
		committedState := e.Catalog.State
		peerStore := e.Storage.Relations[heapRef.Address]
		if peerStore == nil || len(peerStore.Versions) != 1 {
			t.Fatal("missing peer committed heap version")
		}
		committedCell, committedNameRoot, _ := pgDatabaseRebuildCell(t, ctx, e)
		if !pgDatabaseRootHasName(committedNameRoot, "id_unit_c1_b") {
			t.Fatal("peer committed datname missing from root")
		}

		// Stale txA commit must be fenced without losing peer heap or mixing roots.
		op := enginetest.TransactionOperation(t, txA)
		outcome, err := e.Commit(op, txRefA)
		op.Done()
		if err == nil || outcome.Committed {
			t.Fatalf("stale conflicting pg_database transaction committed: outcome=%+v err=%v", outcome, err)
		}
		if e.Catalog.State != committedState {
			t.Fatal("conflicting commit overwrote peer published catalog")
		}
		if e.Storage.Relations[heapRef.Address] != peerStore || len(peerStore.Versions) != 1 {
			t.Fatal("conflicting commit lost peer heap")
		}
		e.Mu.Lock()
		gotCell := e.CatalogIndexes.CellLocked(ids.DatabaseClassID, nil, nil)
		e.Mu.Unlock()
		if gotCell != committedCell {
			t.Fatal("conflicting commit disturbed published catalog index cell")
		}
		enginetest.LockEmpty(t, e)
	})
}
