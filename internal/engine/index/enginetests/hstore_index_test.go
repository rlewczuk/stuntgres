package enginetests_test

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func hstoreIndexEngine(t *testing.T) *core.Engine {
	t.Helper()
	e := engine.New()
	enginetest.Run(t, e, "CREATE SCHEMA hs_idx")
	enginetest.Run(t, e, "CREATE EXTENSION hstore WITH SCHEMA hs_idx")
	return e
}

func hstoreIndexClassFact(t *testing.T, view catalog.Read, method ids.OID, name string) (*catalog.OperatorClass, sqltype.IndexClass) {
	t.Helper()
	ns, ok := view.LookupName(ids.NameKey{ClassID: ids.NamespaceClassID, Name: "hs_idx"})
	if !ok {
		t.Fatal("missing hstore installation namespace")
	}
	fact, ok := view.LookupOperatorClass(ns, method, name)
	if !ok {
		t.Fatal("missing installed class", name)
	}
	class, ok := view.IndexClass(fact.Address().ObjectID)
	if !ok {
		t.Fatal("unavailable installed class", name)
	}
	return fact, class
}

type hstoreOwnerRoots struct {
	gistIndex, ginIndex *catalog.Relation
	gist, gin           *storage.IndexRoot
	heap                *storage.Relation
}

func hstorePublished(t *testing.T, e *core.Engine) hstoreOwnerRoots {
	t.Helper()
	parent := gistCopyRelation(t, e, "hstore_owner")
	gist := gistCopyRelation(t, e, "hstore_owner_gist")
	gin := gistCopyRelation(t, e, "hstore_owner_gin")
	for idx, method := range map[*catalog.Relation]catalog.IndexMethod{gist: catalog.GistMethod, gin: catalog.GinMethod} {
		d := idx.SQLIndex
		if d == nil || d.Parent != parent.Address() || d.Method != method || !d.Ready || !d.Valid || !d.Live {
			t.Fatal("not a live index of the hstore heap", idx.Name(), d)
		}
	}
	e.Mu.Lock()
	roots := hstoreOwnerRoots{gist, gin, e.Storage.IndexRoots[gist.Address()], e.Storage.IndexRoots[gin.Address()], e.Storage.Relations[parent.Address()]}
	e.Mu.Unlock()
	if roots.heap == nil || roots.gist == nil || roots.gist.Gin != nil || roots.gist.Hash != nil || roots.gist.Brin != nil || roots.gin == nil || roots.gin.Gin == nil || len(roots.gin.Gin.Columns) != 2 {
		t.Fatal("missing actual logical GiST or two-column GIN roots")
	}
	ginAssertOwners(t, roots.gin, roots.heap)
	return roots
}

func hstoreAssertLive(t *testing.T, roots hstoreOwnerRoots, wantIDs ...int64) map[int64]storage.GinPosting {
	t.Helper()
	want := make(map[int64]storage.GinPosting, len(wantIDs))
	var liveIDs []int64
	for pos, row := range roots.heap.Versions {
		if !visibility.LiveVersion(row, ids.CommitSeq(^uint64(0)), roots.heap.Ends, nil) {
			continue
		}
		id, err := row.Values[0].Integer()
		if err != nil {
			t.Fatal(err)
		}
		liveIDs = append(liveIDs, id)
		want[id] = storage.GinPosting{Row: row.Row, Version: row.Version, Position: pos}
	}
	slices.Sort(liveIDs)
	if !slices.Equal(liveIDs, wantIDs) {
		t.Fatalf("live hstore heap: got %v, want %v", liveIDs, wantIDs)
	}
	for ordinal, root := range []*storage.IndexRoot{roots.gist, roots.gin} {
		if len(root.Entries) != len(want) {
			t.Fatalf("index %d: expected %d live entries (including SQL NULL and empty), got %d", ordinal, len(want), len(root.Entries))
		}
		seen := make(map[int64]bool, len(want))
		for _, entry := range root.Entries {
			if entry.Position < 0 || entry.Position >= len(roots.heap.Versions) || len(entry.Keys) != ordinal+1 {
				t.Fatalf("index %d: malformed membership %v", ordinal, entry)
			}
			row := roots.heap.Versions[entry.Position]
			id, err := row.Values[0].Integer()
			p := storage.GinPosting{Row: entry.Row, Version: entry.Version, Position: entry.Position}
			if err != nil || want[id] != p || seen[id] {
				t.Fatalf("index %d: stale, foreign or repeated row/version %v for id %d", ordinal, p, id)
			}
			seen[id] = true
			for i, key := range entry.Keys {
				if !sqltype.SameDatum(key, row.Values[i+1]) || key.Type() != row.Values[i+1].Type() || !key.Type().IsHstore() {
					t.Fatalf("index %d, row %d, key %d: lost original typed hstore value", ordinal, id, i)
				}
			}
		}
	}
	return want
}

