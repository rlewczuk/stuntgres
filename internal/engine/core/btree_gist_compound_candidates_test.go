package core_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

func TestBtreeGiSTCompoundCandidates(t *testing.T) {
	e := engine.New()
	for _, ddl := range []string{
		"CREATE EXTENSION btree_gist",
		"CREATE TYPE cg_cand_enum AS ENUM('z','a','m')",
		"ALTER TYPE cg_cand_enum ADD VALUE 'q' BEFORE 'a'",
		"CREATE TABLE gist_compound_rows(id int, b bit(3), v varbit, e cg_cand_enum, m money)",
		`INSERT INTO gist_compound_rows VALUES
		 (1,'000','','z','-92233720368547758.08'),
		 (2,'011','0','q','-0.01'),
		 (3,'100','00','a','0.00'),
		 (4,'100','01','a','0.01'),
		 (5,'111','1','m','0.01'),
		 (6,NULL,'10',NULL,'92233720368547758.07'),
		 (7,NULL,NULL,NULL,NULL)`,
		"CREATE INDEX gist_compound_idx ON gist_compound_rows USING gist(b,v,e,m)",
	} {
		enginetest.Run(t, e, ddl)
	}
	idxAddr := enginetest.RoleTableRef(t, e, "gist_compound_idx").Address
	root := e.Storage.IndexRoots[idxAddr]
	if root == nil || len(root.Entries) != 7 {
		t.Fatal("missing actual four-key compound index membership")
	}
	view := e.CatalogRead()
	enumAddr := view.NameAddress(ids.NameKey{ClassID: ids.TypeClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PublicNamespaceOID}, Name: "cg_cand_enum"})
	enumType := view.MustType(enumAddr).SQLType
	bitType, _ := view.LookupType(sqltype.Bit)
	vbitType, _ := view.LookupType(sqltype.VarBit)
	moneyType, _ := view.LookupType(sqltype.Money)

	for _, tc := range []struct {
		column string
		typ    *sqltype.Descriptor
		typmod int32
		input  string
		want   [6][]int64
	}{
		{"b", bitType, 3, "100", [6][]int64{{1, 2}, {1, 2, 3, 4}, {3, 4}, {3, 4, 5}, {5}, {1, 2, 5}}},
		{"v", vbitType, -1, "00", [6][]int64{{1, 2}, {1, 2, 3}, {3}, {3, 4, 5, 6}, {4, 5, 6}, {1, 2, 4, 5, 6}}},
		{"e", enumType, -1, "a", [6][]int64{{1, 2}, {1, 2, 3, 4}, {3, 4}, {3, 4, 5}, {5}, {1, 2, 5}}},
		{"m", moneyType, -1, "0.01", [6][]int64{{1, 2, 3}, {1, 2, 3, 4, 5}, {4, 5}, {4, 5, 6}, {6}, {1, 2, 3, 6}}},
	} {
		t.Run(tc.column, func(t *testing.T) {
			probe, err := tc.typ.Input(context.Background(), tc.input, tc.typmod)
			if err != nil {
				t.Fatal(err)
			}
			for strategy, op := range []string{"<", "<=", "=", ">=", ">", "<>"} {
				t.Run(fmt.Sprint(strategy+1), func(t *testing.T) {
					q, source, end := bloomCapture(t, e, "SELECT id FROM gist_compound_rows WHERE "+tc.column+op+"$1")
					defer end()
					if len(source.BtreeGiSTIndexes) != 1 || source.BtreeGiSTIndexes[0].Root != root {
						t.Fatal("capture did not borrow the published compound index root", source.BtreeGiSTIndexes)
					}
					stage := hashFilterStage(t, q, source, []sqltype.Value{probe})
					defer stage.Close()
					assertBtreeGiSTCandidates(t, &stage, source, root, tc.want[strategy])
				})
			}
		})
	}

	t.Run("reversed probes and NULLs", func(t *testing.T) {
		for _, tc := range []struct {
			predicate string
			typ       *sqltype.Descriptor
			typmod    int32
			input     string
			want      []int64
		}{
			{"$1 > b", bitType, 3, "100", []int64{1, 2}},
			{"$1 < v", vbitType, -1, "00", []int64{4, 5, 6}},
			{"$1 >= e", enumType, -1, "a", []int64{1, 2, 3, 4}},
			{"$1 <> m", moneyType, -1, "0.01", []int64{1, 2, 3, 6}},
		} {
			probe, err := tc.typ.Input(context.Background(), tc.input, tc.typmod)
			if err != nil {
				t.Fatal(err)
			}
			q, source, end := bloomCapture(t, e, "SELECT id FROM gist_compound_rows WHERE "+tc.predicate)
			stage := hashFilterStage(t, q, source, []sqltype.Value{probe})
			assertBtreeGiSTCandidates(t, &stage, source, root, tc.want)
			stage.Close()
			end()
		}
		q, source, end := bloomCapture(t, e, "SELECT id FROM gist_compound_rows WHERE m = NULL")
		defer end()
		stage := hashFilterStage(t, q, source, nil)
		defer stage.Close()
		assertBtreeGiSTCandidates(t, &stage, source, root, nil)
	})

	t.Run("cross-type bit with gist_vbit_ops falls back safely", func(t *testing.T) {
		enginetest.Run(t, e, "CREATE TABLE gist_cross_bit(id int, b bit(3))")
		enginetest.Run(t, e, "INSERT INTO gist_cross_bit VALUES (1,'000'),(2,'100'),(3,NULL)")
		enginetest.Run(t, e, "CREATE INDEX gist_cross_bit_idx ON gist_cross_bit USING gist(b gist_vbit_ops)")
		q, source, end := bloomCapture(t, e, "SELECT id FROM gist_cross_bit WHERE b='100'::bit(3)")
		defer end()
		stage := hashFilterStage(t, q, source, nil)
		defer stage.Close()
		if source.Planner.ScanDecision.Method != plan.FullScan || stage.HashCandidates != nil {
			t.Fatal("cross-type bit/gist_vbit_ops should fall back to full scan", source.Planner.ScanDecision)
		}
		assertBtreeGiSTFilterRows(t, &stage, []int64{2})
	})

	t.Run("cancellation", func(t *testing.T) {
		q, source, end := bloomCapture(t, e, "SELECT id FROM gist_compound_rows WHERE e<='a'::cg_cand_enum")
		defer end()
		filter := exec.HashQueryFilter(q.Root)
		exec.AdmitScan(q.Root, source)
		state := &exec.State{Source: source, HashFilter: filter, Frame: q.Root.(*plan.ProjectNode).Frame, Retain: true}
		base, cancel := context.WithCancel(context.Background())
		defer cancel()
		during := &bloomPhaseContext{cancelAtErrCheck: &cancelAtErrCheck{Context: base, cancel: cancel, at: 3}, phase: "btreeGiSTOccurrences"}
		failed, err := exec.OpenNode(during, state, filter)
		if !errors.Is(err, context.Canceled) || failed.HashCandidates != nil || failed.Source != nil {
			t.Fatal("interrupted compound membership walk produced a partial stage", err)
		}
	})

	t.Run("update and delete visibility", func(t *testing.T) {
		q, old, end := bloomCapture(t, e, "SELECT id FROM gist_compound_rows WHERE m='0.01'::money")
		defer end()
		enginetest.Run(t, e, "UPDATE gist_compound_rows SET m='0.02' WHERE id=4")
		enginetest.Run(t, e, "DELETE FROM gist_compound_rows WHERE id=5")
		enginetest.Run(t, e, "INSERT INTO gist_compound_rows(id,m) VALUES(8,'0.01')")
		oldStage := hashFilterStage(t, q, old, nil)
		defer oldStage.Close()
		assertBtreeGiSTCandidates(t, &oldStage, old, root, []int64{4, 5})

		qNow, nowSource, endNow := bloomCapture(t, e, "SELECT id FROM gist_compound_rows WHERE m='0.01'::money")
		defer endNow()
		nowRoot := e.Storage.IndexRoots[idxAddr]
		nowStage := hashFilterStage(t, qNow, nowSource, nil)
		defer nowStage.Close()
		assertBtreeGiSTCandidates(t, &nowStage, nowSource, nowRoot, []int64{8})
	})
}
