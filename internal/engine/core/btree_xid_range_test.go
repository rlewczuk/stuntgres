package core_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/statistics"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

func TestBtreeXIDRangeBounds(t *testing.T) {
	e := engine.New()
	xidRangeFixture(t, e,
		"CREATE TABLE xid_bounds (id int, k xid8)",
		`INSERT INTO xid_bounds VALUES (1,'1'),(4,'3'),(2,'2'),(7,NULL),
		 (5,'9223372036854775807'),(3,'2'),(6,'9223372036854775808'),(8,NULL)`,
	)
	for _, order := range []struct {
		clause string
		desc   bool
	}{
		{"ASC NULLS FIRST", false}, {"ASC NULLS LAST", false},
		{"DESC NULLS FIRST", true}, {"DESC NULLS LAST", true},
	} {
		t.Run(order.clause, func(t *testing.T) {
			enginetest.Run(t, e, "CREATE INDEX xid_bounds_idx ON xid_bounds(k "+order.clause+")")
			defer enginetest.Run(t, e, "DROP INDEX xid_bounds_idx")
			for _, tc := range []struct {
				predicate string
				asc, desc []int64
			}{
				{"k < '2'::xid8", []int64{1}, []int64{1}},
				{"'2'::xid8 > k", []int64{1}, []int64{1}},
				{"k <= '2'::xid8", []int64{1, 2, 3}, []int64{2, 3, 1}},
				{"k > '2'::xid8", []int64{4, 5, 6}, []int64{6, 5, 4}},
				{"k >= '2'::xid8", []int64{2, 3, 4, 5, 6}, []int64{6, 5, 4, 2, 3}},
				{"'2'::xid8 <= k", []int64{2, 3, 4, 5, 6}, []int64{6, 5, 4, 2, 3}},
				{"k >= '9223372036854775808'::xid8", []int64{6}, []int64{6}},
				{"k < '0'::xid8", nil, nil},
			} {
				t.Run(tc.predicate, func(t *testing.T) {
					q, source, release := bloomCapture(t, e, "SELECT id FROM xid_bounds WHERE "+tc.predicate)
					defer release()
					want := tc.asc
					if order.desc {
						want = tc.desc
					}
					xidRangeAssert(t, q, source, nil, "xid_bounds_idx", int64(len(want)), want)
				})
			}
		})
	}
}