func hstoreOwnerMatch(t *testing.T, value, query sqltype.Value, boolType *sqltype.Descriptor, strategy int) bool {
	t.Helper()
	ctx := context.Background()
	var result sqltype.Value
	var err error
	switch strategy {
	case 7:
		result, err = value.HstoreContains(ctx, value.Type(), boolType, query)
	case 9:
		result, err = value.HstoreExists(ctx, value.Type(), boolType, query, false)
	case 10, 11:
		result, err = value.HstoreExistsKeys(ctx, value.Type(), boolType, query, strategy == 11)
	default:
		t.Fatal("unexpected owner strategy", strategy)
	}
	if err != nil || result.IsNull() != (value.IsNull() || query.IsNull()) {
		t.Fatal("exact hstore predicate produced wrong NULL state", result, err)
	}
	if result.IsNull() {
		return false
	}
	match, err := result.Boolean()
	if err != nil {
		t.Fatal(err)
	}
	return match
}

type hstoreProbeTrace struct {
	t     *testing.T
	class sqltype.IndexClass
	calls [5]int
}

func (r *hstoreProbeTrace) EnterIndexSupport(support sqltype.IndexSupport, slot uint16) (sqltype.RoutineBodyToken, error) {
	r.t.Helper()
	if slot != 1 && slot != 3 || r.class.Support(int(slot)) != support {
		r.t.Fatalf("posting probe entered an unselected support role: %d (%v)", slot, support)
	}
	r.calls[slot]++
	return sqltype.RoutineBodyToken{}, nil
}

func hstoreOwnerProbe(t *testing.T, roots hstoreOwnerRoots, boolType *sqltype.Descriptor, live map[int64]storage.GinPosting, ordinal, strategy int, query sqltype.Value, wantCandidates, wantExact []int64) {
	t.Helper()
	hstoreOwnerProbeRows(t, roots, roots.heap.Versions, boolType, live, ordinal, strategy, query, wantCandidates, wantExact)
}

func hstoreOwnerProbeRows(t *testing.T, roots hstoreOwnerRoots, rows []storage.RowVersion, boolType *sqltype.Descriptor, live map[int64]storage.GinPosting, ordinal, strategy int, query sqltype.Value, wantCandidates, wantExact []int64) {
	t.Helper()
	trace := &hstoreProbeTrace{t: t, class: roots.gin.Gin.Columns[ordinal].Binding.Class}
	postings, recheck, err := index.GinHstoreCandidates(context.Background(), roots.gin.Gin, ordinal, strategy, query, sqltype.InputEnvironment{IndexSupport: trace})
	wantExtract := 1
	if query.IsNull() {
		wantExtract = 0
	}
	if trace.calls[3] != wantExtract {
		t.Fatalf("ordinal %d strategy %d: extractQuery was entered %d times, want %d", ordinal, strategy, trace.calls[3], wantExtract)
	}
	if err != nil || recheck != (strategy == 7) {
		t.Fatalf("ordinal %d strategy %d: wrong candidate/recheck result: %v, %v, %v", ordinal, strategy, postings, recheck, err)
	}
	if len(postings) != len(wantCandidates) {
		t.Fatalf("ordinal %d strategy %d candidates: got %v, want IDs %v", ordinal, strategy, postings, wantCandidates)
	}
	var candidates, exact []int64
	for _, p := range postings {
		if p.Position < 0 || p.Position >= len(rows) {
			t.Fatal("candidate has no owning heap position", p)
		}
		row := rows[p.Position]
		id, err := row.Values[0].Integer()
		if err != nil || p != live[id] {
			t.Fatal("candidate has no owning live version", p, id, err)
		}
		candidates = append(candidates, id)
		if !recheck || hstoreOwnerMatch(t, row.Values[ordinal+1], query, boolType, strategy) {
			exact = append(exact, id)
		}
	}
	slices.Sort(candidates)
	slices.Sort(exact)
	if !slices.Equal(candidates, wantCandidates) || !slices.Equal(exact, wantExact) {
		t.Fatalf("ordinal %d strategy %d: GIN candidates %v, exact %v; want %v/%v", ordinal, strategy, candidates, exact, wantCandidates, wantExact)
	}
	if ordinal != 0 {
		return
	}
	var gistExact []int64
	for _, entry := range roots.gist.Entries {
		if hstoreOwnerMatch(t, entry.Keys[0], query, boolType, strategy) {
			id, err := rows[entry.Position].Values[0].Integer()
			if err != nil {
				t.Fatal(err)
			}
			gistExact = append(gistExact, id)
		}
	}
	slices.Sort(gistExact)
	if !slices.Equal(gistExact, wantExact) {
		t.Fatalf("strategy %d: GiST exact logical membership gives %v, want %v", strategy, gistExact, wantExact)
	}
}

