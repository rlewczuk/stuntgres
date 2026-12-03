package core_test

import (
	"context"
	"database/sql/driver"
	"errors"
	"reflect"
	"testing"
	"time"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/storage"
)

func TestDeleteCurrentOfIdentity(t *testing.T) {
	s := cursorUnitSetup(t)
	enginetest.SessionSQL(t, s, "DECLARE c CURSOR FOR SELECT 99 AS projected FROM unit_rows ORDER BY i FOR UPDATE")
	c := core.PayloadOf(s).Cursors.Entries["c"]
	cursorUnitBatch(t, s, "FETCH FORWARD 2 FROM c", [][]driver.Value{{int64(99)}, {int64(99)}})
	if core.CursorAuthority(c).Host != nil || c.CurrentSource == nil || c.Place != exec.CursorOn {
		t.Fatal("FETCH retained admission or lost physical occurrence", c)
	}
	ref := enginetest.CatalogRef(t, core.EngineOf(s), core.EngineOf(s).CatalogRead(), "unit_rows")
	row := exec.CursorOccurrenceVersion(c.CurrentSource, c.CurrentIndex, 0, core.CursorLocks(c))
	core.EngineOf(s).Mu.Lock()
	want := core.EngineOf(s).Storage.Relations[ref.Address].Versions[1].Row
	core.EngineOf(s).Mu.Unlock()
	if row.Row != want {
		t.Fatal("last returned occurrence is not physical row2", row.Row, want)
	}
	enginetest.DeleteCount(t, s, "DELETE FROM unit_rows WHERE CURRENT OF c", 1)
	if exec.CursorOccurrenceVersion(c.CurrentSource, c.CurrentIndex, 0, core.CursorLocks(c)).Row != want {
		t.Fatal("DELETE moves or clears current identity")
	}
	enginetest.DeleteCount(t, s, "DELETE FROM unit_rows WHERE CURRENT OF c", 0)
	cursorUnitBatch(t, s, "FETCH FORWARD 1 FROM c", [][]driver.Value{{int64(99)}})
	if c.Place != exec.CursorOn || c.CurrentSource == nil {
		t.Fatal("bounded final row probed EOF")
	}
	cursorUnitBatch(t, s, "FETCH FORWARD 1 FROM c", [][]driver.Value{})
	if c.Place != exec.CursorAfter || c.CurrentSource != nil {
		t.Fatal("EOF retains current physical authority")
	}
}

func TestDeleteCurrentOfOccurrenceVersions(t *testing.T) {
	old := storage.RowVersion{Row: 3, Version: 4}
	effective := storage.RowVersion{Row: 3, Version: 9}
	leaf := &exec.Source{Identity: exec.SourceIdentity{Occurrence: 2}, Heap: exec.HeapRows{Committed: []storage.RowVersion{old}}}
	locks := &exec.LockContext{Leaves: make([]exec.QueryLockLeaf, 3)}
	locks.Leaves[2].Source = leaf
	materialized := &exec.Source{Kind: exec.SourceMaterialized, Identity: exec.SourceIdentity{
		Occurrences: []int{1, 2},
		Provenance:  []int{-1, 0},
		Versions:    []storage.RowVersion{{}, effective},
	}}
	if got := exec.CursorOccurrenceVersion(materialized, 0, 2, locks); got.Row != effective.Row || got.Version != effective.Version {
		t.Fatal("effective rowmark version lost", got)
	}
	bridge := &exec.Source{Lineage: &exec.QueryLockLineage{Stage: materialized, Selection: []int{0}}}
	if got := exec.CursorOccurrenceVersion(bridge, 0, 2, locks); got.Version != effective.Version {
		t.Fatal("lineage version lost", got)
	}
	materialized.Identity.VersionValid = []bool{false}
	if got := exec.CursorOccurrenceVersion(bridge, 0, 2, locks); got.Version != old.Version {
		t.Fatal("sparse cache did not use physical provenance", got)
	}
	if got := exec.CursorOccurrenceVersion(materialized, 0, 1, locks); got.Row != 0 {
		t.Fatal("absent occurrence substituted another leaf", got)
	}
	if got := exec.CursorOccurrenceVersion(bridge, exec.AbsentQueryIndex, 2, locks); got.Row != 0 {
		t.Fatal("absent bridge gained identity", got)
	}
}