func TestBtreeXIDRangeImplication(t *testing.T) {
	e := engine.New()
	xidRangeFixture(t, e,
		"CREATE TABLE xid_proof (id int, k xid8, other xid8)",
		"INSERT INTO xid_proof VALUES (1,'1','1'),(2,'3','1'),(3,'4','1'),(4,'9223372036854775808','1')",
		"CREATE INDEX xid_proof_idx ON xid_proof(k) WHERE k < '3'::xid8",
	)
	for _, tc := range []struct {
		predicate string
		index     string
		rows      int64
		ids       []int64
	}{
		{"k < '3'::xid8", "xid_proof_idx", 1, []int64{1}},
		{"'3'::xid8 > k", "xid_proof_idx", 1, []int64{1}},
		{"k <= '2'::xid8", "xid_proof_idx", 1, []int64{1}},
		{"k <= '3'::xid8", "", 4, []int64{1, 2}},
		{"k < '4'::xid8", "", 4, []int64{1, 2}},
		{"k > '3'::xid8", "", 4, []int64{3, 4}},
		{"other < '3'::xid8", "", 4, []int64{1, 2, 3, 4}},
	} {
		t.Run(tc.predicate, func(t *testing.T) {
			q, source, release := bloomCapture(t, e, "SELECT id FROM xid_proof WHERE "+tc.predicate)
			defer release()
			xidRangeAssert(t, q, source, nil, tc.index, tc.rows, tc.ids)
		})
	}
	t.Run("canonical parameter per invocation", func(t *testing.T) {
		q, source, release := bloomCapture(t, e, "SELECT id FROM xid_proof WHERE k < $1::xid8")
		defer release()
		for _, tc := range []struct {
			cutoff, index string
			rows          int64
			ids           []int64
		}{
			{"3", "xid_proof_idx", 1, []int64{1}},
			{"9223372036854775809", "", 4, []int64{1, 2, 3, 4}},
			{"3", "xid_proof_idx", 1, []int64{1}},
		} {
			xidRangeAssert(t, q, source, xidRangeArgs(t, e, tc.cutoff), tc.index, tc.rows, tc.ids)
		}
		typ, _ := e.CatalogRead().LookupType(sqltype.Xid8)
		xidRangeAssert(t, q, source, []sqltype.Value{sqltype.Null(typ)}, "", 4, nil)
		source.Authority.PreserveParameterDemand = true
		xidRangeAssert(t, q, source, xidRangeArgs(t, e, "3"), "", 4, []int64{1})
	})
	t.Run("bound routine mismatch", func(t *testing.T) {
		q, source, release := bloomCapture(t, e, "SELECT id FROM xid_proof WHERE k < '3'::xid8")
		defer release()
		if len(source.Heap.BtreeXIDIndexes) != 1 {
			t.Fatal("fixture lacks the partial root's search members")
		}
		filter := exec.HashQueryFilter(q.Root)
		comparison := filter.Predicate.(plan.ComparisonExpr)
		comparison.RoutineReference = source.Heap.BtreeXIDIndexes[0].Procedures[1]
		bad := *filter
		bad.Predicate = comparison
		project := *q.Root.(*plan.ProjectNode)
		project.Child = &bad
		xidRangeAssert(t, &plan.Query{Root: &project}, source, nil, "", 4, []int64{1})
	})
	xidRangeFixture(t, e,
		"DROP INDEX xid_proof_idx",
		"CREATE INDEX xid_proof_idx ON xid_proof(k) WHERE '3'::xid8 <= k",
	)
	for _, tc := range []struct {
		predicate, index string
		rows             int64
		ids              []int64
	}{
		{"k >= '3'::xid8", "xid_proof_idx", 3, []int64{2, 3, 4}},
		{"k > '3'::xid8", "xid_proof_idx", 2, []int64{3, 4}},
		{"k >= '4'::xid8", "xid_proof_idx", 2, []int64{3, 4}},
		{"k >= '2'::xid8", "", 4, []int64{2, 3, 4}},
	} {
		t.Run(tc.predicate, func(t *testing.T) {
			q, source, release := bloomCapture(t, e, "SELECT id FROM xid_proof WHERE "+tc.predicate)
			defer release()
			xidRangeAssert(t, q, source, nil, tc.index, tc.rows, tc.ids)
		})
	}
	t.Run("forced generic with an ordinary root", func(t *testing.T) {
		xidRangeFixture(t, e,
			"CREATE TABLE xid_proof_ordinary (id int, k xid8)",
			"INSERT INTO xid_proof_ordinary VALUES (1,'1'),(2,'3'),(3,'4'),(4,'9223372036854775808')",
			"CREATE INDEX xid_proof_ordinary_idx ON xid_proof_ordinary(k)",
		)
		q, source, release := bloomCapture(t, e, "SELECT id FROM xid_proof_ordinary WHERE k < $1::xid8")
		defer release()
		narrow := xidRangeArgs(t, e, "3")
		wide := xidRangeArgs(t, e, "9223372036854775809")
		source.Authority.PreserveParameterDemand = true
		xidRangeAssert(t, q, source, narrow, "", 4, []int64{1})
		xidRangeAssert(t, q, source, wide, "", 4, []int64{1, 2, 3, 4})
		source.Authority.PreserveParameterDemand = false
		xidRangeAssert(t, q, source, narrow, "xid_proof_ordinary_idx", 1, []int64{1})
		release()

		literal, literalSource, releaseLiteral := bloomCapture(t, e, "SELECT id FROM xid_proof_ordinary WHERE k < '3'::xid8")
		defer releaseLiteral()
		literalSource.Authority.PreserveParameterDemand = true
		xidRangeAssert(t, literal, literalSource, nil, "xid_proof_ordinary_idx", 1, []int64{1})
	})
}