func TestHstoreIndexMembership(t *testing.T) {
	ctx := context.Background()
	e := hstoreIndexEngine(t)
	enginetest.Run(t, e, "CREATE TABLE hstore_owner(id integer CHECK(id>0), h hs_idx.hstore, other hs_idx.hstore)")
	enginetest.Run(t, e, "CREATE INDEX hstore_owner_gist ON hstore_owner USING gist(h hs_idx.gist_hstore_ops(siglen=32))")
	enginetest.Run(t, e, "CREATE INDEX hstore_owner_gin ON hstore_owner USING gin(h,other)")
	empty := hstorePublished(t, e)
	hstoreAssertLive(t, empty)
	enginetest.Run(t, e, `INSERT INTO hstore_owner VALUES
		(1,'a=>NULL,b=>2',NULL),(2,'a=>2,b=>NULL',NULL),(3,'a=>"NULL"',NULL),(4,'',NULL),
		(5,NULL,NULL),(6,'b=>2','a=>aux'),(7,'a=>NULL,b=>2',NULL),(8,'""=>""',NULL)`)
	pending := hstorePublished(t, e)
	if len(pending.gin.Gin.Columns[0].Tokens) != 0 || storage.GinPendingIncidences(pending.gin.Gin) == 0 {
		t.Fatal("empty build and first insert did not produce actual pending-only GIN postings")
	}
	enginetest.Run(t, e, "REINDEX INDEX hstore_owner_gin")
	before := hstorePublished(t, e)
	if len(before.gin.Gin.Columns[0].Tokens) == 0 || storage.GinPendingIncidences(before.gin.Gin) != 0 {
		t.Fatal("populated GIN rebuild did not produce main postings")
	}
	beforeLive := hstoreAssertLive(t, before, 1, 2, 3, 4, 5, 6, 7, 8)
	boolType, _ := e.CatalogRead().LookupType(sqltype.Bool)
	text, _ := e.CatalogRead().LookupType(sqltype.Text)
	array, _ := e.CatalogRead().LookupArray(text)
	hstore := before.gin.Gin.Columns[0].Binding.Usage.Type

	for _, tc := range []struct {
		ordinal, strategy int
		literal           string
		null              bool
		candidates, exact []int64
	}{
		{0, 7, `a=>NULL,b=>2`, false, []int64{1, 2, 7}, []int64{1, 7}},
		{0, 7, `a=>NULL`, false, []int64{1, 2, 7}, []int64{1, 7}},
		{0, 7, `a=>"NULL"`, false, []int64{3}, []int64{3}},
		{0, 9, "a", false, []int64{1, 2, 3, 7}, []int64{1, 2, 3, 7}},
		{1, 9, "a", false, []int64{6}, []int64{6}},
		{0, 9, "absent", false, nil, nil},
		{0, 9, "", false, []int64{8}, []int64{8}},
		{0, 10, "{missing,NULL,b,b}", false, []int64{1, 2, 6, 7}, []int64{1, 2, 6, 7}},
		{0, 11, "[0:1][3:4]={{b,NULL},{a,a}}", false, []int64{1, 2, 7}, []int64{1, 2, 7}},
		{0, 7, "", false, []int64{1, 2, 3, 4, 6, 7, 8}, []int64{1, 2, 3, 4, 6, 7, 8}},
		{0, 11, "{}", false, []int64{1, 2, 3, 4, 6, 7, 8}, []int64{1, 2, 3, 4, 6, 7, 8}},
		{0, 11, "{NULL}", false, []int64{1, 2, 3, 4, 6, 7, 8}, []int64{1, 2, 3, 4, 6, 7, 8}},
		{0, 10, "{}", false, nil, nil},
		{0, 10, "{NULL}", false, nil, nil},
		{0, 7, "", true, nil, nil}, {0, 9, "", true, nil, nil},
		{0, 10, "", true, nil, nil}, {0, 11, "", true, nil, nil},
	} {
		typ := map[int]*sqltype.Descriptor{7: hstore, 9: text, 10: array, 11: array}[tc.strategy]
		query := sqltype.Null(typ)
		if !tc.null {
			query = ginInput(t, typ, tc.literal)
		}
		hstoreOwnerProbe(t, before, boolType, beforeLive, tc.ordinal, tc.strategy, query, tc.candidates, tc.exact)
	}
	pair := ginInput(t, hstore, "a=>NULL,b=>2")
	hstoreOwnerProbe(t, pending, boolType, hstoreAssertLive(t, pending, 1, 2, 3, 4, 5, 6, 7, 8), 0, 7, pair, []int64{1, 2, 7}, []int64{1, 7})

	// Read and keep the actual statement source without asserting SQL output.
	rows := enginetest.Run(t, e, "SELECT h FROM hstore_owner").Rows.(*exec.FinalRows)
	reader, err := exec.CaptureSource(ctx, rows.Source.View, rows.Source.Ref)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	priorGiST, priorGIN := gistCopyEntries(before.gist), ginCopyPayload(before.gin.Gin)
	for _, q := range []string{
		"INSERT INTO hstore_owner VALUES(9,'a=>NULL,b=>2',NULL)",
		"UPDATE hstore_owner SET h='a=>2,b=>NULL' WHERE id=1",
		"DELETE FROM hstore_owner WHERE id=7",
	} {
		if r := enginetest.Run(t, e, q); r.Count != 1 {
			t.Fatalf("%s: expected one write, got %d", q, r.Count)
		}
	}
	mixed := hstorePublished(t, e)
	mixedLive := hstoreAssertLive(t, mixed, 1, 2, 3, 4, 5, 6, 8, 9)
	if mixedLive[1].Row != beforeLive[1].Row || mixedLive[1].Version == beforeLive[1].Version || mixedLive[2] != beforeLive[2] || storage.GinPendingIncidences(mixed.gin.Gin) == 0 || len(mixed.gin.Gin.Columns[0].Tokens) == 0 {
		t.Fatal("DML lost predecessor, unchanged or split posting identities")
	}
	emptyKey := sqltype.GinToken{Tag: 'K'}
	oldPosting := ginLookup(t, before.gin.Gin.Columns[0], emptyKey)
	newPosting := ginLookup(t, mixed.gin.Gin.Columns[0], emptyKey)
	if len(oldPosting) != 1 || len(newPosting) != 1 || oldPosting[0] != beforeLive[8] || &oldPosting[0] != &newPosting[0] {
		t.Fatal("DML rebuilt or changed the unrelated empty-key posting")
	}
	hstoreOwnerProbe(t, mixed, boolType, mixedLive, 0, 7, pair, []int64{1, 2, 9}, []int64{9})
	hstoreOwnerProbe(t, mixed, boolType, mixedLive, 0, 9, sqltype.String(text, "a"), []int64{1, 2, 3, 9}, []int64{1, 2, 3, 9})
	enginetest.Run(t, e, "SELECT gin_clean_pending_list('hstore_owner_gin')")
	clean := hstorePublished(t, e)
	if storage.GinPendingIncidences(clean.gin.Gin) != 0 || clean.gin == mixed.gin {
		t.Fatal("pending list did not publish a clean successor")
	}
	hstoreOwnerProbe(t, clean, boolType, hstoreAssertLive(t, clean, 1, 2, 3, 4, 5, 6, 8, 9), 0, 7, pair, []int64{1, 2, 9}, []int64{9})

	s := enginetest.StartSession(t, e, nil)
	for _, q := range []string{
		"BEGIN", "SAVEPOINT hs_discard",
		"UPDATE hstore_owner SET h='discarded=>NULL' WHERE id=9",
		"DELETE FROM hstore_owner WHERE id=2",
		"ROLLBACK TO hs_discard", "COMMIT", "BEGIN",
		"INSERT INTO hstore_owner VALUES(10,'aborted=>NULL',NULL)", "ROLLBACK",
	} {
		enginetest.SessionSQL(t, s, q)
	}
	if _, err := enginetest.Execute(e, ctx, enginetest.Statement(t, "INSERT INTO hstore_owner VALUES(11,'late=>NULL',NULL),(-1,'invalid=>NULL',NULL)"), nil); err == nil {
		t.Fatal("late failure fixture was not rejected")
	}
	unchanged := hstorePublished(t, e)
	if unchanged.gist != clean.gist || unchanged.gin != clean.gin {
		t.Fatal("discarded statement/transaction published index roots")
	}
	hstoreAssertLive(t, unchanged, 1, 2, 3, 4, 5, 6, 8, 9)

	var dump bytes.Buffer
	if err := engine.Dump(ctx, e, &dump); err != nil {
		t.Fatal(err)
	}
	if err := engine.Reset(ctx, e); err != nil {
		t.Fatal(err)
	}
	if err := engine.Restore(ctx, e, bytes.NewReader(dump.Bytes())); err != nil {
		t.Fatal(err)
	}
	fresh := engine.New()
	if err := engine.Restore(ctx, fresh, bytes.NewReader(dump.Bytes())); err != nil {
		t.Fatal(err)
	}
	for _, target := range []*core.Engine{e, fresh} {
		replayed := hstorePublished(t, target)
		view := target.CatalogRead()
		class := replayed.gistIndex.SQLIndex.Keys[0]
		storageType, ok := view.LookupType(sqltype.ID(class.Class.StorageOID()))
		if !ok || !storageType.IsGhstore() || class.ClassOptions != (catalog.IndexClassOptions{Explicit: true, Siglen: 32, Text: "32"}) {
			t.Fatal("replay lost installed GiST storage/options identity", class, storageType)
		}
		bindings := replayed.gin.Gin.Columns
		for i, column := range bindings {
			captured := replayed.ginIndex.SQLIndex.Keys[i].Class
			if column.Binding.Class != captured || column.Binding.Usage.Type == hstore || captured.Support(2).Authority == nil || captured.Support(2).Authority == before.gin.Gin.Columns[i].Binding.Class.Support(2).Authority {
				t.Fatal("replay lost destination GIN class, callback or type authority", i)
			}
		}
		replayedQuery := ginInput(t, bindings[0].Binding.Usage.Type, "a=>NULL,b=>2")
		if got, _, err := index.GinHstoreCandidates(ctx, replayed.gin.Gin, 0, 7, pair, sqltype.InputEnvironment{}); got != nil || err == nil {
			t.Fatal("destination accepted a source-generation probe", got, err)
		}
		destinationBool, _ := view.LookupType(sqltype.Bool)
		hstoreOwnerProbe(t, replayed, destinationBool, hstoreAssertLive(t, replayed, 1, 2, 3, 4, 5, 6, 8, 9), 0, 7, replayedQuery, []int64{1, 2, 9}, []int64{9})
		enginetest.Run(t, target, "INSERT INTO hstore_owner VALUES(10,'a=>NULL,b=>2',NULL)")
		maintained := hstorePublished(t, target)
		hstoreOwnerProbe(t, maintained, destinationBool, hstoreAssertLive(t, maintained, 1, 2, 3, 4, 5, 6, 8, 9, 10), 0, 7, replayedQuery, []int64{1, 2, 9, 10}, []int64{9, 10})
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		if err := engine.Restore(canceled, target, bytes.NewReader(dump.Bytes())); !errors.Is(err, context.Canceled) {
			t.Fatal("canceled replacement was not canceled", err)
		}
		badReplay := dump.String() + "\nCREATE INDEX hs_late_invalid ON hstore_owner USING gist(h hs_idx.gist_hstore_ops(siglen=0));\n"
		if err := engine.Restore(ctx, target, bytes.NewBufferString(badReplay)); err == nil {
			t.Fatal("late invalid siglen accepted during replacement")
		}
		if after := hstorePublished(t, target); after.gist != maintained.gist || after.gin != maintained.gin {
			t.Fatal("failed or canceled replacement published roots")
		}
	}
	read := reader.View.Data()
	addr := reader.Ref.Address
	for _, id := range []int64{1, 7} {
		p := beforeLive[id]
		row := read.Committed[addr][p.Position]
		if row.Row != p.Row || row.Version != p.Version || !visibility.LiveVersion(row, read.FrontierAt(addr), read.Ends[addr], nil) || !sqltype.SameDatum(row.Values[1], pair) {
			t.Fatal("retained statement source lost old visible row/version/value", id)
		}
	}
	if !scalarSameEntries(before.gist.Entries, priorGiST) || !reflect.DeepEqual(before.gin.Gin, priorGIN) {
		t.Fatal("commits, cleanup or replay changed predecessor roots")
	}
	hstoreOwnerProbeRows(t, before, read.Committed[addr], boolType, beforeLive, 0, 7, pair, []int64{1, 2, 7}, []int64{1, 7})
}

