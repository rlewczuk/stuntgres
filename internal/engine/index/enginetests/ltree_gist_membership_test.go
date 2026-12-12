package enginetests_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/sqltype"
)

const (
	ltreeGiSTMatch     = "Top.leaf5.Child"
	ltreeGiSTCollision = "Top.leaf10.Child"
)

func ltreeGiSTInstall(t *testing.T, e *core.Engine) {
	t.Helper()
	enginetest.Run(t, e, "CREATE SCHEMA ltree_root")
	enginetest.Run(t, e, "CREATE EXTENSION ltree WITH SCHEMA ltree_root")
}

func ltreeGiSTClass(t *testing.T, view catalog.Read) *catalog.OperatorClass {
	t.Helper()
	ns := view.NameAddress(ids.NameKey{ClassID: ids.NamespaceClassID, Name: "ltree_root"})
	class, ok := view.LookupOperatorClass(ns, 783, "gist_ltree_ops")
	if !ok || !class.Default || !class.Origin.Valid(class.Address()) || class.Origin.Declaration != 107 {
		t.Fatal("missing genuine default scalar ltree GiST class", class)
	}
	return class
}

// The null marker is distinct from the empty, non-NULL ltree path.
type ltreeGiSTPath struct {
	text string
	null bool
}

type ltreeGiSTPublication struct {
	heap *storage.Relation
	root *storage.IndexRoot
}

// Verify triples and exact heap datum ownership against independent fixture
// values. No expected root is assembled by the index code under test.
func ltreeGiSTMembership(t *testing.T, e *core.Engine, parent, idx *catalog.Relation, class *catalog.OperatorClass, want map[int64]ltreeGiSTPath) (ltreeGiSTPublication, map[int64]storage.IndexEntry) {
	t.Helper()
	view := e.CatalogRead()
	typ := parent.Columns[1].Usage.Type
	identity, ok := view.IndexClass(class.Address().ObjectID)
	d := idx.SQLIndex
	if !ok || !typ.IsLtree() || class.InputType != ids.OID(typ.ID()) || class.StorageType == class.InputType ||
		view.Get(class.Address()) != class || view.Get(parent.Address()) != parent || view.Get(idx.Address()) != idx ||
		d == nil || d.Parent != parent.Address() || d.Method != catalog.GistMethod || d.MethodIdentity() != 783 ||
		!d.Ready || !d.Valid || !d.Live || len(d.Keys) != 1 {
		t.Fatalf("%s has no current scalar ltree GiST definition: %+v", idx.Name(), d)
	}
	key := d.Keys[0]
	if key.Attribute != parent.Attributes[1] || key.Derived != nil || !key.Class.SameIdentity(identity) {
		t.Fatalf("%s has the wrong key or class identity: %+v", idx.Name(), key)
	}
	e.Mu.Lock()
	pub := ltreeGiSTPublication{e.Storage.Relations[parent.Address()], e.Storage.IndexRoots[idx.Address()]}
	frontier := e.Visibility.CommitSeq()
	e.Mu.Unlock()
	heap, root := pub.heap, pub.root
	if heap == nil || root == nil || root.Hash != nil || root.Gin != nil || root.Brin != nil || root.Bloom != nil ||
		root.Membership != nil || root.RowEntries != nil || !index.ConstructionMatches(root, idx) || len(root.Entries) != len(want) {
		t.Fatalf("%s: want %d exact logical GiST entries, got %+v", idx.Name(), len(want), root)
	}
	live := make(map[int]storage.RowVersion, len(want))
	for pos, row := range heap.Versions {
		row = heap.Headers.Apply(row)
		if visibility.LiveVersion(row, frontier, heap.Ends, nil) {
			live[pos] = row
		}
	}
	entries := make(map[int64]storage.IndexEntry, len(want))
	for _, entry := range root.Entries {
		row, current := live[entry.Position]
		if !current || entry.Row != row.Row || entry.Version != row.Version || len(entry.Keys) != 1 {
			t.Fatalf("%s: key does not identify one distinct live row/version/position: %+v", idx.Name(), entry)
		}
		delete(live, entry.Position)
		id, err := row.Values[0].Integer()
		path, present := want[id]
		if _, duplicate := entries[id]; err != nil || !present || duplicate {
			t.Fatalf("%s: unexpected fixture id %d (%v)", idx.Name(), id, err)
		}
		value := entry.Keys[0]
		// Value == proves the boxed path and descriptor, not just equal text.
		if value != row.Values[1] || value.Type() != typ || value.IsNull() != path.null {
			t.Fatalf("%s: id %d has no exact typed heap datum", idx.Name(), id)
		}
		if !path.null {
			text, err := typ.Output(t.Context(), value)
			if err != nil || text != path.text {
				t.Fatalf("%s: id %d path = %q (%v), want %q", idx.Name(), id, text, err, path.text)
			}
		}
		entries[id] = entry
	}
	if len(live) != 0 || len(entries) != len(want) {
		t.Fatalf("%s: %d live rows unindexed, %d indexed ids, want %d", idx.Name(), len(live), len(entries), len(want))
	}
	return pub, entries
}