func TestBtreeXIDRangeVisibility(t *testing.T) {
	e := engine.New()
	xidRangeFixture(t, e,
		"CREATE EXTENSION pg_surgery",
		"CREATE TABLE xid_versions (id int, k xid8)",
		"INSERT INTO xid_versions VALUES (1,'1'),(2,'4'),(3,'9'),(4,'2')",
		"CREATE INDEX xid_version_idx ON xid_versions(k DESC) WHERE k < '5'::xid8",
	)
	const selectSQL = "SELECT id FROM xid_versions WHERE k < '3'::xid8"
	address := enginetest.RoleTableRef(t, e, "xid_version_idx").Address
	oldRoot := e.Storage.IndexRoots[address]
	q, retained, closeRetained := bloomCapture(t, e, selectSQL)
	defer closeRetained()
	if len(retained.Heap.BtreeXIDIndexes) != 1 || retained.Heap.BtreeXIDIndexes[0].Root != oldRoot {
		t.Fatal("statement did not retain the published root")
	}
	enginetest.Run(t, e, "UPDATE xid_versions SET k = CASE id WHEN 1 THEN '9'::xid8 ELSE '2'::xid8 END WHERE id IN (1,2)")
	xidRangeAssert(t, q, retained, nil, "xid_version_idx", 2, []int64{4, 1})
	closeRetained()
	if retained.Heap.BtreeXIDIndexes != nil {
		t.Fatal("closed source kept its captured index authority")
	}

	// UPDATE copy-on-writes a new vector with the successor in the
	// predecessor's ordinal. DELETE instead ends its version in place,
	// leaving a genuine invisible slot in the freshly published vector.
	enginetest.Run(t, e, "DELETE FROM xid_versions WHERE id = 4")

	freshQ, fresh, closeFresh := bloomCapture(t, e, selectSQL)
	defer closeFresh()
	if len(fresh.Heap.BtreeXIDIndexes) != 1 {
		t.Fatal("current source has no range capture")
	}
	freshRoot := fresh.Heap.BtreeXIDIndexes[0].Root
	if freshRoot == oldRoot || freshRoot != e.Storage.IndexRoots[address] {
		t.Fatal("refreshed source did not capture the new publication")
	}
	xidRangeAssert(t, freshQ, fresh, nil, "xid_version_idx", 1, []int64{2})

	// Retain the exact version that DELETE ended. The current view must
	// skip it before consulting membership, which no longer contains it.
	deleted := oldRoot.Entries[len(oldRoot.Entries)-2]
	if deleted.Position >= len(fresh.Heap.Committed) || fresh.Heap.Committed[deleted.Position].Row != deleted.Row ||
		fresh.Heap.Committed[deleted.Position].Version != deleted.Version || slices.Contains(fresh.Heap.Visible, deleted.Position) {
		t.Fatal("fixture lacks an exact invisible deleted slot")
	}
	withDeleted := *freshRoot
	withDeleted.Entries = append(slices.Clone(freshRoot.Entries), deleted)
	fresh.Heap.BtreeXIDIndexes[0].Root = &withDeleted
	xidRangeAssert(t, freshQ, fresh, nil, "xid_version_idx", 1, []int64{2})

	// The other old entry's position now belongs to the same RowID but a
	// different, visible version. After seeing the real first candidate,
	// the stale trailing entry still requires fallback before any emission.
	stale := oldRoot.Entries[len(oldRoot.Entries)-1]
	if stale.Position >= len(fresh.Heap.Committed) || fresh.Heap.Committed[stale.Position].Row != stale.Row ||
		fresh.Heap.Committed[stale.Position].Version == stale.Version || !slices.Contains(fresh.Heap.Visible, stale.Position) {
		t.Fatal("fixture lacks the same-RowID visible replacement slot")
	}
	mismatched := *freshRoot
	mismatched.Entries = append(slices.Clone(freshRoot.Entries), stale)
	fresh.Heap.BtreeXIDIndexes[0].Root = &mismatched
	xidRangeAssert(t, freshQ, fresh, nil, "", 3, []int64{2})
	missingMembership := *freshRoot
	missingMembership.Membership = nil
	fresh.Heap.BtreeXIDIndexes[0].Root = &missingMembership
	xidRangeAssert(t, freshQ, fresh, nil, "", 3, []int64{2})
	fresh.Heap.BtreeXIDIndexes[0].Root = freshRoot

	t.Run("cancellation during bounded span", func(t *testing.T) {
		base, cancel := context.WithCancel(context.Background())
		defer cancel()
		ctx, seen := exec.Observe(base, false)
		stage, filter := xidRangeOpen(t, ctx, freshQ, fresh, nil)
		defer stage.Close()
		during := &bloomPhaseContext{cancelAtErrCheck: &cancelAtErrCheck{Context: ctx, cancel: cancel, at: 2}, phase: "occurrences"}
		frontier := e.Visibility.CommitSeq()
		_, present, err := stage.NextOccurrence(during)
		name, indexed := seen.BtreeRangeIndex(filter.Child)
		if present || !errors.Is(err, context.Canceled) || indexed || name != "" ||
			seen.Actual(filter.Child).Loops != 0 || e.Storage.IndexRoots[address] != freshRoot || e.Visibility.CommitSeq() != frontier {
			t.Fatalf("canceled span published result, access or storage: present=%v index=%q err=%v", present, name, err)
		}
	})
	closeFresh()

	t.Run("private and historical", func(t *testing.T) {
		s := enginetest.StartSession(t, e, nil)
		tx := enginetest.TransactionBegin(t, s)
		enginetest.SessionSQL(t, s, "SET TRANSACTION ISOLATION LEVEL REPEATABLE READ")
		pinned := enginetest.SessionSQL(t, s, selectSQL)
		pinned.Rows.Close()
		enginetest.Run(t, e, "UPDATE xid_versions SET k = '9' WHERE id = 2")
		enginetest.SessionSQL(t, s, "INSERT INTO xid_versions VALUES (5, '1')")
		op := enginetest.TransactionOperation(t, s)
		q, source, release := enginetest.HashCaptureQuery(t, e, op, selectSQL)
		if len(source.Heap.BtreeXIDIndexes) != 0 || source.View.Data().FrontierAt(source.Ref.Address) >= e.Visibility.CommitSeq() {
			t.Fatal("private historical view borrowed the live B-tree")
		}
		xidRangeAssert(t, q, source, nil, "", 4, []int64{2, 5})
		release()
		op.Done()
		enginetest.TransactionEnd(t, s, tx, false)
	})
	t.Run("heap repair revives an unindexed version", func(t *testing.T) {
		block, offset, err := storage.LogicalTID(stale.Version)
		if err != nil {
			t.Fatal(err)
		}
		enginetest.Run(t, e, fmt.Sprintf("SELECT heap_force_freeze('xid_versions'::regclass, ARRAY['(%d,%d)'::tid])", block, offset))
		q, source, release := bloomCapture(t, e, selectSQL)
		defer release()
		if source.Heap.Headers == nil || source.Heap.Headers.Stamp == 0 || len(source.Heap.BtreeXIDIndexes) != 0 {
			t.Fatal("repair-stamped heap borrowed ordinary index coverage")
		}
		xidRangeAssert(t, q, source, nil, "", 4, []int64{1})
	})
}