func TestHstoreIndexDetachedAuthority(t *testing.T) {
	e := hstoreIndexEngine(t)
	for _, q := range []string{
		"CREATE TABLE hstore_owner(id integer, h hs_idx.hstore, other hs_idx.hstore)",
		"INSERT INTO hstore_owner VALUES(1,'a=>NULL,b=>2',NULL)",
		"CREATE INDEX hstore_owner_gist ON hstore_owner USING gist(h)",
		"CREATE INDEX hstore_owner_gin ON hstore_owner USING gin(h,other)",
		"INSERT INTO hstore_owner VALUES(2,'a=>2,b=>NULL',NULL)",
	} {
		enginetest.Run(t, e, q)
	}
	view := e.CatalogRead()
	gin, class := hstoreIndexClassFact(t, view, 2742, "gin_hstore_ops")
	proof, err := extension.HstoreSearchClassBindings(view, gin)
	if err != nil {
		t.Fatal(err)
	}
	bound, err := routine.BindClassSupport(view, class)
	if err != nil {
		t.Fatal(err)
	}
	detached := *gin
	if _, err := extension.HstoreSearchClassBindings(view, &detached); err == nil {
		t.Fatal("detached same-address class descriptor granted stock authority")
	}
	foreignView := hstoreIndexEngine(t).CatalogRead()
	foreign, foreignClass := hstoreIndexClassFact(t, foreignView, 2742, "gin_hstore_ops")
	foreignBound, err := routine.BindClassSupport(foreignView, foreignClass)
	if err != nil {
		t.Fatal(err)
	}
	if bound.Support(2).Authority == nil || foreignBound.Support(2).Authority == nil || bound.Support(2).Authority == foreignBound.Support(2).Authority {
		t.Fatal("independent installations share GIN provider authority")
	}
	if _, err := routine.BindClassSupport(view, foreignBound); err == nil {
		t.Fatal("foreign class capture was admitted")
	}
	for _, tc := range []struct {
		name   string
		change func(*catalog.State)
	}{
		{"same-spelling-without-origin", func(state *catalog.State) {
			fake := *gin
			fake.Origin = nil
			state.SetDescriptor(fake.Address(), &fake)
		}},
		{"foreign-origin", func(state *catalog.State) {
			fake := *gin
			fake.Origin = foreign.Origin
			state.SetDescriptor(fake.Address(), &fake)
		}},
		{"replaced-extract-member", func(state *catalog.State) {
			member := *proof.Support[2]
			member.Function = proof.Support[3].Function
			member.ObjectRevision++
			state.SetDescriptor(member.Address(), &member)
		}},
		{"replaced-search-member", func(state *catalog.State) {
			member := *proof.Search[2]
			member.Operator = proof.Search[3].Operator
			member.ObjectRevision++
			state.SetDescriptor(member.Address(), &member)
		}},
		{"replaced-extract-routine", func(state *catalog.State) {
			a := ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: proof.Support[2].Function}
			proc, ok := view.Procedure(a)
			if !ok {
				t.Fatal("missing capture routine")
			}
			fake := *proc
			fake.Origin = nil
			fake.ObjectRevision++
			state.SetDescriptor(a, &fake)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := catalog.CloneState(view.State())
			tc.change(state)
			if _, err := routine.BindClassSupport(view.WithState(state), bound); err == nil {
				t.Fatal("damaged catalog granted installed GIN authority")
			}
		})
	}
	for _, support := range []sqltype.IndexSupport{foreignBound.Support(2), bound.Support(3)} {
		if _, err := routine.BindClassSupport(view, bound.WithSupport(2, support)); err == nil {
			t.Fatal("invalid captured extract provider admitted", support)
		}
	}
	stale := bound.Search(3)
	stale.RoutineRevision++
	if _, err := routine.BindClassSupport(view, bound.WithSearch(3, stale)); err == nil {
		t.Fatal("stale strategy-10 backing routine capture admitted")
	}

	// Membership changes current presentation, not the installed recipe or the posting backing.
	before := hstorePublished(t, e)
	if len(before.gin.Gin.Columns[0].Tokens) == 0 || storage.GinPendingIncidences(before.gin.Gin) == 0 {
		t.Fatal("presentation fixture did not produce both posting portions")
	}
	typ := before.gin.Gin.Columns[0].Binding.Usage.Type
	query := ginInput(t, typ, "a=>NULL,b=>2")
	boolean, _ := view.LookupType(sqltype.Bool)
	for _, q := range []string{
		"ALTER EXTENSION hstore DROP OPERATOR CLASS hs_idx.gin_hstore_ops USING gin",
		"ALTER EXTENSION hstore ADD OPERATOR CLASS hs_idx.gin_hstore_ops USING gin",
	} {
		enginetest.Run(t, e, q)
		after := hstorePublished(t, e)
		current := e.CatalogRead()
		priorClass := before.gin.Gin.Columns[0].Binding.Class
		liveClass := after.gin.Gin.Columns[0].Binding.Class
		if _, err := routine.BindClassSupport(current, priorClass); err == nil {
			t.Fatal("old detached class capture accepted by new catalog view", q)
		}
		if liveClass == priorClass || liveClass.Support(2).Authority != priorClass.Support(2).Authority || after.gin == before.gin {
			t.Fatal("live root did not rebind with the same recipe", q)
		}
		for _, portions := range [][2][]storage.GinColumn{
			{before.gin.Gin.Columns, after.gin.Gin.Columns},
			{before.gin.Gin.Pending, after.gin.Gin.Pending},
		} {
			if len(portions[0]) != len(portions[1]) {
				t.Fatal("presentation transition changed partitioning of GIN columns", q)
			}
			for ordinal, old := range portions[0] {
				next := portions[1][ordinal]
				if len(old.Tokens) == 0 || len(next.Tokens) != len(old.Tokens) || &old.Tokens[0] != &next.Tokens[0] {
					t.Fatal("presentation transition rebuilt posting lists", q, ordinal)
				}
			}
		}
		hstoreOwnerProbe(t, after, boolean, hstoreAssertLive(t, after, 1, 2), 0, 7, query, []int64{1, 2}, []int64{1})
		before = after
	}
}