func ltreeGiSTHoldRoot(t *testing.T, root *storage.IndexRoot) func() {
	t.Helper()
	backing, construction := root.Entries, root.Construction
	before := gistCopyEntries(root)
	keys := make([]*sqltype.Value, len(backing))
	for i, entry := range backing {
		keys[i] = &entry.Keys[0]
	}
	return func() {
		t.Helper()
		if root.Construction != construction || len(root.Entries) != len(backing) ||
			len(backing) > 0 && &root.Entries[0] != &backing[0] {
			t.Fatal("retained root changed construction or entry backing")
		}
		for i, entry := range root.Entries {
			old := before[i]
			if entry.Row != old.Row || entry.Version != old.Version || entry.Position != old.Position ||
				!slices.Equal(entry.Keys, old.Keys) || &entry.Keys[0] != keys[i] {
				t.Fatalf("retained root changed entry or key backing %d", i)
			}
		}
	}
}

type ltreeGiSTCanceledScan struct {
	cancel   context.CancelFunc
	visited  int
	finished bool
}

func (*ltreeGiSTCanceledScan) ScanStart(int, catalog.IndexMethod) {}
func (p *ltreeGiSTCanceledScan) ScanDone(visited int) {
	p.visited = visited
	p.cancel()
}
func (p *ltreeGiSTCanceledScan) ScanFinish(int, catalog.IndexMethod) { p.finished = true }