func TestBtreeXIDRangeObservation(t *testing.T) {
	e := engine.New()
	xidRangeFixture(t, e,
		"CREATE TABLE xid_actual (id int, k xid8)",
		"INSERT INTO xid_actual VALUES (1,'1'),(4,'2'),(2,'8'),(3,NULL)",
		"CREATE INDEX xid_actual_idx ON xid_actual(k) WHERE k < '5'::xid8",
	)
	q, source, release := bloomCapture(t, e, "SELECT id FROM xid_actual WHERE k < $1::xid8")
	defer release()
	ctx, seen := exec.Observe(context.Background(), false)
	unpulled, filter := xidRangeOpen(t, ctx, q, source, xidRangeArgs(t, e, "2"))
	unpulled.Close()
	if actual := seen.Actual(filter.Child); actual.Loops != 0 || actual.Rows != 0 {
		t.Fatalf("unpulled source entered: %+v", actual)
	}
	if name, ok := seen.BtreeRangeIndex(filter.Child); ok || name != "" {
		t.Fatalf("unpulled source advertised %q", name)
	}
	miss, _ := xidRangeOpen(t, ctx, q, source, xidRangeArgs(t, e, "0"))
	if got := xidRangeDrain(t, ctx, &miss); len(got) != 0 {
		t.Fatalf("empty range returned %v", got)
	}
	miss.Close()
	if name, ok := seen.BtreeRangeIndex(filter.Child); !ok || name != "xid_actual_idx" || seen.Actual(filter.Child).Loops != 1 || seen.Actual(filter.Child).Rows != 0 {
		t.Fatalf("entered empty range lost its index fact: %q %+v", name, seen.Actual(filter.Child))
	}
	if name, ok := seen.BtreeRangeIndex(filter); ok || name != "" {
		t.Fatalf("filter itself advertised %q", name)
	}
	hit, _ := xidRangeOpen(t, ctx, q, source, xidRangeArgs(t, e, "3"))
	ordinal, present, err := hit.NextOccurrence(ctx)
	if err != nil || !present {
		t.Fatalf("range did not return its first occurrence: %v", err)
	}
	if id, _ := hit.Source.Row(hit.Index(ordinal))[0].Integer(); id != 1 {
		t.Fatalf("first candidate has id %d, want 1", id)
	}
	if changed, err := hit.Rewind(ctx); err != nil || changed {
		t.Fatalf("stable range lost retained rows: changed=%v err=%v", changed, err)
	}
	if ordinal, present, err := hit.NextOccurrence(ctx); err != nil || !present || ordinal != 0 {
		t.Fatalf("cached occurrence did not replay: ordinal=%d present=%v err=%v", ordinal, present, err)
	}
	hit.Close()
	if name, ok := seen.BtreeRangeIndex(filter.Child); !ok || name != "xid_actual_idx" || seen.Actual(filter.Child).Loops != 2 || seen.Actual(filter.Child).Rows != 1 {
		t.Fatalf("cached replay repeated a physical fetch or changed access: %q %+v", name, seen.Actual(filter.Child))
	}
	heap, _ := xidRangeOpen(t, ctx, q, source, xidRangeArgs(t, e, "9"))
	if got := xidRangeDrain(t, ctx, &heap); !slices.Equal(got, []int64{1, 4, 2}) {
		t.Fatalf("heap fallback returned %v", got)
	}
	heap.Close()
	if name, ok := seen.BtreeRangeIndex(filter.Child); ok || name != "" || seen.Actual(filter.Child).Loops != 3 || seen.Actual(filter.Child).Rows != 5 {
		t.Fatalf("mixed paths reported uniform access or lost work: %q %+v", name, seen.Actual(filter.Child))
	}
}