func TestHstoreIndexSiglen(t *testing.T) {
	e := hstoreIndexEngine(t)
	view := e.CatalogRead()
	fact, gist := hstoreIndexClassFact(t, view, 783, "gist_hstore_ops")
	_, gin := hstoreIndexClassFact(t, view, 2742, "gin_hstore_ops")
	vector, _ := view.IndexClass(10072)
	for _, tc := range []struct {
		class sqltype.IndexClass
		want  int64
		has   bool
	}{{gist, 16, true}, {gin, 0, false}, {vector, 124, true}} {
		got, has, err := routine.ClassSiglenDefault(view, tc.class)
		if got != tc.want || has != tc.has || err != nil {
			t.Fatal("authenticated class option default", tc.class, got, has, err)
		}
	}
	if absent, err := index.BindClassOptions(view, gist, nil); err != nil || absent != (catalog.IndexClassOptions{}) {
		t.Fatal("omitted default materialized a class option", absent, err)
	}
	for _, tc := range []struct {
		text string
		want int64
	}{{"1", 1}, {"2024", 2024}, {"16", 16}, {"32", 32}, {"0016", 14}} {
		option := []parser.ViewOption{{Name: parser.Identifier{Text: "siglen"}, Value: tc.text, HasValue: true}}
		got, err := index.BindClassOptions(view, gist, option)
		if err != nil || got != (catalog.IndexClassOptions{Explicit: true, Siglen: tc.want, Text: tc.text}) {
			t.Fatal("loss of lexical/explicit class option", tc, got, err)
		}
	}
	proof, err := extension.HstoreSearchClassBindings(view, fact)
	if err != nil {
		t.Fatal(err)
	}
	state := catalog.CloneState(view.State())
	if proof.Support[10] == nil {
		t.Fatal("missing installed GiST options member")
	}
	fake := *fact
	fake.Origin = nil
	state.SetDescriptor(fake.Address(), &fake)
	if _, has, err := routine.ClassSiglenDefault(view.WithState(state), gist); has || err == nil {
		t.Fatal("same-spelled GiST class acquired stock option authority", has, err)
	}
	state = catalog.CloneState(view.State())
	state.RemoveDescriptor(proof.Support[10].Address())
	withoutSlot10 := view.WithState(state)
	if _, has, err := routine.ClassSiglenDefault(withoutSlot10, gist); has || err != nil {
		t.Fatal("missing slot-10 callback retained siglen authority or broke class", has, err)
	}
	if absent, err := index.BindClassOptions(withoutSlot10, gist, nil); err != nil || absent != (catalog.IndexClassOptions{}) {
		t.Fatal("missing slot-10 callback broke defaultless GiST binding", absent, err)
	}
	explicit := []parser.ViewOption{{Name: parser.Identifier{Text: "siglen"}, Value: "32", HasValue: true}}
	if _, err := index.BindClassOptions(withoutSlot10, gist, explicit); err == nil {
		t.Fatal("missing slot-10 callback still accepted explicit siglen")
	}
}

