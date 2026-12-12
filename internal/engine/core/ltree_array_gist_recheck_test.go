package core_test

import (
	"bytes"
	"context"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/storage"
)

func ltreeArrayGiSTTestRoot(t *testing.T, e *core.Engine, name string) (*catalog.Relation, *storage.IndexRoot) {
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

func TestLtreeArrayGiSTRecheck(t *testing.T) {
	for _, tc := range []struct {
		name      string
		siglenOpt string
		checkPrune bool
	}{
		{"siglen1", "(siglen=1)", false},
		{"siglen28", "(siglen=28)", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := engine.New()
			enginetest.Run(t, e, "CREATE EXTENSION ltree")
			enginetest.Run(t, e, "CREATE TABLE la_rec(id int NOT NULL, v ltree[])")
			enginetest.Run(t, e, `INSERT INTO la_rec VALUES
				(1, '{Top.Z}'),
				(2, '{Z.Top}'),
				(3, '{Other}'),
				(4, '{}'),
				(5, NULL)`)
			enginetest.Run(t, e, "CREATE INDEX la_rec_i ON la_rec USING gist(v gist__ltree_ops"+tc.siglenOpt+")")
			_, root := ltreeArrayGiSTTestRoot(t, e, "la_rec_i")

			// Forward query: {Z.Top} has identical label bits to {Top.Z} even at siglen=28,
			// so it MUST survive signature selection and then be removed by exact residual Filter.
			query, source, release := bloomCapture(t, e, "SELECT id FROM la_rec WHERE v ~ 'Top.Z'::lquery")
			stage := hashFilterStage(t, query, source, nil)
			sel := stage.HashCandidates
			if source.Planner.ScanDecision.Method != plan.LtreeArrayGiSTCandidates || sel == nil || sel.GiST != root {
				stage.Close()
				release()
				t.Fatal("LtreeArrayGiST candidate path was not admitted", source.Planner.ScanDecision, sel)
			}
			hasRow1, hasRow2, hasNull := false, false, false
			for _, occ := range sel.Occurrences {
				row := source.Heap.Committed[source.RawIndex(occ)]
				switch {
				case row.Row == root.Entries[0].Row && row.Version == root.Entries[0].Version:
					hasRow1 = true
				case row.Row == root.Entries[1].Row && row.Version == root.Entries[1].Version:
					hasRow2 = true
				case row.Row == root.Entries[4].Row && row.Version == root.Entries[4].Version:
					hasNull = true
				}
			}
			if !hasRow1 || !hasRow2 || hasNull {
				stage.Close()
				release()
				t.Fatalf("candidate set mismatch: hasRow1=%t hasRow2=%t hasNull=%t occs=%v", hasRow1, hasRow2, hasNull, sel.Occurrences)
			}
			if tc.checkPrune && len(sel.Occurrences) != 2 {
				stage.Close()
				release()
				t.Fatalf("at siglen=28 expected exactly 2 candidates ({Top.Z} and {Z.Top}), got %v", sel.Occurrences)
			}
			if err := stage.Drain(context.Background()); err != nil || stage.Count() != 1 {
				stage.Close()
				release()
				t.Fatalf("exact residual did not filter false positive {Z.Top}: count=%d err=%v", stage.Count(), err)
			}
			stage.Close()
			release()

			// Commuted orientation also uses LtreeArrayGiSTCandidates.
			qRev, sRev, rRev := bloomCapture(t, e, "SELECT id FROM la_rec WHERE 'Top.Z'::lquery ~ v")
			stRev := hashFilterStage(t, qRev, sRev, nil)
			if sRev.Planner.ScanDecision.Method != plan.LtreeArrayGiSTCandidates || stRev.HashCandidates == nil || stRev.HashCandidates.GiST != root {
				stRev.Close()
				rRev()
				t.Fatal("commuted query did not use LtreeArrayGiSTCandidates")
			}
			if err := stRev.Drain(context.Background()); err != nil || stRev.Count() != 1 {
				stRev.Close()
				rRev()
				t.Fatalf("commuted query wrong count: %d %v", stRev.Count(), err)
			}
			stRev.Close()
			rRev()

			// Conservative ltxtquery negation (!Top | Other) must not prune matching row 3 ({Other}).
			qNeg, sNeg, rNeg := bloomCapture(t, e, "SELECT id FROM la_rec WHERE v @ '!Top | Other'::ltxtquery")
			stNeg := hashFilterStage(t, qNeg, sNeg, nil)
			if sNeg.Planner.ScanDecision.Method != plan.LtreeArrayGiSTCandidates {
				stNeg.Close()
				rNeg()
				t.Fatal("ltxtquery did not use LtreeArrayGiSTCandidates")
			}
			if err := stNeg.Drain(context.Background()); err != nil || stNeg.Count() != 1 {
				stNeg.Close()
				rNeg()
				t.Fatalf("ltxtquery negation wrong count: %d %v", stNeg.Count(), err)
			}
			stNeg.Close()
			rNeg()

			// Unsafe query array ('{NULL}'::lquery[]) falls back cleanly to exact heap evaluation.
			qBad, sBad, rBad := bloomCapture(t, e, "SELECT id FROM la_rec WHERE v ? '{NULL}'::lquery[]")
			stBad := hashFilterStage(t, qBad, sBad, nil)
			if stBad.HashCandidates != nil {
				stBad.Close()
				rBad()
				t.Fatal("invalid query array should have fallen back to exact scan")
			}
			stBad.Close()
			rBad()

			// Restored engine uses its own destination captured sidecar.
			var buf bytes.Buffer
			if err := engine.Dump(context.Background(), e, &buf); err != nil {
				t.Fatal(err)
			}
			dest := engine.New()
			if err := engine.Restore(context.Background(), dest, bytes.NewReader(buf.Bytes())); err != nil {
				t.Fatal(err)
			}
			_, destRoot := ltreeArrayGiSTTestRoot(t, dest, "la_rec_i")
			qDest, sDest, rDest := bloomCapture(t, dest, "SELECT id FROM la_rec WHERE v <@ 'Top'::ltree")
			stDest := hashFilterStage(t, qDest, sDest, nil)
			if sDest.Planner.ScanDecision.Method != plan.LtreeArrayGiSTCandidates || stDest.HashCandidates == nil || stDest.HashCandidates.GiST != destRoot || destRoot == root {
				stDest.Close()
				rDest()
				t.Fatal("restored engine did not use destination sidecar")
			}
			if err := stDest.Drain(context.Background()); err != nil || stDest.Count() != 1 {
				stDest.Close()
				rDest()
				t.Fatalf("restored query wrong count: %d %v", stDest.Count(), err)
			}
			stDest.Close()
			rDest()
		})
	}
}
