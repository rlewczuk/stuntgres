package core_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/statistics"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

func TestBtreeGiSTScalarCandidates(t *testing.T) {
	e := engine.New()
	for _, ddl := range []string{
		"CREATE EXTENSION btree_gist",
		"CREATE EXTENSION tsm_system_rows",
		"CREATE TABLE gist_scalar_rows(id int, s smallint, i int, l bigint, f real, d float8, n numeric, b bool)",
		`INSERT INTO gist_scalar_rows VALUES
		 (1,-32768,-2147483648,9007199254740992,'-Infinity','-Infinity','-Infinity',false),
		 (2,0,0,9007199254740993,'-0','-0','0.0',false),
		 (3,0,0,9007199254740993,'0','0','0.00',true),
		 (4,32767,2147483647,9007199254740994,'NaN','NaN','NaN',true),
		 (5,NULL,NULL,NULL,NULL,NULL,NULL,NULL),
		 (6,-1,-1,9223372036854775807,'Infinity','Infinity','0.0000000000000000001',false)`,
		"CREATE INDEX gist_scalar_idx ON gist_scalar_rows USING gist(s,i,l,f,d,n,b)",
	} {
		enginetest.Run(t, e, ddl)
	}
	index := enginetest.RoleTableRef(t, e, "gist_scalar_idx").Address
	root := e.Storage.IndexRoots[index]
	if root == nil || len(root.Entries) != 6 {
		t.Fatal("missing actual seven-key index membership")
	}
	t.Run("eager admission and retained portal", testBtreeGiSTEagerAndPortal)
	t.Run("per-member eligibility", func(t *testing.T) {
		testBtreeGiSTMemberAvailability(t, e, index, root)
	})
	for _, tc := range []struct {
		column string
		typ    sqltype.ID
		input  string
		want   [6][]int64
	}{
		{"s", sqltype.Int2, "0", [6][]int64{{1, 6}, {1, 2, 3, 6}, {2, 3}, {2, 3, 4}, {4}, {1, 4, 6}}},
		{"i", sqltype.Int4, "0", [6][]int64{{1, 6}, {1, 2, 3, 6}, {2, 3}, {2, 3, 4}, {4}, {1, 4, 6}}},
		{"l", sqltype.Int8, "9007199254740993", [6][]int64{{1}, {1, 2, 3}, {2, 3}, {2, 3, 4, 6}, {4, 6}, {1, 4, 6}}},
		{"f", sqltype.Float4, "-0", [6][]int64{{1}, {1, 2, 3}, {2, 3}, {2, 3, 4, 6}, {4, 6}, {1, 4, 6}}},
		{"d", sqltype.Float8, "NaN", [6][]int64{{1, 2, 3, 6}, {1, 2, 3, 4, 6}, {4}, {4}, nil, {1, 2, 3, 6}}},
		{"n", sqltype.Numeric, "0", [6][]int64{{1}, {1, 2, 3}, {2, 3}, {2, 3, 4, 6}, {4, 6}, {1, 4, 6}}},
		{"b", sqltype.Bool, "false", [6][]int64{nil, {1, 2, 6}, {1, 2, 6}, {1, 2, 3, 4, 6}, {3, 4}, {3, 4}}},
	} {
		t.Run(tc.column, func(t *testing.T) {
			typ, ok := e.CatalogRead().LookupType(tc.typ)
			if !ok {
				t.Fatal("missing probe type", tc.typ)
			}
			probe, err := typ.Input(context.Background(), tc.input, -1)
			if err != nil {
				t.Fatal(err)
			}
			for strategy, op := range []string{"<", "<=", "=", ">=", ">", "<>"} {
				t.Run(fmt.Sprint(strategy+1), func(t *testing.T) {
					q, source, end := bloomCapture(t, e, "SELECT id FROM gist_scalar_rows WHERE "+tc.column+op+"$1")
					defer end()
					if len(source.BtreeGiSTIndexes) != 1 || source.BtreeGiSTIndexes[0].Root != root {
						t.Fatal("capture did not borrow the published index root", source.BtreeGiSTIndexes)
					}
					stage := hashFilterStage(t, q, source, []sqltype.Value{probe})
					defer stage.Close()
					assertBtreeGiSTCandidates(t, &stage, source, root, tc.want[strategy])
				})
			}
		})
	}

	t.Run("literal reversal, NULL, and empty", func(t *testing.T) {
		for _, tc := range []struct {
			predicate string
			want      []int64
		}{{"0 > i", []int64{1, 6}}, {"i OPERATOR(pg_catalog.<>) 0", []int64{1, 4, 6}}, {"i = NULL", nil}, {"i = 8", nil}} {
			q, source, end := bloomCapture(t, e, "SELECT id FROM gist_scalar_rows WHERE "+tc.predicate)
			stage := hashFilterStage(t, q, source, nil)
			assertBtreeGiSTCandidates(t, &stage, source, root, tc.want)
			stage.Close()
			end()
		}
		q, source, end := bloomCapture(t, e, "SELECT id FROM gist_scalar_rows WHERE i=$1")
		defer end()
		stage := hashFilterStage(t, q, source, []sqltype.Value{sqltype.Null(source.View.Catalog().MustRelation(source.Ref.Address).Columns[2].Usage.Type)})
		defer stage.Close()
		assertBtreeGiSTCandidates(t, &stage, source, root, nil)
	})

	t.Run("ordinary limit and explain", func(t *testing.T) {
		s := enginetest.StartSession(t, e, nil)
		enginetest.SessionSQL(t, s, "SET enable_seqscan=off")
		const query = "SELECT id FROM gist_scalar_rows WHERE 0>=i ORDER BY id DESC LIMIT 2"
		assertBtreeGiSTExplain(t, s, query)
		rows := enginetest.Tuples(enginetest.PlannerCostCommand(t, s, query))
		if len(rows) != 2 || rows[0][0] != int64(6) || rows[1][0] != int64(3) {
			t.Fatal("actual ORDER BY and LIMIT lost the selected rows", rows)
		}
	})

	t.Run("empty published root", func(t *testing.T) {
		enginetest.Run(t, e, "CREATE TABLE gist_scalar_empty(id int)")
		enginetest.Run(t, e, "CREATE INDEX gist_scalar_empty_idx ON gist_scalar_empty USING gist(id)")
		empty := e.Storage.IndexRoots[enginetest.RoleTableRef(t, e, "gist_scalar_empty_idx").Address]
		if empty == nil || len(empty.Entries) != 0 {
			t.Fatal("expected a real empty published index")
		}
		q, source, end := bloomCapture(t, e, "SELECT id FROM gist_scalar_empty WHERE id>0")
		defer end()
		stage := hashFilterStage(t, q, source, nil)
		defer stage.Close()
		assertBtreeGiSTCandidates(t, &stage, source, empty, nil)
	})

	t.Run("stale and incomplete root fallback", func(t *testing.T) {
		replace := func(next *storage.IndexRoot) {
			e.Mu.Lock()
			defer e.Mu.Unlock()
			if next == nil {
				delete(e.Storage.IndexRoots, index)
			} else {
				e.Storage.IndexRoots[index] = next
			}
		}
		defer replace(root)
		truncated := *root
		truncated.Entries = truncated.Entries[:len(truncated.Entries)-1]
		stale := *root
		stale.Entries = slices.Clone(root.Entries)
		stale.Entries[len(stale.Entries)-1].Version++
		duplicate := *root
		duplicate.Entries = append(slices.Clone(root.Entries), root.Entries[0])
		partial := *root
		partial.Membership = map[ids.RowID]ids.VersionID{}
		for _, next := range []*storage.IndexRoot{nil, &truncated, &stale, &duplicate, &partial} {
			replace(next)
			q, source, end := bloomCapture(t, e, "SELECT id FROM gist_scalar_rows WHERE i<>0")
			stage := hashFilterStage(t, q, source, nil)
			if stage.HashCandidates != nil {
				t.Fatal("incomplete or stale root supplied partial candidates")
			}
			assertBtreeGiSTFilterRows(t, &stage, []int64{1, 4, 6})
			stage.Close()
			end()
		}
		// Entries are logical membership, not physically ordered by key or
		// child ordinal. The same actual entries remain usable in any order.
		unordered := *root
		unordered.Entries = slices.Clone(root.Entries)
		slices.Reverse(unordered.Entries)
		replace(&unordered)
		q, source, end := bloomCapture(t, e, "SELECT id FROM gist_scalar_rows WHERE i<=0")
		defer end()
		stage := hashFilterStage(t, q, source, nil)
		defer stage.Close()
		assertBtreeGiSTCandidates(t, &stage, source, &unordered, []int64{1, 2, 3, 6})
	})

	t.Run("unsafe shapes and disabled method", func(t *testing.T) {
		for _, sql := range []string{
			"SELECT id FROM gist_scalar_rows WHERE i=0 OR b",
			"SELECT id FROM gist_scalar_rows WHERE i=0 AND b",
			"SELECT id FROM gist_scalar_rows WHERE i IS NULL",
			"SELECT id FROM gist_scalar_rows WHERE i = 0::bigint",
			"SELECT id FROM gist_scalar_rows WHERE i = 0 FOR UPDATE",
			"SELECT id FROM gist_scalar_rows TABLESAMPLE system_rows(6) WHERE i = 0",
		} {
			q, source, end := bloomCapture(t, e, sql)
			exec.AdmitScan(q.Root, source)
			if source.Planner.ScanDecision.Method == plan.BtreeGiSTCandidates {
				t.Fatal("unsafe query shape admitted", sql)
			}
			end()
		}
		s := enginetest.StartSession(t, e, nil)
		enginetest.SessionSQL(t, s, "SET enable_seqscan=off")
		enginetest.SessionSQL(t, s, "SET enable_indexscan=off")
		op, _, err := s.AcquireCommand(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		defer op.Done()
		q, source, end := enginetest.HashCaptureQuery(t, e, op, "SELECT id FROM gist_scalar_rows WHERE i=0")
		defer end()
		stage := hashFilterStage(t, q, source, nil)
		defer stage.Close()
		if stage.HashCandidates != nil || source.Planner.ScanDecision.Method != plan.FullScan {
			t.Fatal("indexscan setting did not disable GiST membership")
		}
		assertBtreeGiSTFilterRows(t, &stage, []int64{2, 3})
	})

	t.Run("cancellation and detached candidate ordinals", func(t *testing.T) {
		q, source, end := bloomCapture(t, e, "SELECT id FROM gist_scalar_rows WHERE i<=0")
		defer end()
		filter := exec.HashQueryFilter(q.Root)
		exec.AdmitScan(q.Root, source)
		state := &exec.State{Source: source, HashFilter: filter, Frame: q.Root.(*plan.ProjectNode).Frame, Retain: true}
		base, cancel := context.WithCancel(context.Background())
		defer cancel()
		during := &bloomPhaseContext{cancelAtErrCheck: &cancelAtErrCheck{Context: base, cancel: cancel, at: 4}, phase: "btreeGiSTOccurrences"}
		failed, err := exec.OpenNode(during, state, filter)
		if !errors.Is(err, context.Canceled) || failed.HashCandidates != nil || failed.Source != nil {
			t.Fatal("interrupted membership walk produced a partial stage", err)
		}
		first, err := exec.OpenNode(context.Background(), state, filter)
		if err != nil || first.HashCandidates == nil || len(first.HashCandidates.Occurrences) != 4 {
			t.Fatal("first real producer did not reopen", err)
		}
		defer first.Close()
		// Candidate ordinals are execution-owned; mutate one execution only.
		first.HashCandidates.Occurrences[0] = -1
		second, err := exec.OpenNode(context.Background(), state, filter)
		if err != nil {
			t.Fatal(err)
		}
		defer second.Close()
		assertBtreeGiSTCandidates(t, &second, source, root, []int64{1, 2, 3, 6})
		if changed, err := second.Rewind(context.Background()); changed || err != nil {
			t.Fatal("immutable child frontier changed on rewind", changed, err)
		}
		assertBtreeGiSTFilterRows(t, &second, []int64{1, 2, 3, 6})
	})

	t.Run("retained and current row versions", func(t *testing.T) {
		q, old, end := bloomCapture(t, e, "SELECT id FROM gist_scalar_rows WHERE i=0")
		defer end()
		enginetest.Run(t, e, "UPDATE gist_scalar_rows SET i=1 WHERE id=2")
		enginetest.Run(t, e, "DELETE FROM gist_scalar_rows WHERE id=3")
		enginetest.Run(t, e, "INSERT INTO gist_scalar_rows(id,i) VALUES(7,0)")
		stage := hashFilterStage(t, q, old, nil)
		defer stage.Close()
		assertBtreeGiSTCandidates(t, &stage, old, root, []int64{2, 3})
		current := e.Storage.IndexRoots[index]
		if current == root || current == nil {
			t.Fatal("writes did not publish replacement membership")
		}
		s := enginetest.StartSession(t, e, nil)
		enginetest.SessionSQL(t, s, "SET enable_seqscan=off")
		store := e.Storage.Relations[enginetest.RoleTableRef(t, e, "gist_scalar_rows").Address]
		if store == nil || store.Headers == nil || len(store.RepairedVersions()) != 0 {
			t.Fatal("DML did not publish ordinary heap headers")
		}
		assertBtreeGiSTExplain(t, s, "SELECT id FROM gist_scalar_rows WHERE 0>=i ORDER BY id DESC LIMIT 2")
		fresh, source, closeFresh := bloomCapture(t, e, "SELECT id FROM gist_scalar_rows WHERE i=0")
		defer closeFresh()
		latest := hashFilterStage(t, fresh, source, nil)
		defer latest.Close()
		assertBtreeGiSTCandidates(t, &latest, source, current, []int64{7})
	})

	t.Run("transaction overlay stays a scan", func(t *testing.T) {
		s := enginetest.StartSession(t, e, nil)
		enginetest.SessionSQL(t, s, "SET enable_seqscan=off")
		tx := enginetest.TransactionBegin(t, s)
		enginetest.SessionSQL(t, s, "INSERT INTO gist_scalar_rows(id,i) VALUES(8,0)")
		op := enginetest.TransactionOperation(t, s)
		q, source, closeSource := enginetest.HashCaptureQuery(t, e, op, "SELECT id FROM gist_scalar_rows WHERE i=0")
		stage := hashFilterStage(t, q, source, nil)
		if stage.HashCandidates != nil || len(source.BtreeGiSTIndexes) != 0 {
			t.Fatal("private rows acquired a published root")
		}
		assertBtreeGiSTFilterRows(t, &stage, []int64{7, 8})
		stage.Close()
		closeSource()
		op.Done()
		enginetest.TransactionEnd(t, s, tx, false)
	})
}

func testBtreeGiSTEagerAndPortal(t *testing.T) {
	e := engine.New()
	enginetest.Run(t, e, "CREATE EXTENSION btree_gist")
	enginetest.Run(t, e, "CREATE TABLE gist_eager(id int, i int)")
	enginetest.Run(t, e, "INSERT INTO gist_eager VALUES (1,-1),(2,0),(3,2),(4,NULL),(5,2),(6,0)")
	enginetest.Run(t, e, "CREATE INDEX gist_eager_idx ON gist_eager USING gist(i)")
	gist := statistics.Key{Object: enginetest.RoleTableRef(t, e, "gist_eager_idx")}
	const matching = "SELECT id FROM gist_eager WHERE i<>0"
	runEager := func(t *testing.T, query string, method plan.ScanMethod, workers int64, want []int64) {
		t.Helper()
		s := enginetest.StartSession(t, e, nil)
		statsFunctionExec(t, s, "SET enable_seqscan=off", "SET max_parallel_workers_per_gather=2",
			"SET parallel_setup_cost=0", "SET parallel_tuple_cost=0", "SET min_parallel_table_scan_size=0", "SET track_counts=on")
		before := statDatabaseRuntimeFact(e)
		result := enginetest.PlannerCostCommand(t, s, query)
		rows := result.Rows.(*exec.FinalRows)
		if rows.Source == nil || rows.Source.Planner.ScanDecision.Method != method {
			t.Fatal("eager projection did not retain heap data for the admitted scan", rows.Source)
		}
		if rows.Source.BtreeGiSTIndexes != nil || !reflect.ValueOf(rows.Source).Elem().FieldByName("btreeGiSTFilter").IsNil() {
			t.Fatal("unread eager rows retained GiST execution captures or the bound filter")
		}
		if result.Count != int64(len(want)) {
			t.Fatal("eager result count", result.Count)
		}
		got := make([]int64, 0, len(want))
		var row [1]sqltype.Value
		for {
			present, err := rows.Next(t.Context(), row[:])
			if err != nil {
				t.Fatal(err)
			}
			if !present {
				break
			}
			id, err := row[0].Integer()
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, id)
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Fatalf("eager rows = %v, want %v", got, want)
		}
		statsFunctionRetire(t, s)
		after := statDatabaseRuntimeFact(e)
		if planned, launched := after.WorkersPlanned-before.WorkersPlanned, after.WorkersLaunched-before.WorkersLaunched; planned != workers || launched != workers {
			t.Fatalf("planned/launched workers = %d/%d, want %d/%d", planned, launched, workers, workers)
		}
	}
	t.Run("matching", func(t *testing.T) {
		runEager(t, matching, plan.BtreeGiSTCandidates, 0, []int64{1, 3, 5})
		indexStatsWant(t, e, gist, 1, 3, 3)
	})
	t.Run("nonmatching", func(t *testing.T) {
		runEager(t, "SELECT id FROM gist_eager WHERE id>=5", plan.FullScan, 2, []int64{5, 6})
		indexStatsWant(t, e, gist, 1, 3, 3)
	})
	t.Run("hash precedence", func(t *testing.T) {
		enginetest.Run(t, e, "CREATE INDEX gist_eager_hash ON gist_eager USING hash(i)")
		runEager(t, "SELECT id FROM gist_eager WHERE i=2", plan.HashCandidates, 0, []int64{3, 5})
		indexStatsWant(t, e, gist, 1, 3, 3)
		indexStatsWant(t, e, statistics.Key{Object: enginetest.RoleTableRef(t, e, "gist_eager_hash")}, 1, 2, 2)
	})
	t.Run("suspended portal", func(t *testing.T) {
		s := enginetest.StartSession(t, e, nil)
		statsFunctionExec(t, s, "SET enable_seqscan=off", "SET track_counts=on")
		portal, command := pgssCounterPortal(t, e, s, matching)
		producer := core.PortalProducer(portal)
		source := producer.Source
		if source == nil || source.Planner.ScanDecision.Method != plan.BtreeGiSTCandidates || len(source.BtreeGiSTIndexes) != 1 {
			t.Fatal("portal did not retain its admitted GiST source")
		}
		capture := &source.BtreeGiSTIndexes[0]
		root, lease := capture.Root, capture.ReadLease
		filter := reflect.ValueOf(source).Elem().FieldByName("btreeGiSTFilter")
		wantFilter := reflect.ValueOf(exec.BtreeGiSTQueryFilter(producer.Root)).Pointer()
		if root == nil || root != e.Storage.IndexRoots[gist.Object.Address] || lease == nil ||
			wantFilter == 0 || filter.Pointer() != wantFilter {
			t.Fatal("portal did not own the exact published root, lease and bound filter")
		}
		var ids []string
		for _, limit := range []uint32{1, 0} {
			command(func(scope *core.StatementScope) error {
				out, err := scope.ExecuteProtocolPortal("counter_portal", limit, func(fields []session.ProtocolField) error {
					ids = append(ids, string(fields[0].Bytes))
					return nil
				}, nil, nil, core.CopyProtocolHooks{})
				if err == nil && out.Suspended != (limit != 0) {
					t.Error("unexpected portal suspension state", out)
				}
				return err
			})
			if limit != 0 && (core.PortalProducer(portal) != producer || producer.Source != source ||
				len(source.BtreeGiSTIndexes) != 1 || &source.BtreeGiSTIndexes[0] != capture ||
				capture.Root != root || capture.ReadLease != lease || filter.Pointer() != wantFilter) {
				t.Fatal("suspension detached or replaced live GiST ownership")
			}
		}
		slices.Sort(ids)
		if !slices.Equal(ids, []string{"1", "3", "5"}) {
			t.Fatal("resumed portal rows", ids)
		}
		command(func(scope *core.StatementScope) error { return scope.CloseProtocolPortal("counter_portal") })
		if producer.Source != nil || source.BtreeGiSTIndexes != nil || !filter.IsNil() {
			t.Fatal("closed portal retained GiST execution ownership")
		}
		statsFunctionRetire(t, s)
		indexStatsWant(t, e, gist, 2, 6, 6)
	})
}

