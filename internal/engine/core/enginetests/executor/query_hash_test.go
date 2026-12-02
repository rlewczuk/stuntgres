package executor_test

import (
	"context"
	"maps"
	"reflect"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

// Follow the existing queryJoinsFixture capture seam, but on the actual hash
// owner's engine. No public adapter or testing-only production switch is used.
func hashCaptureQuery(t *testing.T, e *core.Engine, op *session.Operation, q string) (*plan.Query, *exec.Source, func()) {
	t.Helper()
	ast := enginetest.Statement(t, q)
	scope, err := e.StartStatement(op)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = scope.Describe(ast); err != nil {
		scope.Finish(err)
		t.Fatal(err)
	}
	e.Mu.Lock()
	auth, err := e.AuthorizationLocked(op)
	var bound analyze.Binding
	if err == nil {
		bound, err = core.Describe(op.Ctx, e.AnalysisHost(op), ast, auth, scope.LockedRef, scope.Input, nil, &scope.QueryLockAdmission)
	}
	var source *exec.Source
	if err == nil {
		// Logical-stage fixtures supply cancellation contexts directly, but keep
		// the actual admission alive until every retained stage is closed.
		source, err = e.CaptureQuerySourcesForInvokerRelock(scope, bound.QuerySources, false, authorization.PrincipalRef{}, plan.RowMark{}, scope.QueryLockContext)
	}
	e.Mu.Unlock()
	if err == nil {
		err = exec.SelectQuerySources(op.Ctx, source)
	}
	if err != nil {
		scope.Finish(err)
		t.Fatal(err)
	}
	released := false
	release := func() {
		if released {
			return
		}
		released = true
		source.Close()
		if err := scope.Finish(nil); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(release)
	return bound.Query, source, release
}
func hashImplicitQuery(t *testing.T, e *core.Engine, q string) (*plan.Query, *exec.Source, func()) {
	t.Helper()
	op, done, err := enginetest.Operation(e, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(done)
	query, source, release := hashCaptureQuery(t, e, op, q)
	return query, source, func() {
		release()
		done()
	}
}
func hashFilterStage(t *testing.T, query *plan.Query, source *exec.Source, parameters []sqltype.Value) exec.Stage {
	t.Helper()
	filter := exec.HashQueryFilter(query.Root)
	if filter == nil {
		t.Fatal("fixture has no top-level filter")
	}
	exec.AdmitScan(query.Root, source)
	state := &exec.State{Source: source, Parameters: parameters, HashFilter: filter, Frame: query.Root.(*plan.ProjectNode).Frame}
	if scope := core.ScopeOf(source.LiveHost()); scope != nil {
		state.Input, state.Output = scope.Input, scope.Output
	}
	stage, err := exec.OpenNode(context.Background(), state, filter)
	if err != nil {
		t.Fatal(err)
	}
	return stage
}

func TestHashIndexLookupFeatureSmoke(t *testing.T) {
	e := engine.New()
	for _, q := range []string{"CREATE TABLE t(n INT,s TEXT)", "INSERT INTO t VALUES(2,'b'),(1,'a'),(2,'b'),(NULL,NULL),(3,'c')", "CREATE INDEX hn ON t USING hash(n)"} {
		enginetest.Run(t, e, q)
	}
	_, root := hashRoot(t, e, "hn")
	if got := hashKeys(t, root); !reflect.DeepEqual(got, []string{"1", "2", "2", "3"}) {
		t.Fatal(got)
	}
	for _, q := range []string{"SELECT n FROM t WHERE n=2", "SELECT n FROM t WHERE 2=n"} {
		query, source, release := hashImplicitQuery(t, e, q)
		if len(source.Heap.HashIndexes) != 1 || source.Heap.HashIndexes[0].Root != root {
			t.Fatal("live capture did not retain actual root", source.Heap.HashIndexes)
		}
		stage := hashFilterStage(t, query, source, nil)
		if stage.HashCandidates == nil || stage.HashCandidates.Root != root || len(stage.HashCandidates.Occurrences) != 2 {
			t.Fatal("real filter did not prune to duplicate bucket", stage.HashCandidates)
		}
		if err := stage.Drain(context.Background()); err != nil {
			t.Fatal(err)
		}
		if stage.Count() != 2 || stage.HashCandidates.Position != 2 {
			t.Fatal("candidates were not consumed by original predicate", stage.Count(), stage.HashCandidates)
		}
		stage.Close()
		release()
	}
}

func TestHashIndexLookupParametersResidualAndFallback(t *testing.T) {
	e := engine.New()
	for _, q := range []string{"CREATE TABLE t(n INT,s TEXT)", "INSERT INTO t VALUES(2,'b'),(1,'a'),(2,'b'),(NULL,NULL),(3,'c')", "CREATE INDEX hn ON t USING hash(n)"} {
		enginetest.Run(t, e, q)
	}
	for _, tc := range []struct {
		q     string
		count int
	}{
		{"SELECT n FROM t WHERE n>1", 3}, {"SELECT n FROM t WHERE n IS NULL", 1}, {"SELECT n FROM t WHERE n=2 AND s='b'", 2},
		{"SELECT n FROM t WHERE n=2::bigint", 2}, {"SELECT n FROM t WHERE n::bigint=2::bigint", 2},
	} {
		query, source, release := hashImplicitQuery(t, e, tc.q)
		stage := hashFilterStage(t, query, source, nil)
		if stage.HashCandidates != nil {
			t.Fatal("unsupported predicate probed", tc.q)
		}
		if err := stage.Drain(context.Background()); err != nil || stage.Count() != tc.count {
			t.Fatal(tc.q, stage.Count(), err)
		}
		stage.Close()
		release()
	}
	for _, tc := range []struct {
		probe string
		count int
	}{{"2", 2}, {"1", 1}, {"99", 0}, {"NULL", 0}} {
		query, source, release := hashImplicitQuery(t, e, "SELECT n FROM t WHERE n=$1")
		u := source.Heap.HashIndexes[0].Usage
		value := sqltype.Null(u.Type)
		if tc.probe != "NULL" {
			var err error
			value, err = u.Type.Input(context.Background(), tc.probe, -1)
			if err != nil {
				t.Fatal(err)
			}
		}
		stage := hashFilterStage(t, query, source, []sqltype.Value{value})
		if stage.HashCandidates == nil || len(stage.HashCandidates.Occurrences) != tc.count {
			t.Fatal("parameter was not rebound per execution", tc, stage.HashCandidates)
		}
		if err := stage.Drain(context.Background()); err != nil || stage.Count() != tc.count {
			t.Fatal(tc, stage.Count(), err)
		}
		stage.Close()
		release()
	}
	query, source, release := hashImplicitQuery(t, e, "SELECT n FROM t WHERE n=2")
	original := source.Heap.HashIndexes[0].Root
	clone := *original
	clone.Buckets = maps.Clone(original.Buckets)
	probe := source.Heap.Committed[0].Values[0]
	h, err := clone.Binding.Provider.Hash(context.Background(), probe)
	if err != nil {
		t.Fatal(err)
	}
	one := source.Heap.Committed[1]
	// One forced hash collision is rejected by class equality; a false-positive
	// stored key passes that guard but must fail the original SQL comparison.
	clone.Buckets[h] = append(append([]storage.HashEntry(nil), clone.Buckets[h]...), storage.HashEntry{Key: one.Values[0], Row: one.Row, Version: one.Version, Position: 1}, storage.HashEntry{Key: probe, Row: one.Row, Version: one.Version, Position: 1})
	source.Heap.HashIndexes[0].Root = &clone
	stage := hashFilterStage(t, query, source, nil)
	if stage.HashCandidates == nil || len(stage.HashCandidates.Occurrences) != 3 {
		t.Fatal("collision/equality guard not exercised", stage.HashCandidates)
	}
	if err := stage.Drain(context.Background()); err != nil || stage.Count() != 2 {
		t.Fatal("residual predicate not exercised", stage.Count(), err)
	}
	stage.Close()
	release()
	if got := hashKeys(t, original); !reflect.DeepEqual(got, []string{"1", "2", "2", "3"}) {
		t.Fatal("collision fixture mutated retained root", got)
	}
	for _, q := range []string{"SELECT n FROM t ORDER BY n", "SELECT n FROM (SELECT n FROM t WHERE n=2) d", "SELECT a.n FROM t a JOIN t b ON a.n=b.n WHERE a.n=2"} {
		query, _, release := hashImplicitQuery(t, e, q)
		if exec.HashQueryFilter(query.Root) != nil {
			t.Fatal("order/derived/join filter admitted", q)
		}
		release()
	}
}

func hashRoot(t *testing.T, e *core.Engine, name string) (*catalog.Relation, *storage.HashRoot) {
	t.Helper()
	index, carrier := btreeRoot(t, e, name)
	if index.SQLIndex.Method != catalog.HashMethod || carrier.Hash == nil || len(carrier.Entries) != 0 {
		t.Fatal("not a hash root", index, carrier)
	}
	return index, carrier.Hash
}

func hashKeys(t *testing.T, root *storage.HashRoot) []string {
	t.Helper()
	keys := []string{}
	versions := map[ids.VersionID]bool{}
	for _, bucket := range root.Buckets {
		for _, entry := range bucket {
			if entry.Key.IsNull() || entry.Row == 0 || entry.Version == 0 || versions[entry.Version] || entry.Position < 0 || entry.Position >= root.Prefix {
				t.Fatal("invalid/collapsed hash identity", entry)
			}
			versions[entry.Version] = true
			s, err := entry.Key.Type().Output(context.Background(), entry.Key)
			if err != nil {
				t.Fatal(err)
			}
			keys = append(keys, s)
		}
	}
	slices.Sort(keys)
	return keys
}

func btreeRoot(t *testing.T, e *core.Engine, name string) (*catalog.Relation, *storage.IndexRoot) {
	t.Helper()
	ref := enginetest.RoleTableRef(t, e, name)
	idx := e.Catalog.State.MustRelation(ref.Address)
	root := e.Storage.IndexRoots[ref.Address]
	if idx.RelationKind != catalog.IndexRelation || idx.SQLIndex == nil || root == nil || e.Storage.Relations[ref.Address] != nil {
		t.Fatal("not a substantive index", idx, root)
	}
	if err := index.ValidateIndexDefinition(e.CatalogRead(), idx); err != nil {
		t.Fatal(err)
	}
	return idx, root
}
