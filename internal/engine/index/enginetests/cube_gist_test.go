package enginetests_test

import (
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
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/sqltype"
)

const cubeGiSTReversed = "(3,1),(1,4)"

func cubeGiSTClass(t *testing.T, view catalog.Read) *catalog.OperatorClass {
	t.Helper()
	ns := view.NameAddress(ids.NameKey{ClassID: ids.NamespaceClassID, Name: "cube_root"})
	class, ok := view.LookupOperatorClass(ns, 783, "gist_cube_ops")
	if !ok || !class.Default || !class.Origin.Valid(class.Address()) {
		t.Fatalf("missing installed default cube GiST class: %v", class)
	}
	return class
}

type cubeGiSTState struct {
	root *storage.IndexRoot
	heap *storage.Relation
}

// Internal SQL drives the genuine staging and Finish paths. Compare their
// actual publications to live heap versions, not to another generated root.
// An empty fixture string denotes typed NULL (the zero-dimensional cube is "()").
func cubeGiSTMembership(t *testing.T, e *core.Engine, parent, idx *catalog.Relation, class *catalog.OperatorClass, want map[int64]string) (cubeGiSTState, map[int64]storage.IndexEntry) {
	t.Helper()
	typ := parent.Columns[1].Usage.Type
	view := e.CatalogRead()
	identity, ok := view.IndexClass(class.Address().ObjectID)
	d := idx.SQLIndex
	if !ok || !typ.IsCube() || class.InputType != ids.OID(typ.ID()) || view.Get(class.Address()) != class ||
		d == nil || d.Method != catalog.GistMethod || d.MethodIdentity() != 783 || d.Parent != parent.Address() ||
		!d.Ready || !d.Valid || !d.Live || len(d.Keys) != 1 {
		t.Fatalf("%s: invalid cube GiST definition: %+v", idx.Name(), d)
	}
	key := d.Keys[0]
	if key.Attribute != parent.Attributes[1] || key.Derived != nil || !key.Class.SameIdentity(identity) || key.ClassOptions != (catalog.IndexClassOptions{}) {
		t.Fatalf("%s: wrong key/class capture: %+v", idx.Name(), key)
	}
	e.Mu.Lock()
	state := cubeGiSTState{root: e.Storage.IndexRoots[idx.Address()], heap: e.Storage.Relations[parent.Address()]}
	frontier := e.Visibility.CommitSeq()
	e.Mu.Unlock()
	root, heap := state.root, state.heap
	if root == nil || heap == nil || root.Hash != nil || root.Gin != nil || root.Brin != nil || root.Bloom != nil ||
		root.Membership != nil || root.RowEntries != nil || !index.ConstructionMatches(root, idx) || len(root.Entries) != len(want) {
		t.Fatalf("%s: expected %d exact logical GiST entries, got %+v", idx.Name(), len(want), root)
	}

	live := make(map[int]storage.RowVersion, len(want))
	for position, row := range heap.Versions {
		row = heap.Headers.Apply(row)
		if visibility.LiveVersion(row, frontier, heap.Ends, nil) {
			live[position] = row
		}
	}
	byID := make(map[int64]storage.IndexEntry, len(want))
	for _, entry := range root.Entries {
		row, ok := live[entry.Position]
		if !ok || entry.Row != row.Row || entry.Version != row.Version || len(entry.Keys) != 1 {
			t.Fatalf("%s: entry does not identify one distinct live version: %+v", idx.Name(), entry)
		}
		delete(live, entry.Position)
		id, err := row.Values[0].Integer()
		text, expected := want[id]
		if _, duplicate := byID[id]; err != nil || !expected || duplicate {
			t.Fatalf("%s: unexpected fixture id %d (%v)", idx.Name(), id, err)
		}
		value := sqltype.Null(typ)
		if text != "" {
			value, err = typ.Input(t.Context(), text, -1)
			if err != nil {
				t.Fatal(err)
			}
		}
		// Value equality (not SQL equality or deep equality) requires the exact
		// immutable boxed datum and descriptor of the heap slot, not a reparse.
		if entry.Keys[0].Type() != typ || entry.Keys[0] != row.Values[1] || !reflect.DeepEqual(row.Values[1], value) {
			t.Fatalf("%s: id %d did not retain its exact typed cube datum (%q)", idx.Name(), id, text)
		}
		byID[id] = entry
	}
	if len(live) != 0 || len(byID) != len(want) {
		t.Fatalf("%s: heap and key membership disagree: %d unindexed live versions, %d indexed ids", idx.Name(), len(live), len(byID))
	}
	return state, byID
}