func testBtreeGiSTMemberAvailability(t *testing.T, e *core.Engine, indexAddress ids.ObjectAddress, root *storage.IndexRoot) {
	view := e.CatalogRead()
	class, ok := view.DefaultOperatorClass(783, ids.OID(sqltype.Int4))
	if !ok {
		t.Fatal("missing int4 operator class")
	}
	greater, ok := view.FamilyOperator(class.Family, class.InputType, class.InputType, 5, 's')
	if !ok {
		t.Fatal("missing genuine greater-than member")
	}
	state := catalog.CloneState(view.State())
	state.RemoveDescriptor(greater.Address())
	idx := view.MustRelation(indexAddress)
	capture, _, ok := index.BtreeGiSTRootCapture(view.WithState(state), view.MustRelation(idx.SQLIndex.Parent), idx, root)
	if !ok {
		t.Fatal("a missing search member invalidated other valid strategies")
	}
	for _, tc := range []struct {
		predicate string
		candidate bool
		want      []int64
	}{
		{"i<0", true, []int64{1, 6}},
		{"0>i", true, []int64{1, 6}},
		{"i>0", false, []int64{4}},
		{"0<i", false, []int64{4}},
		{"i<>0", true, []int64{1, 4, 6}},
	} {
		t.Run(tc.predicate, func(t *testing.T) {
			q, source, end := bloomCapture(t, e, "SELECT id FROM gist_scalar_rows WHERE "+tc.predicate)
			defer end()
			if len(source.BtreeGiSTIndexes) != 1 {
				t.Fatal("missing original root capture")
			}
			capture.ReadLease = source.BtreeGiSTIndexes[0].ReadLease
			source.BtreeGiSTIndexes[0] = capture
			stage := hashFilterStage(t, q, source, nil)
			defer stage.Close()
			if tc.candidate {
				assertBtreeGiSTCandidates(t, &stage, source, root, tc.want)
			} else {
				if source.Planner.ScanDecision.Method != plan.FullScan || stage.HashCandidates != nil {
					t.Fatal("admitted a missing search strategy", source.Planner.ScanDecision)
				}
				assertBtreeGiSTFilterRows(t, &stage, tc.want)
			}
		})
	}
}