func TestBtreeXIDRangeIndexMonitoring(t *testing.T) {
	e := engine.New()
	xidRangeFixture(t, e,
		"CREATE EXTENSION pg_surgery",
		"CREATE TABLE xid_monitor (id int, k xid8)",
		"INSERT INTO xid_monitor VALUES (1,'1'),(2,'2'),(3,'9')",
		"CREATE INDEX xid_monitor_idx ON xid_monitor(k)",
	)
	key := statistics.Key{Object: enginetest.RoleTableRef(t, e, "xid_monitor_idx")}
	root := e.Storage.IndexRoots[key.Object.Address]
	if root == nil || len(root.Entries) != 3 {
		t.Fatal("fixture lacks the published XID index entries")
	}
	killed := root.Entries[1]
	block, offset, err := storage.LogicalTID(killed.Version)
	if err != nil {
		t.Fatal(err)
	}
	enginetest.Run(t, e, fmt.Sprintf("SELECT heap_force_kill('xid_monitor'::regclass, ARRAY['(%d,%d)'::tid])", block, offset))
	indexStatsWant(t, e, key, 0, 0, 0)

	s := enginetest.StartSession(t, e, nil)
	statsFunctionExec(t, s, "SET enable_seqscan=off", "SET track_counts=on")
	q, source, release := indexStatsCapture(t, e, s, "SELECT id FROM xid_monitor WHERE k < '3'::xid8")
	defer release()
	if e.Storage.IndexRoots[key.Object.Address] != root || len(source.Heap.BtreeXIDIndexes) != 1 ||
		source.Heap.BtreeXIDIndexes[0].Root != root || source.Heap.Headers == nil || source.Heap.Headers.Stamp != 0 ||
		source.Heap.Headers.Header(killed.Version).Slot != storage.HeapSlotDead {
		t.Fatal("heap kill did not preserve the eligible root and mark the exact version dead")
	}
	row := source.Heap.Committed[killed.Position]
	id, _ := row.Values[0].Integer()
	if row.Row != killed.Row || row.Version != killed.Version || id != 2 || slices.Contains(source.Heap.Visible, killed.Position) {
		t.Fatal("fixture lacks the exact indexed but invisible version of row 2")
	}
	xidRangeAssert(t, q, source, nil, "xid_monitor_idx", 1, []int64{1})
	release()

	// A fallback on the very same cutoff must not publish another search,
	// entry read or index fetch when its heap path produces the same result.
	generic, fallback, releaseFallback := indexStatsCapture(t, e, s, "SELECT id FROM xid_monitor WHERE k < $1::xid8")
	defer releaseFallback()
	fallback.Authority.PreserveParameterDemand = true
	xidRangeAssert(t, generic, fallback, xidRangeArgs(t, e, "3"), "", 2, []int64{1})
	releaseFallback()
	statsFunctionRetire(t, s)
	indexStatsWant(t, e, key, 1, 2, 1)
}