func TestLtreeGiSTLogicalMembership(t *testing.T) {
	e := engine.New()
	ltreeGiSTInstall(t, e)
	for _, q := range []string{
		"CREATE TABLE ltree_gist_guard(id integer PRIMARY KEY)",
		"CREATE TABLE ltree_gist_rows(id integer CHECK(id > 0), v ltree_root.ltree, guard integer REFERENCES ltree_gist_guard INITIALLY DEFERRED)",
		"INSERT INTO ltree_gist_rows(id,v) VALUES (1,'Top.leaf5.Child'),(2,'Top.leaf10.Child'),(3,'Top.leaf5.Child'),(4,NULL),(5,'')",
		"CREATE INDEX ltree_gist_rows_i ON ltree_gist_rows USING gist(v)",
		"CREATE TABLE ltree_gist_empty(id integer, v ltree_root.ltree)",
		"CREATE INDEX ltree_gist_empty_i ON ltree_gist_empty USING gist(v ltree_root.gist_ltree_ops(siglen=4))",
	} {
		enginetest.Run(t, e, q)
	}
	view := e.CatalogRead()
	class := ltreeGiSTClass(t, view)
	parent, idx := gistCopyRelation(t, e, "ltree_gist_rows"), gistCopyRelation(t, e, "ltree_gist_rows_i")
	other, otherIdx := gistCopyRelation(t, e, "ltree_gist_empty"), gistCopyRelation(t, e, "ltree_gist_empty_i")
	if idx.SQLIndex.Keys[0].ExplicitClass || !otherIdx.SQLIndex.Keys[0].ExplicitClass {
		t.Fatal("fixtures did not bind both default and explicit classes")
	}
	want := map[int64]ltreeGiSTPath{1: {text: ltreeGiSTMatch}, 2: {text: ltreeGiSTCollision}, 3: {text: ltreeGiSTMatch}, 4: {null: true}, 5: {}}
	original, before := ltreeGiSTMembership(t, e, parent, idx, class, want)
	defer ltreeGiSTHoldRoot(t, original.root)()
	empty, _ := ltreeGiSTMembership(t, e, other, otherIdx, class, nil)
	defer ltreeGiSTHoldRoot(t, empty.root)()
	enginetest.Run(t, e, "INSERT INTO ltree_gist_empty VALUES(73,'Other')")
	otherWant := map[int64]ltreeGiSTPath{73: {text: "Other"}}
	unaffected, _ := ltreeGiSTMembership(t, e, other, otherIdx, class, otherWant)
	if unaffected.root == empty.root {
		t.Fatal("inserting into a genuinely empty build did not replace its root")
	}
	defer ltreeGiSTHoldRoot(t, unaffected.root)()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	progress := &ltreeGiSTCanceledScan{cancel: cancel}
	eval := &exec.Context{EvalStatement: exec.EvalStatement{Context: ctx, Catalog: view}}
	candidate, err := index.BuildRelationIndexRoot(eval, parent, idx, catalog.GistMethod, original.heap, &index.BuildCapture{Progress: progress})
	if !errors.Is(err, context.Canceled) || candidate != nil || progress.visited != 1 || progress.finished {
		t.Fatalf("build did not cancel after the first real key: %v, %v, %+v", err, candidate, progress)
	}
	if current, _ := ltreeGiSTMembership(t, e, parent, idx, class, want); current != original {
		t.Fatal("canceled construction replaced the committed heap or root")
	}

	// The relation handle is mutable; retain the published heap view itself.
	e.Mu.Lock()
	priorVersions, priorHeaders, priorEnds := original.heap.Versions, original.heap.Headers, original.heap.Ends
	priorFrontier := e.Visibility.CommitSeq()
	e.Mu.Unlock()

	enginetest.Run(t, e, "UPDATE ltree_gist_rows SET v='Top.leaf5.Child' WHERE id=2")
	want[2] = ltreeGiSTPath{text: ltreeGiSTMatch}
	updated, after := ltreeGiSTMembership(t, e, parent, idx, class, want)
	if updated.root == original.root {
		t.Fatal("UPDATE did not publish a new GiST root")
	}
	previous, changed := before[2], after[2]
	if changed.Row != previous.Row || changed.Version <= previous.Version || changed.Keys[0] == previous.Keys[0] {
		t.Fatalf("UPDATE did not retain RowID and replace the version and key: before %+v, after %+v", previous, changed)
	}
	// Ordinary replacements can reuse their predecessor's heap slot. The
	// membership check matched this position to the new head; its birth must
	// now be committed, not merely visible through the private-row rule.
	e.Mu.Lock()
	born := updated.heap.Versions[changed.Position].Born
	frontier := e.Visibility.CommitSeq()
	e.Mu.Unlock()
	if born <= priorFrontier || born > frontier {
		t.Fatalf("updated GiST slot %d has birth %d, want a commit in (%d, %d]", changed.Position, born, priorFrontier, frontier)
	}
	for id, old := range before {
		row := priorHeaders.Apply(priorVersions[old.Position])
		rowID, err := row.Values[0].Integer()
		if err != nil || rowID != id || row.Row != old.Row || row.Version != old.Version ||
			row.Values[1] != old.Keys[0] || !visibility.LiveVersion(row, priorFrontier, priorEnds, nil) {
			t.Fatalf("retained GiST entry for id %d no longer matches its prior committed heap slot %d", id, old.Position)
		}
		if kept := after[id]; id != 2 && (kept.Row != old.Row || kept.Version != old.Version) {
			t.Fatalf("UPDATE changed unrelated id %d's row/version tags: before %+v, after %+v", id, old, kept)
		}
	}
	defer ltreeGiSTHoldRoot(t, updated.root)()

	s := enginetest.StartSession(t, e, nil)
	assertPublished := func(wanted ltreeGiSTPublication) {
		t.Helper()
		if current, _ := ltreeGiSTMembership(t, e, parent, idx, class, want); current != wanted {
			t.Fatal("uncommitted, failed or canceled work changed the published heap/root")
		}
	}
	enginetest.SessionSQL(t, s, "BEGIN")
	enginetest.SessionSQL(t, s, "INSERT INTO ltree_gist_rows(id,v) VALUES(6,'First'),(7,'Second')")
	enginetest.SessionSQL(t, s, "UPDATE ltree_gist_rows SET v=NULL WHERE id=1")
	assertPublished(updated)
	enginetest.SessionSQL(t, s, "ROLLBACK")
	assertPublished(updated)

	enginetest.SessionSQL(t, s, "BEGIN")
	enginetest.SessionSQL(t, s, "INSERT INTO ltree_gist_rows(id,v) VALUES(6,'Top'),(7,'Leaf')")
	enginetest.SessionSQL(t, s, "DELETE FROM ltree_gist_rows WHERE id=3")
	enginetest.SessionSQL(t, s, "SAVEPOINT ltree_gist_saved")
	enginetest.SessionSQL(t, s, "UPDATE ltree_gist_rows SET v=NULL WHERE id=1")
	enginetest.SessionSQL(t, s, "INSERT INTO ltree_gist_rows(id,v) VALUES(8,'Discarded')")
	enginetest.SessionSQL(t, s, "ROLLBACK TO ltree_gist_saved")
	assertPublished(updated)
	enginetest.SessionSQL(t, s, "COMMIT")
	want[6], want[7] = ltreeGiSTPath{text: "Top"}, ltreeGiSTPath{text: "Leaf"}
	delete(want, 3)
	committed, _ := ltreeGiSTMembership(t, e, parent, idx, class, want)
	if committed.root == updated.root {
		t.Fatal("committed savepoint survivors did not replace the root")
	}
	defer ltreeGiSTHoldRoot(t, committed.root)()

	// Both batch values are valid paths; failure is in actual row execution.
	_, err = enginetest.Execute(e, t.Context(), enginetest.Statement(t, "INSERT INTO ltree_gist_rows(id,v) VALUES(9,'Valid'),(-1,'Rejected')"), nil)
	enginetest.State(t, err, "23514")
	assertPublished(committed)

	// The deferred FK lets statement Finish accept both row/key outputs, then
	// rejects the actual transaction publication rather than a literal or plan.
	ref := enginetest.TransactionBegin(t, s)
	enginetest.SessionSQL(t, s, "INSERT INTO ltree_gist_rows(id,v,guard) VALUES(9,'Valid',NULL),(10,'Rejected',73)")
	assertPublished(committed)
	op := enginetest.TransactionOperation(t, s)
	_, err = e.Commit(op, ref)
	op.Done()
	enginetest.State(t, err, "23503")
	assertPublished(committed)
	enginetest.LockEmpty(t, e)

	// Cancel a real commit after accepting its private writes. No scheduler
	// timing or count of context checks is needed to exercise this boundary.
	ref = enginetest.TransactionBegin(t, s)
	enginetest.SessionSQL(t, s, "INSERT INTO ltree_gist_rows(id,v) VALUES(9,'Canceled'),(10,'Canceled')")
	commitContext, stop := context.WithCancel(t.Context())
	op, err = s.Acquire(commitContext)
	stop()
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.Commit(op, ref)
	op.Done()
	if !errors.Is(err, context.Canceled) || s.Transactions.Ref == ref {
		t.Fatal("canceled commit did not discard the accepted private incarnation", err)
	}
	assertPublished(committed)
	enginetest.LockEmpty(t, e)

	enginetest.SessionSQL(t, s, "INSERT INTO ltree_gist_rows(id,v) VALUES(9,'Retried')")
	want[9] = ltreeGiSTPath{text: "Retried"}
	if current, _ := ltreeGiSTMembership(t, e, parent, idx, class, want); current.root == committed.root {
		t.Fatal("valid retry did not publish after deferred failure and cancellation")
	}
	if current, _ := ltreeGiSTMembership(t, e, other, otherIdx, class, otherWant); current != unaffected {
		t.Fatal("unrelated GiST heap or root changed")
	}
	enginetest.LockEmpty(t, e)
}