func assertBtreeGiSTExplain(t *testing.T, s *session.Session, query string) {
	t.Helper()
	result := enginetest.PlannerCostCommand(t, s, "EXPLAIN "+query)
	var text strings.Builder
	for _, row := range enginetest.Tuples(result) {
		text.WriteString(row[0].(string))
		text.WriteByte('\n')
	}
	if !strings.Contains(text.String(), "Access Method: GiST Scalar Candidates") ||
		!strings.Contains(text.String(), "Index: gist_scalar_idx") || strings.Contains(text.String(), "CPU Cost:") ||
		!strings.Contains(text.String(), "Sort") {
		t.Fatal("EXPLAIN did not retain an ordinary sort plus unordered candidates", text.String())
	}
}

func assertBtreeGiSTCandidates(t *testing.T, stage *exec.Stage, source *exec.Source, root *storage.IndexRoot, want []int64) {
	t.Helper()
	selection := stage.HashCandidates
	if source.Planner.ScanDecision.Method != plan.BtreeGiSTCandidates ||
		selection == nil ||
		selection.GiST != root ||
		selection.Root != nil ||
		selection.Bloom != nil {
		t.Fatal("actual filter did not open from exact GiST membership", source.Planner.ScanDecision, selection)
	}
	var got []int64
	for _, ordinal := range selection.Occurrences {
		position := source.RawIndex(ordinal)
		row := source.Heap.Committed[position]
		if !slices.ContainsFunc(root.Entries, func(entry storage.IndexEntry) bool {
			return entry.Position == position && entry.Row == row.Row && entry.Version == row.Version
		}) {
			t.Fatal("candidate did not reference the exact published occurrence", ordinal, position, row.Row, row.Version)
		}
		id, err := row.Values[0].Integer()
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, id)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("candidate row IDs = %v, want %v", got, want)
	}
	assertBtreeGiSTFilterRows(t, stage, want)
	if selection.Position != len(selection.Occurrences) {
		t.Fatal("filter did not consume the admitted candidate frontier")
	}
}

func assertBtreeGiSTFilterRows(t *testing.T, stage *exec.Stage, want []int64) {
	t.Helper()
	if err := stage.Drain(context.Background()); err != nil {
		t.Fatal(err)
	}
	var got []int64
	for ordinal := range stage.Count() {
		id, err := stage.Source.Row(stage.Index(ordinal))[0].Integer()
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, id)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("filter row IDs = %v, want %v", got, want)
	}
}