func TestBtreeXIDNonleadingReadLease(t *testing.T) {
	for _, tc := range []struct {
		seqscan string
		want    int64
	}{
		{seqscan: "on", want: 1},
		{seqscan: "off", want: 0},
	} {
		t.Run("seqscan_"+tc.seqscan, func(t *testing.T) {
			e := engine.New()
			xidRangeFixture(t, e,
				"CREATE TABLE xid_nonleading (id int, namespace text, k xid8)",
				"INSERT INTO xid_nonleading VALUES (1,'a','1'),(2,'b','3')",
				"CREATE INDEX xid_nonleading_idx ON xid_nonleading(namespace, k)",
			)
			ref := enginetest.RoleTableRef(t, e, "xid_nonleading")
			s := enginetest.StartSession(t, e, nil)
			statsFunctionExec(t, s, "SET track_counts=on", "SET enable_seqscan="+tc.seqscan)
			capture := bufferUnitCapture(t, e, s, "SELECT id FROM xid_nonleading WHERE k < '3'::xid8")
			blocksUnitScope(t, e, capture.scope, ref, 0)
			_, stage := blocksUnitOpen(t, capture)
			defer stage.Close()
			blocksUnitScope(t, e, capture.scope, ref, tc.want)
		})
	}
}

func xidRangeFixture(t *testing.T, e *core.Engine, statements ...string) {
	t.Helper()
	for _, sql := range statements {
		enginetest.Run(t, e, sql)
	}
}

func xidRangeArgs(t *testing.T, e *core.Engine, cutoff string) []sqltype.Value {
	t.Helper()
	typ, _ := e.CatalogRead().LookupType(sqltype.Xid8)
	value, err := typ.Input(context.Background(), cutoff, -1)
	if err != nil {
		t.Fatal(err)
	}
	return []sqltype.Value{value}
}

func xidRangeOpen(t *testing.T, ctx context.Context, q *plan.Query, source *exec.Source, args []sqltype.Value) (exec.Stage, *plan.FilterNode) {
	t.Helper()
	filter := exec.HashQueryFilter(q.Root)
	state := &exec.State{Source: source, Parameters: args, Frame: q.Root.(*plan.ProjectNode).Frame, Retain: true}
	stage, err := exec.OpenNode(ctx, state, filter)
	if err != nil {
		t.Fatal(err)
	}
	return stage, filter
}

func xidRangeDrain(t *testing.T, ctx context.Context, stage *exec.Stage) []int64 {
	t.Helper()
	if err := stage.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	var got []int64
	for i := range stage.Count() {
		id, _ := stage.Source.Row(stage.Index(i))[0].Integer()
		got = append(got, id)
	}
	return got
}

func xidRangeAssert(t *testing.T, q *plan.Query, source *exec.Source, args []sqltype.Value, indexName string, sourceRows int64, want []int64) {
	t.Helper()
	ctx, seen := exec.Observe(context.Background(), false)
	stage, filter := xidRangeOpen(t, ctx, q, source, args)
	defer stage.Close()
	if got := xidRangeDrain(t, ctx, &stage); !slices.Equal(got, want) {
		t.Fatalf("candidate output %v, want %v", got, want)
	}
	name, ok := seen.BtreeRangeIndex(filter.Child)
	actual := seen.Actual(filter.Child)
	if name != indexName || ok != (indexName != "") || actual.Loops != 1 || actual.Rows != sourceRows {
		t.Fatalf("source access %q (%t), work %+v; want %q and %d rows in one loop", name, ok, actual, indexName, sourceRows)
	}
}