func TestDeleteCurrentOfEligibility(t *testing.T) {
	s := cursorUnitSetup(t)
	enginetest.SessionSQL(t, s, "DECLARE c CURSOR FOR SELECT i FROM (SELECT i FROM unit_rows) d")
	c := core.PayloadOf(s).Cursors.Entries["c"]
	scan := exec.CursorSimpleScan(core.CursorRoot(c), c.Source)
	if scan == nil || scan.View == nil || scan.Ref.Address != core.CursorLocks(c).Leaves[0].Leaf.Ref.Address {
		t.Fatal("transparent derived query loses physical scan")
	}
	cursorUnitBatch(t, s, "FETCH FORWARD 1 FROM c", [][]driver.Value{{int64(1)}})
	if got := exec.CursorOccurrenceVersion(c.CurrentSource, c.CurrentIndex, scan.Identity.Occurrence, core.CursorLocks(c)); got.Row == 0 {
		t.Fatal("unlocked derived lineage lost identity")
	}
	for _, node := range []plan.Node{&plan.SortNode{Child: core.CursorRoot(c)}, &plan.AggregateNode{Child: core.CursorRoot(c)}, &plan.JoinNode{}, &plan.SetNode{}, &plan.DistinctNode{}, &plan.SingletonNode{}} {
		if exec.CursorSimpleScan(node, c.Source) != nil {
			t.Fatalf("identity-losing %T accepted", node)
		}
	}
	for _, entry := range core.CursorLocks(c).Leaves {
		if entry.Mark.Mode != 0 {
			t.Fatal("unlocked lineage acquired rowmark authority")
		}
	}
}

func TestDeleteCurrentOfPublication(t *testing.T) {
	s := cursorUnitSetup(t)
	enginetest.SessionSQL(t, s, "DECLARE c CURSOR FOR SELECT i FROM unit_rows WHERE i=1 FOR UPDATE")
	cursorUnitBatch(t, s, "FETCH FORWARD 1 FROM c", [][]driver.Value{{int64(1)}})
	enginetest.SessionSQL(t, s, "INSERT INTO unit_rows VALUES(4)")
	enginetest.SessionSQL(t, s, "SAVEPOINT recover")
	cursor := core.PayloadOf(s).Cursors.Entries["c"]
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	op, err := s.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	scope, err := core.EngineOf(s).StartStatement(op)
	if err != nil {
		op.Done()
		t.Fatal(err)
	}
	result, err := scope.Execute(enginetest.Statement(t, "DELETE FROM unit_rows WHERE CURRENT OF c RETURNING i"), 0, nil)
	if result.Rows != nil {
		defer result.Rows.Close()
	}
	if err != nil || result.Count != 1 || core.ScopeSessionCompleted(scope) || len(scope.Stage.Deletes) == 0 {
		scope.Finish(context.Canceled)
		op.Done()
		t.Fatal("positioned DELETE bypasses ordinary write staging", result, err)
	}
	if len(s.Transactions.Deletes) != 0 {
		scope.Finish(context.Canceled)
		op.Done()
		t.Fatal("Execute prematurely publishes deletion")
	}
	cancel()
	err = scope.Finish(nil)
	op.Done()
	if !errors.Is(err, context.Canceled) || len(s.Transactions.Deletes) != 0 {
		t.Fatal("canceled Finish published private deletion", err)
	}
	enginetest.SessionSQL(t, s, "ROLLBACK TO recover")
	if core.PayloadOf(s).Cursors.Entries["c"] != cursor || cursor.Place != exec.CursorOn || core.CursorAuthority(cursor).Host != nil {
		t.Fatal("mutation cancellation failed healthy cursor")
	}
	enginetest.TransactionRows(t, s, "SELECT i FROM unit_rows ORDER BY i", 1, 2, 3, 4)
	enginetest.DeleteCount(t, s, "DELETE FROM unit_rows WHERE CURRENT OF c", 1)
	enginetest.TransactionRows(t, s, "SELECT i FROM unit_rows ORDER BY i", 2, 3, 4)
}