func TestHstoreGistSiglenAfterSlot10Drop(t *testing.T) {
	ctx := context.Background()
	e := hstoreIndexEngine(t)
	for _, q := range []string{
		"CREATE TABLE hs_slot10(id integer, h hs_idx.hstore)",
		"INSERT INTO hs_slot10 VALUES (1,'a=>NULL,b=>2')",
		"CREATE INDEX hs_slot10_siglen ON hs_slot10 USING gist(h hs_idx.gist_hstore_ops(siglen=32))",
		"ALTER OPERATOR FAMILY hs_idx.gist_hstore_ops USING gist DROP FUNCTION 10 (hs_idx.hstore)",
		"INSERT INTO hs_slot10 VALUES (2,'a=>2,b=>NULL')",
	} {
		enginetest.Run(t, e, q)
	}
	if _, err := enginetest.Execute(e, ctx, enginetest.Statement(t, "CREATE INDEX hs_slot10_new ON hs_slot10 USING gist(h hs_idx.gist_hstore_ops(siglen=32))"), nil); err == nil {
		t.Fatal("new explicit siglen index was admitted after dropping slot 10")
	}
	var dump bytes.Buffer
	if err := engine.Dump(ctx, e, &dump); err != nil {
		t.Fatal(err)
	}
	replayed := engine.New()
	if err := engine.Restore(ctx, replayed, bytes.NewReader(dump.Bytes())); err != nil {
		t.Fatal(err)
	}
	view := replayed.CatalogRead()
	fact, gist := hstoreIndexClassFact(t, view, 783, "gist_hstore_ops")
	if _, has, err := routine.ClassSiglenDefault(view, gist); has || err != nil {
		t.Fatal("replayed GiST class retained slot-10 authority or failed bind", has, err)
	}
	if proof, err := extension.HstoreSearchClassBindings(view, fact); err != nil || proof.Support[10] != nil {
		t.Fatal("replayed GiST family did not preserve slot-10 removal", proof.Support[10], err)
	}
	idx := gistCopyRelation(t, replayed, "hs_slot10_siglen")
	if got := idx.SQLIndex.Keys[0].ClassOptions; got != (catalog.IndexClassOptions{Explicit: true, Siglen: 32, Text: "32"}) {
		t.Fatal("replayed explicit siglen option changed", got)
	}
	enginetest.Run(t, replayed, "INSERT INTO hs_slot10 VALUES (3,'a=>NULL,b=>2')")
}
