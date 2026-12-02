package indexes_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
)

func TestConcurrentDropIndexStage(t *testing.T) {
	const drop = "DROP INDEX CONCURRENTLY drop_stage_idx"
	holdHeap := func(t *testing.T, s *session.Session) {
		t.Helper()
		enginetest.SessionSQL(t, s, "BEGIN")
		rows := enginetest.SessionSQL(t, s, "SELECT n FROM drop_stage_heap").Rows
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("immutable_phases_and_final_removal", func(t *testing.T) {
		e := engine.New()
		first, second := enginetest.StartSession(t, e, nil), enginetest.StartSession(t, e, nil)
		dropper, writer := enginetest.StartSession(t, e, nil), enginetest.StartSession(t, e, nil)
		for _, q := range []string{
			"CREATE TABLE drop_stage_heap(n int NOT NULL)",
			"INSERT INTO drop_stage_heap VALUES (1)",
			"CREATE UNIQUE INDEX drop_stage_idx ON drop_stage_heap(n)",
			"ALTER TABLE drop_stage_heap CLUSTER ON drop_stage_idx",
			"ALTER TABLE drop_stage_heap REPLICA IDENTITY USING INDEX drop_stage_idx",
		} {
			enginetest.SessionSQL(t, writer, q)
		}
		address := enginetest.RoleTableRef(t, e, "drop_stage_idx").Address
		snapshot := func() (catalog.Read, *storage.IndexRoot) {
			e.Mu.Lock()
			defer e.Mu.Unlock()
			return e.Catalog.Current(), e.Storage.IndexRoots[address]
		}
		dependencies := func(read catalog.Read) []pgcatalog.DependEdge {
			t.Helper()
			edges, err := pgcatalog.CollectDepend(t.Context(), read, core.NewCatalogRuntime(core.CatalogRuntimeFields{Engine: e}))
			if err != nil {
				t.Fatal(err)
			}
			return slices.DeleteFunc(edges, func(edge pgcatalog.DependEdge) bool { return edge.Dependent != address })
		}
		assertFlags := func(view catalog.Read, idx *catalog.Relation, valid, ready, live, selected bool) {
			t.Helper()
			facts, err := index.ProjectIndexFacts(t.Context(), view, view.Domain().Ref(view.Epoch(), idx.Address()))
			if err != nil {
				t.Fatal(err)
			}
			if facts.IndexRelID != address.ObjectID || facts.IndIsValid != valid || facts.IndIsReady != ready ||
				facts.IndIsLive != live || facts.IndIsClustered != selected || facts.IndIsReplIdent != selected ||
				!facts.IndIsUnique || idx.SQLIndex.Constraint != nil {
				t.Fatalf("unexpected standalone unique index metadata: %+v", facts)
			}
		}
		base, originalRoot := snapshot()
		original := base.MustRelation(address)
		heap := base.MustRelation(original.SQLIndex.Parent)
		locator := original.EffectiveStorageLocator(base)
		edges := dependencies(base)
		if locator == 0 || originalRoot == nil || len(edges) == 0 {
			t.Fatal("fixture did not publish physical index identity and dependency metadata")
		}
		assertFlags(base, original, true, true, true, true)
		assertPhase := func(before, after *catalog.Relation, view catalog.Read) {
			t.Helper()
			if after == before || after.Revision() <= before.Revision() || after.Address() != address ||
				after.EffectiveStorageLocator(view) != locator || view.Get(heap.Address()) != heap ||
				&after.SQLIndex.Keys[0] != &original.SQLIndex.Keys[0] || !slices.Equal(dependencies(view), edges) {
				t.Fatal("flag publication changed identity/dependencies or did not install an immutable revision")
			}
		}

		holdHeap(t, first)
		cancel, await := indexMaintenanceAsync(t, e, dropper, drop)
		concurrentUnitCompletion(t, e, first.Transactions.Ticket, dropper)
		invalidView, invalidRoot := snapshot()
		invalid := invalidView.MustRelation(address)
		assertPhase(original, invalid, invalidView)
		assertFlags(invalidView, invalid, false, true, true, false)
		if invalidRoot != originalRoot {
			t.Fatal("invalidation rebuilt the index root")
		}
		concurrentUnitError(t, writer, "INSERT INTO drop_stage_heap VALUES (1)", "23505")
		enginetest.SessionSQL(t, writer, "INSERT INTO drop_stage_heap VALUES (2)")
		_, maintainedRoot := snapshot()
		if got := enginetest.BtreeKeys(t, maintainedRoot); !slices.Equal(got, []string{"1", "2"}) {
			t.Fatal("ready-invalid index ceased maintenance", got)
		}

		holdHeap(t, second)
		enginetest.SessionSQL(t, first, "COMMIT")
		concurrentUnitCompletion(t, e, second.Transactions.Ticket, dropper)
		deadView, deadRoot := snapshot()
		dead := deadView.MustRelation(address)
		assertPhase(invalid, dead, deadView)
		assertFlags(deadView, dead, false, false, false, false)
		assertFlags(invalidView, invalid, false, true, true, false)
		assertFlags(base, original, true, true, true, true)
		if got := enginetest.BtreeKeys(t, originalRoot); !slices.Equal(got, []string{"1"}) {
			t.Fatal("later phases or writes changed the original root", got)
		}
		if deadRoot != maintainedRoot {
			t.Fatal("making the index dead retired or rebuilt its root")
		}
		enginetest.SessionSQL(t, writer, "INSERT INTO drop_stage_heap VALUES (2)")
		if _, root := snapshot(); root != deadRoot {
			t.Fatal("write maintained a dead index")
		}
		cancel()
		if err := await(); !errors.Is(err, context.Canceled) {
			t.Fatal("canceling the second drain", err)
		}
		if view, root := snapshot(); view.Get(address) != dead || root != deadRoot {
			t.Fatal("cancellation did not retain the exact published dead descriptor and root")
		}
		enginetest.SessionSQL(t, second, "COMMIT")
		enginetest.SessionSQL(t, dropper, drop)
		if view, root := snapshot(); view.Get(address) != nil || root != nil || view.Get(heap.Address()) != heap || len(dependencies(view)) != 0 {
			t.Fatal("ordinary final deletion did not retire just the admitted index identity and its effects")
		}
		enginetest.TransactionRows(t, writer, "SELECT n FROM drop_stage_heap ORDER BY n", 1, 2, 2)
		enginetest.LockEmpty(t, e)
	})

	t.Run("invalid_retry_and_epoch_fence", func(t *testing.T) {
		e := engine.New()
		reader, dropper := enginetest.StartSession(t, e, nil), enginetest.StartSession(t, e, nil)
		const tableSQL = "CREATE TABLE drop_stage_heap(n int)"
		const indexSQL = "CREATE INDEX drop_stage_idx ON drop_stage_heap USING hash(n)"
		enginetest.SessionSQL(t, reader, tableSQL)
		enginetest.SessionSQL(t, reader, "INSERT INTO drop_stage_heap VALUES (1)")
		enginetest.SessionSQL(t, reader, indexSQL)
		address := enginetest.RoleTableRef(t, e, "drop_stage_idx").Address
		_, source, release := hashImplicitQuery(t, e, "SELECT n FROM drop_stage_heap WHERE n=1")
		count := len(source.Heap.HashIndexes)
		release()
		if count != 1 {
			t.Fatal("valid index was not query-eligible")
		}
		holdHeap(t, reader)
		cancel, await := indexMaintenanceAsync(t, e, dropper, drop)
		concurrentUnitCompletion(t, e, reader.Transactions.Ticket, dropper)
		invalid, root := concurrentUnitIndex(t, e, "drop_stage_idx", true, false)
		_, source, release = hashImplicitQuery(t, e, "SELECT n FROM drop_stage_heap WHERE n=1")
		count = len(source.Heap.HashIndexes)
		release()
		if count != 0 {
			t.Fatal("ready-invalid index was query-eligible")
		}
		cancel()
		if err := await(); !errors.Is(err, context.Canceled) {
			t.Fatal("canceling the first drain", err)
		}
		if retained, same := concurrentUnitIndex(t, e, "drop_stage_idx", true, false); retained != invalid || same != root {
			t.Fatal("first-drain cancellation changed the published ready-invalid revision")
		}
		_, await = indexMaintenanceAsync(t, e, dropper, drop)
		concurrentUnitCompletion(t, e, reader.Transactions.Ticket, dropper)
		if err := engine.Reset(t.Context(), e); err != nil {
			t.Fatal(err)
		}
		enginetest.SessionSQL(t, reader, "ROLLBACK")
		enginetest.SessionSQL(t, reader, tableSQL)
		enginetest.SessionSQL(t, reader, indexSQL)
		if err := await(); !errors.Is(err, ids.ErrCatalogReplaced) {
			t.Fatal("old drop did not stop at the catalog epoch fence", err)
		}
		fresh, freshRoot := concurrentUnitIndex(t, e, "drop_stage_idx", true, true)
		if freshRoot == nil || fresh == invalid || invalid.Address() != address || invalid.SQLIndex.Valid {
			t.Fatal("old drop modified the replacement or lost its immutable predecessor")
		}
		enginetest.LockEmpty(t, e)
	})
}