func TestDeleteCurrentOfArbitration(t *testing.T) {
	e := engine.New()
	holder := enginetest.StartSession(t, e, nil)
	worker := enginetest.StartSession(t, e, nil)
	enginetest.SessionSQL(t, worker, "CREATE TABLE t(v INT)")
	enginetest.SessionSQL(t, worker, "INSERT INTO t VALUES(7),(7)")
	enginetest.SessionSQL(t, worker, "BEGIN")
	enginetest.SessionSQL(t, worker, "DECLARE c CURSOR FOR SELECT 99 FROM t")
	cursorUnitBatch(t, worker, "FETCH FORWARD 1 FROM c", [][]driver.Value{{int64(99)}})
	cursor := core.PayloadOf(worker).Cursors.Entries["c"]
	identity := exec.CursorOccurrenceVersion(cursor.CurrentSource, cursor.CurrentIndex, 0, core.CursorLocks(cursor))
	tx := enginetest.TransactionBegin(t, holder)
	enginetest.DeleteCount(t, holder, "DELETE FROM t WHERE v=7", 2)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := deleteAsync(t, worker, ctx, "DELETE FROM t WHERE CURRENT OF c")
	joined := false
	defer func() {
		cancel()
		if !joined {
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Error("positioned waiter did not join")
			}
		}
	}()
	enginetest.LockPending(t, e, 1)
	ref := enginetest.CatalogRef(t, e, e.CatalogRead(), "t")
	lockState := e.Locks.Inspect()
	entry := lockState.Resources[lock.Resource{ObjectRef: ref, Row: identity.Row}]
	queued := entry != nil && len(entry.Pending) == 1 && entry.Pending[0].Ticket == worker.Transactions.Ticket && entry.Pending[0].Mode == lock.ForUpdate
	if !queued {
		t.Fatal("positioned DELETE did not wait on exact captured duplicate identity")
	}
	enginetest.TransactionEnd(t, holder, tx, false)
	deleteAwait(t, done, 1, nil)
	joined = true
	if !reflect.DeepEqual(enginetest.Tuples(enginetest.SessionSQL(t, worker, "SELECT v FROM t")), [][]driver.Value{{int64(7)}}) {
		t.Fatal("arbitration deleted equal substitute")
	}
}

func TestDeleteCurrentOfLifetime(t *testing.T) {
	s := cursorUnitSetup(t)
	enginetest.SessionSQL(t, s, "DECLARE c CURSOR FOR SELECT FROM unit_rows FOR UPDATE")
	cursorUnitBatch(t, s, "FETCH FORWARD 1 FROM c", [][]driver.Value{{}})
	old := core.PayloadOf(s).Cursors.Entries["c"]
	if old.CurrentSource == nil {
		t.Fatal("zero-width result lost identity")
	}
	enginetest.SessionSQL(t, s, "SAVEPOINT keep")
	enginetest.DeleteCount(t, s, "DELETE FROM unit_rows WHERE CURRENT OF c", 1)
	enginetest.SessionSQL(t, s, "ROLLBACK TO keep")
	if core.PayloadOf(s).Cursors.Entries["c"] != old || old.CurrentSource == nil {
		t.Fatal("rollback rewinds or discards older current identity")
	}
	enginetest.SessionSQL(t, s, "CLOSE c")
	if old.CurrentSource != nil || old.Source != nil || core.CursorAuthority(old).Host != nil {
		t.Fatal("dispose retains execution authority")
	}
	enginetest.SessionSQL(t, s, "DECLARE c CURSOR FOR SELECT i FROM unit_rows")
	fresh := core.PayloadOf(s).Cursors.Entries["c"]
	if fresh == old || fresh.CurrentSource != nil || fresh.Place != exec.CursorBefore {
		t.Fatal("name incarnation inherited current identity")
	}
	enginetest.SessionSQL(t, s, "ROLLBACK")
	if len(core.PayloadOf(s).Cursors.Entries) != 0 || fresh.CurrentSource != nil {
		t.Fatal("transaction end retained cursor")
	}
}

