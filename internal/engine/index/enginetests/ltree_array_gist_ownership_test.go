package enginetests_test

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"sync/atomic"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/storage"
)

func ltreeArrayGiSTRoot(t *testing.T, e *core.Engine, name string) (*catalog.Relation, *storage.IndexRoot) {
	t.Helper()
	view := e.CatalogRead()
	ns := ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PublicNamespaceOID}
	rel := view.MustRelation(view.NameAddress(ids.NameKey{ClassID: ids.RelationClassID, Namespace: ns, Name: name}))
	root := e.Storage.IndexRoots[rel.Address()]
	if root == nil || root.LtreeArrayGiST == nil {
		t.Fatalf("missing LtreeArrayGiST sidecar on %s: %+v", name, root)
	}
	return rel, root
}

func cloneLtreeArraySigs(root *storage.IndexRoot) [][]byte {
	col := root.LtreeArrayGiST.Columns[0]
	out := make([][]byte, len(col.Signatures))
	for i, s := range col.Signatures {
		if s != nil {
			out[i] = append([]byte(nil), s...)
		}
	}
	return out
}

type ltreeCancelCtx struct {
	context.Context
	cancel context.CancelFunc
	at     int64
	checks atomic.Int64
}

func (c *ltreeCancelCtx) Err() error {
	if c.checks.Add(1) == c.at {
		c.cancel()
	}
	return c.Context.Err()
}