func cubeGiSTHoldRoot(t *testing.T, root *storage.IndexRoot) func() {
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
			len(backing) != 0 && &root.Entries[0] != &backing[0] {
			t.Fatal("retained GiST construction or entry backing changed")
		}
		for i, entry := range root.Entries {
			old := before[i]
			if entry.Row != old.Row || entry.Version != old.Version || entry.Position != old.Position ||
				!slices.Equal(entry.Keys, old.Keys) || &entry.Keys[0] != keys[i] {
				t.Fatalf("retained GiST entry/key backing %d changed", i)
			}
		}
	}
}

type cubeGiSTCancelBuild struct {
	cancel   context.CancelFunc
	visited  int
	finished bool
}

func (*cubeGiSTCancelBuild) ScanStart(int, catalog.IndexMethod) {}
func (p *cubeGiSTCancelBuild) ScanDone(visited int) {
	p.visited = visited
	p.cancel()
}
func (p *cubeGiSTCancelBuild) ScanFinish(int, catalog.IndexMethod) { p.finished = true }

func TestCubeGiSTLogicalMembership(t *testing.T) {
	e := engine.New()
	for _, q := range []string{
		"CREATE SCHEMA cube_root",
		"CREATE EXTENSION cube WITH SCHEMA cube_root",
		"CREATE TABLE cube_rows(id integer CHECK(id > 0), v cube_root.cube)",
		"INSERT INTO cube_rows VALUES (1,'(3,1),(1,4)'), (2,'(3,1),(1,4)'), (3,NULL), (4,'(4,5)')",
		"CREATE INDEX cube_rows_i ON cube_rows USING gist(v)",
		"CREATE TABLE cube_empty(id integer, v cube_root.cube)",
		"CREATE INDEX cube_empty_i ON cube_empty USING gist(v cube_root.gist_cube_ops)",
	} {
		enginetest.Run(t, e, q)
	}
	view := e.CatalogRead()
	class := cubeGiSTClass(t, view)
	parent, idx := gistCopyRelation(t, e, "cube_rows"), gistCopyRelation(t, e, "cube_rows_i")
	other, otherIdx := gistCopyRelation(t, e, "cube_empty"), gistCopyRelation(t, e, "cube_empty_i")
	want := map[int64]string{1: cubeGiSTReversed, 2: cubeGiSTReversed, 3: "", 4: "(4,5)"}
	original, initial := cubeGiSTMembership(t, e, parent, idx, class, want)
	defer cubeGiSTHoldRoot(t, original.root)()
	empty, _ := cubeGiSTMembership(t, e, other, otherIdx, class, nil)
	if idx.SQLIndex.Keys[0].ExplicitClass || !otherIdx.SQLIndex.Keys[0].ExplicitClass {
		t.Fatal("fixture did not exercise default and explicit class binding")
	}
	enginetest.Run(t, e, "INSERT INTO cube_empty VALUES(73,'(7)')")
	otherWant := map[int64]string{73: "(7)"}
	unaffected, _ := cubeGiSTMembership(t, e, other, otherIdx, class, otherWant)
	if unaffected.root == empty.root || len(empty.root.Entries) != 0 {
		t.Fatal("insertion did not replace the empty root immutably")
	}
	defer cubeGiSTHoldRoot(t, unaffected.root)()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	progress := &cubeGiSTCancelBuild{cancel: cancel}
	eval := &exec.Context{EvalStatement: exec.EvalStatement{Context: ctx, Catalog: view}}
	candidate, err := index.BuildRelationIndexRoot(eval, parent, idx, catalog.GistMethod, original.heap, &index.BuildCapture{Progress: progress})
	if !errors.Is(err, context.Canceled) || candidate != nil || progress.visited != 1 || progress.finished {
		t.Fatalf("construction did not stop after the first real key: %v, %v, %+v", err, candidate, progress)
	}
	unchanged, _ := cubeGiSTMembership(t, e, parent, idx, class, want)
	if unchanged != original {
		t.Fatal("canceled build replaced the installed heap or root")
	}

	enginetest.Run(t, e, "UPDATE cube_rows SET v='(9,5)' WHERE id=1")
	want[1] = "(9,5)"
	updated, afterUpdate := cubeGiSTMembership(t, e, parent, idx, class, want)
	if updated.root == original.root || afterUpdate[1].Row != initial[1].Row || afterUpdate[1].Version == initial[1].Version || afterUpdate[2].Version != initial[2].Version {
		t.Fatal("UPDATE did not replace just the updated row's committed membership version")
	}
	defer cubeGiSTHoldRoot(t, updated.root)()
	enginetest.Run(t, e, "INSERT INTO cube_rows VALUES(5,'(1)')")
	enginetest.Run(t, e, "DELETE FROM cube_rows WHERE id=2")
	want[5] = "(1)"
	delete(want, 2)
	committed, _ := cubeGiSTMembership(t, e, parent, idx, class, want)
	if committed.root == updated.root {
		t.Fatal("INSERT/DELETE did not publish new membership")
	}
	defer cubeGiSTHoldRoot(t, committed.root)()

	s := enginetest.StartSession(t, e, nil)
	assertCommitted := func() {
		t.Helper()
		current, _ := cubeGiSTMembership(t, e, parent, idx, class, want)
		if current != committed {
			t.Fatal("private or failed effects replaced the committed heap/root")
		}
	}
	enginetest.SessionSQL(t, s, "BEGIN")
	enginetest.SessionSQL(t, s, "INSERT INTO cube_rows VALUES(6,'(0)')")
	enginetest.SessionSQL(t, s, "UPDATE cube_rows SET v=NULL WHERE id=1")
	assertCommitted()
	enginetest.SessionSQL(t, s, "ROLLBACK")
	assertCommitted()

	enginetest.SessionSQL(t, s, "BEGIN")
	enginetest.SessionSQL(t, s, "INSERT INTO cube_rows VALUES(6,'(2)')")
	enginetest.SessionSQL(t, s, "SAVEPOINT cube_saved")
	enginetest.SessionSQL(t, s, "DELETE FROM cube_rows WHERE id=1")
	enginetest.SessionSQL(t, s, "ROLLBACK TO cube_saved")
	assertCommitted()
	enginetest.SessionSQL(t, s, "COMMIT")
	want[6] = "(2)"
	survivors, _ := cubeGiSTMembership(t, e, parent, idx, class, want)
	if survivors.root == committed.root {
		t.Fatal("savepoint survivor did not publish")
	}
	defer cubeGiSTHoldRoot(t, survivors.root)()

	// The later CHECK violation has well-typed input, so this exercises the
	// execution path for an actual batch, not early rejection of a literal.
	for _, bad := range []struct{ sql, code string }{
		{"INSERT INTO cube_rows VALUES(9,'(1)'),(-1,'(2)')", "23514"},
		{"INSERT INTO cube_rows VALUES(9,'(1)'),(10,'(1,)')", "22P02"},
	} {
		_, err := enginetest.Execute(e, t.Context(), enginetest.Statement(t, bad.sql), nil)
		var diagnostic interface{ SQLState() string }
		if !errors.As(err, &diagnostic) || diagnostic.SQLState() != bad.code {
			t.Fatalf("failed batch: got %v, want SQLSTATE %s", err, bad.code)
		}
		if current, _ := cubeGiSTMembership(t, e, parent, idx, class, want); current != survivors {
			t.Fatal("rejected batch advanced heap or GiST root")
		}
	}
	if current, _ := cubeGiSTMembership(t, e, other, otherIdx, class, otherWant); current != unaffected {
		t.Fatal("unrelated GiST table's publication changed")
	}
	enginetest.LockEmpty(t, e)
}