func TestDeleteCurrentOfJoinIdentityRetention(t *testing.T) {
	for _, tc := range []struct {
		name, setup, query string
		join, marked       bool
	}{
		{"unmarked_join", "", "SELECT a.i FROM unit_rows a JOIN unit_rows b ON a.i=b.i", true, false},
		{"unmarked_derived_join", "", "SELECT i FROM (SELECT a.i FROM unit_rows a JOIN unit_rows b ON a.i=b.i) d", true, false},
		{"unmarked_view_join", "CREATE VIEW joined AS SELECT a.i FROM unit_rows a JOIN unit_rows b ON a.i=b.i", "SELECT i FROM joined", true, false},
		{"marked_join", "", "SELECT a.i FROM unit_rows a JOIN unit_rows b ON a.i=b.i FOR UPDATE OF a", true, true},
		{"marked_descendant_derived_join", "CREATE VIEW marked AS SELECT i FROM unit_rows FOR UPDATE", "SELECT i FROM (SELECT a.i FROM marked a JOIN unit_rows b ON a.i=b.i) d", true, true},
		{"marked_descendant_view_join", "CREATE VIEW marked AS SELECT a.i FROM unit_rows a JOIN unit_rows b ON a.i=b.i FOR UPDATE OF a", "SELECT i FROM marked", true, true},
		{"unmarked_derived_scan", "", "SELECT i FROM (SELECT i FROM unit_rows) d", false, false},
		{"unmarked_view_scan", "CREATE VIEW visible AS SELECT i FROM unit_rows", "SELECT i FROM visible", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := enginetest.StartSession(t, engine.New(), nil)
			enginetest.SessionSQL(t, s, "CREATE TABLE unit_rows(i INT NOT NULL)")
			enginetest.SessionSQL(t, s, "INSERT INTO unit_rows VALUES(1),(2),(3)")
			if tc.setup != "" {
				enginetest.SessionSQL(t, s, tc.setup)
			}
			enginetest.SessionSQL(t, s, "BEGIN")
			enginetest.SessionSQL(t, s, "DECLARE c CURSOR FOR "+tc.query)
			c := core.PayloadOf(s).Cursors.Entries["c"]
			if core.CursorLocks(c) == nil || core.CursorLocks(c).RowMarked() != tc.marked || core.CursorState(c).Locking != tc.marked {
				t.Fatal("identity manifest changed semantic rowmark requirement")
			}
			cursorUnitBatch(t, s, "FETCH FORWARD 2 FROM c", [][]driver.Value{{int64(1)}, {int64(2)}})
			source := c.CurrentSource
			for source != nil {
				if source.Input != nil {
					source = source.Input
				} else if source.Lineage != nil {
					source = source.Lineage.Stage
				} else {
					break
				}
			}
			if source == nil || core.CursorAuthority(c).Host != nil || c.Place != exec.CursorOn {
				t.Fatal("FETCH lost retained lineage or retained admission")
			}
			if tc.join {
				if source.Kind != exec.SourceMaterialized || source.Flat.Width != 2 || source.Flat.Count != 2 {
					t.Fatal("bounded FETCH did not retain the actual two-row join frontier")
				}
				if tc.marked {
					if len(source.Identity.Occurrences) != 2 || len(source.Identity.Provenance) != 4 || len(source.Identity.Versions) != 4 ||
						len(source.Join.Pairs) != 2 || source.Join.Left == nil || source.Join.Right == nil {
						t.Fatal("actual rowmarks lost effective-version/recheck provenance")
					}
				} else {
					if source.Identity.Occurrences != nil || source.Identity.Provenance != nil || source.Identity.Versions != nil ||
						source.Identity.VersionValid != nil || source.Join.Pairs != nil || source.Join.Left != nil || source.Join.Right != nil {
						t.Fatal("identity-only cursor allocated ineligible join caches")
					}
					cursorUnitBatch(t, s, "FETCH ALL FROM c", [][]driver.Value{{int64(3)}})
					cursorUnitError(t, s, "DELETE FROM unit_rows WHERE CURRENT OF c", "24000",
						`cursor "c" is not a simply updatable scan of table "unit_rows"`)
					return
				}
			}
			occurrence := -1
			if tc.marked {
				for i, leaf := range core.CursorLocks(c).Leaves {
					if leaf.Mark.Mode != 0 {
						if occurrence != -1 {
							t.Fatal("fixture has ambiguous physical rowmarks")
						}
						occurrence = i
					}
				}
			} else {
				scan := exec.CursorSimpleScan(core.CursorRoot(c), c.Source)
				if scan == nil {
					t.Fatal("identity-only transparent scan lost eligibility")
				}
				occurrence = scan.Identity.Occurrence
			}
			if occurrence < 0 {
				t.Fatal("physical target occurrence missing")
			}
			leaf := core.CursorLocks(c).Leaves[occurrence]
			row := exec.CursorOccurrenceVersion(c.CurrentSource, c.CurrentIndex, occurrence, core.CursorLocks(c))
			core.EngineOf(s).Mu.Lock()
			want := core.EngineOf(s).Storage.Relations[leaf.Leaf.Ref.Address].Versions[1].Row
			core.EngineOf(s).Mu.Unlock()
			if row.Row != want {
				t.Fatal("retained lineage lost last-FETCH physical identity", row.Row, want)
			}
			enginetest.DeleteCount(t, s, "DELETE FROM unit_rows WHERE CURRENT OF c", 1)
			enginetest.TransactionRows(t, s, "SELECT i FROM unit_rows ORDER BY i", 1, 3)
		})
	}
}