func TestLtreeArrayGiSTOwnership(t *testing.T) {
	e := engine.New()
	enginetest.Run(t, e, "CREATE EXTENSION ltree")
	enginetest.Run(t, e, "CREATE TABLE la_own(id int NOT NULL, v ltree[])")
	enginetest.Run(t, e, `INSERT INTO la_own VALUES
		(1, '[0:2]={Top.Z,Top.A,Top.Z}'),
		(2, '{Z.Top,A.Top}'),
		(3, '{}'),
		(4, NULL)`)
	enginetest.Run(t, e, "CREATE INDEX la_own_i ON la_own USING gist(v gist__ltree_ops(siglen=3))")

	idx, initial := ltreeArrayGiSTRoot(t, e, "la_own_i")
	parent := e.CatalogRead().MustRelation(idx.SQLIndex.Parent)
	store := e.Storage.Relations[parent.Address()]
	col := initial.LtreeArrayGiST.Columns[0]
	if col.Binding.Siglen != 3 || len(initial.Entries) != 4 || len(col.Signatures) != 4 ||
		initial.LtreeArrayGiST.Storage != store || initial.LtreeArrayGiST.Generation != store.Generation ||
		initial.LtreeArrayGiST.Prefix != len(store.Versions) {
		t.Fatal("unexpected initial sidecar state", col.Binding, initial.LtreeArrayGiST)
	}
	// Row 1 retains original bounds/duplicates; row 3 empty array has zeroed 3-byte sig; row 4 whole NULL has nil sig.
	out0, err := initial.Entries[0].Keys[0].Type().Output(context.Background(), initial.Entries[0].Keys[0])
	if err != nil || out0 != "[0:2]={Top.Z,Top.A,Top.Z}" {
		t.Fatal("original array datum mutated", out0, err)
	}
	if len(col.Signatures[0]) != 3 || len(col.Signatures[2]) != 3 || col.Signatures[3] != nil {
		t.Fatal("signature shape mismatch", col.Signatures)
	}
	if col.Signatures[2][0] != 0 || col.Signatures[2][1] != 0 || col.Signatures[2][2] != 0 {
		t.Fatal("empty array signature should be zero bits", col.Signatures[2])
	}
	beforeSigs := cloneLtreeArraySigs(initial)

	// Incremental INSERT reuses unchanged immutable signature slices without mutating predecessor.
	enginetest.Run(t, e, "INSERT INTO la_own VALUES (5, '{Other}')")
	_, afterInsert := ltreeArrayGiSTRoot(t, e, "la_own_i")
	if afterInsert == initial || len(afterInsert.Entries) != 5 {
		t.Fatal("insert did not publish new root", len(afterInsert.Entries))
	}
	for i := range 3 {
		if &afterInsert.LtreeArrayGiST.Columns[0].Signatures[i][0] != &initial.LtreeArrayGiST.Columns[0].Signatures[i][0] {
			t.Fatalf("unchanged row %d did not reuse immutable signature slice", i)
		}
	}
	if !reflect.DeepEqual(beforeSigs, cloneLtreeArraySigs(initial)) {
		t.Fatal("predecessor signatures mutated")
	}

	// Statement admission before COMMIT with savepoint rollback on invalid write.
	sess := enginetest.StartSession(t, e, nil)
	tx := enginetest.TransactionBegin(t, sess)
	enginetest.SessionSQL(t, sess, "SAVEPOINT sp1")
	op, err := sess.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	_, execErr := e.Execute(op, enginetest.Statement(t, "INSERT INTO la_own VALUES (6, '{Top.Z}'), (7, '{Top.Z,NULL}') RETURNING id"), 0, nil)
	op.Done()
	if execErr == nil {
		t.Fatal("expected 22004 error before RETURNING")
	}
	enginetest.SessionSQL(t, sess, "ROLLBACK TO SAVEPOINT sp1")
	enginetest.SessionSQL(t, sess, "INSERT INTO la_own VALUES (6, '{Top.Z}')")
	if !enginetest.TransactionEnd(t, sess, tx, true).Committed {
		t.Fatal("transaction did not commit after savepoint recovery")
	}
	_, afterCommit := ltreeArrayGiSTRoot(t, e, "la_own_i")
	if len(afterCommit.Entries) != 6 {
		t.Fatal("unexpected entry count after savepoint recovery", len(afterCommit.Entries))
	}

	// TRUNCATE publishes an empty bound sidecar.
	enginetest.Run(t, e, "TRUNCATE la_own")
	_, afterTrunc := ltreeArrayGiSTRoot(t, e, "la_own_i")
	if len(afterTrunc.Entries) != 0 || afterTrunc.LtreeArrayGiST.Prefix != 0 || len(afterTrunc.LtreeArrayGiST.Columns[0].Signatures) != 0 {
		t.Fatal("TRUNCATE did not publish empty bound sidecar", afterTrunc.LtreeArrayGiST)
	}
	enginetest.Run(t, e, "INSERT INTO la_own VALUES (1, '{Top.Z}'), (2, '{Other}')")

	// Dump/Restore into fresh engine remints storage/signatures with independent backing.
	_, preDump := ltreeArrayGiSTRoot(t, e, "la_own_i")
	var buf bytes.Buffer
	if err := engine.Dump(context.Background(), e, &buf); err != nil {
		t.Fatal(err)
	}
	dest := engine.New()
	if err := engine.Restore(context.Background(), dest, bytes.NewReader(buf.Bytes())); err != nil {
		t.Fatal(err)
	}
	_, restored := ltreeArrayGiSTRoot(t, dest, "la_own_i")
	if restored == preDump || restored.LtreeArrayGiST == preDump.LtreeArrayGiST ||
		restored.LtreeArrayGiST.Storage == preDump.LtreeArrayGiST.Storage ||
		&restored.LtreeArrayGiST.Columns[0].Signatures[0][0] == &preDump.LtreeArrayGiST.Columns[0].Signatures[0][0] {
		t.Fatal("destination restore shared source signature/storage backing")
	}

	// Deterministic cancellation during BuildLtreeArrayGiSTIndexRoot leaves state untouched.
	idxNow, rootNow := ltreeArrayGiSTRoot(t, e, "la_own_i")
	parentNow := e.CatalogRead().MustRelation(idxNow.SQLIndex.Parent)
	storeNow := e.Storage.Relations[parentNow.Address()]
	baseCtx, cancel := context.WithCancel(context.Background())
	cctx := &ltreeCancelCtx{Context: baseCtx, cancel: cancel, at: 3}
	built, err := index.BuildLtreeArrayGiSTIndexRoot(
		&exec.Context{EvalStatement: exec.EvalStatement{Context: cctx, Catalog: e.CatalogRead()}, EvalFrame: exec.EvalFrame{Scope: 1, Frame: 1}},
		parentNow, idxNow, storeNow, true, nil,
	)
	cancel()
	if built != nil || !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation did not abort build cleanly", built, err)
	}
	if e.Storage.IndexRoots[idxNow.Address()] != rootNow {
		t.Fatal("canceled build mutated live root")
	}
}
