package core_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

func TestBtreeGiSTNetworkCandidates(t *testing.T) {
	e := engine.New()
	for _, ddl := range []string{
		"CREATE EXTENSION btree_gist",
		"CREATE TABLE gist_network_rows(id int, o oid, n inet, c cidr, m macaddr, m8 macaddr8, u uuid)",
		`INSERT INTO gist_network_rows VALUES
		 (1,0,'0.0.0.0/0','0.0.0.0/0','00:00:00:00:00:00','00:00:00:00:00:00:00:00','00000000-0000-0000-0000-000000000000'),
		 (2,1,'10.0.0.1/24','10.0.0.0/8','08:00:2b:01:02:02','08:00:2b:ff:fe:01:02:02','11111111-2222-3333-4444-555555555554'),
		 (3,2147483648,'10.0.0.2/24','10.1.0.0/24','08:00:2b:01:02:03','08:00:2b:ff:fe:01:02:03','11111111-2222-3333-4444-555555555555'),
		 (4,2147483648,'10.0.0.2/24','10.1.0.0/24','08:00:2b:01:02:03','08:00:2b:ff:fe:01:02:03','11111111-2222-3333-4444-555555555555'),
		 (5,4294967295,'2001:db8::1/64','192.168.1.0/24','ff:ff:ff:ff:ff:ff','ff:ff:ff:ff:ff:ff:ff:ff','ffffffff-ffff-ffff-ffff-ffffffffffff'),
		 (6,NULL,NULL,NULL,NULL,NULL,NULL)`,
		"CREATE INDEX gist_network_idx ON gist_network_rows USING gist(o,n,c,m,m8,u)",
	} {
		enginetest.Run(t, e, ddl)
	}
	idxAddr := enginetest.RoleTableRef(t, e, "gist_network_idx").Address
	root := e.Storage.IndexRoots[idxAddr]
	if root == nil || len(root.Entries) != 6 {
		t.Fatal("missing actual six-key network index membership")
	}
	view := e.CatalogRead()
	oidType, _ := view.LookupType(sqltype.Oid)
	inetType, _ := view.LookupType(sqltype.Inet)
	cidrType, _ := view.LookupType(sqltype.Cidr)
	macType, _ := view.LookupType(sqltype.Macaddr)
	mac8Type, _ := view.LookupType(sqltype.Macaddr8)
	uuidType, _ := view.LookupType(sqltype.UUID)

	want := [6][]int64{{1, 2}, {1, 2, 3, 4}, {3, 4}, {3, 4, 5}, {5}, {1, 2, 5}}
	for _, tc := range []struct {
		column string
		typ    *sqltype.Descriptor
		input  string
	}{
		{"o", oidType, "2147483648"},
		{"n", inetType, "10.0.0.2/24"},
		{"c", cidrType, "10.1.0.0/24"},
		{"m", macType, "08:00:2b:01:02:03"},
		{"m8", mac8Type, "08:00:2b:ff:fe:01:02:03"},
		{"u", uuidType, "11111111-2222-3333-4444-555555555555"},
	} {
		t.Run(tc.column, func(t *testing.T) {
			probe, err := tc.typ.Input(context.Background(), tc.input, -1)
			if err != nil {
				t.Fatal(err)
			}
			for strategy, op := range []string{"<", "<=", "=", ">=", ">", "<>"} {
				t.Run(fmt.Sprint(strategy+1), func(t *testing.T) {
					q, source, end := bloomCapture(t, e, "SELECT id FROM gist_network_rows WHERE "+tc.column+op+"$1::"+tc.typ.Name())
					defer end()
					if len(source.BtreeGiSTIndexes) != 1 || source.BtreeGiSTIndexes[0].Root != root {
						t.Fatal("capture did not borrow the published network index root", source.BtreeGiSTIndexes)
					}
					stage := hashFilterStage(t, q, source, []sqltype.Value{probe})
					defer stage.Close()
					assertBtreeGiSTCandidates(t, &stage, source, root, want[strategy])
				})
			}
		})
	}

	t.Run("cidr with gist_inet_ops uses candidates", func(t *testing.T) {
		enginetest.Run(t, e, "CREATE TABLE gist_cidr_inet_rows(id int, c cidr)")
		enginetest.Run(t, e, "INSERT INTO gist_cidr_inet_rows VALUES (1,'0.0.0.0/0'),(2,'10.1.0.0/24'),(3,'192.168.1.0/24'),(4,NULL)")
		enginetest.Run(t, e, "CREATE INDEX gist_cidr_inet_idx ON gist_cidr_inet_rows USING gist(c gist_inet_ops)")
		ciAddr := enginetest.RoleTableRef(t, e, "gist_cidr_inet_idx").Address
		ciRoot := e.Storage.IndexRoots[ciAddr]
		probe, err := cidrType.Input(context.Background(), "10.1.0.0/24", -1)
		if err != nil {
			t.Fatal(err)
		}
		q, source, end := bloomCapture(t, e, "SELECT id FROM gist_cidr_inet_rows WHERE c=$1::cidr")
		defer end()
		stage := hashFilterStage(t, q, source, []sqltype.Value{probe})
		defer stage.Close()
		assertBtreeGiSTCandidates(t, &stage, source, ciRoot, []int64{2})
	})

	t.Run("reversed probes and NULLs", func(t *testing.T) {
		for _, tc := range []struct {
			predicate string
			typ       *sqltype.Descriptor
			input     string
			want      []int64
		}{
			{"$1::oid > o", oidType, "2147483648", []int64{1, 2}},
			{"$1::inet < n", inetType, "10.0.0.2/24", []int64{5}},
			{"$1::cidr >= c", cidrType, "10.1.0.0/24", []int64{1, 2, 3, 4}},
			{"$1::uuid <> u", uuidType, "11111111-2222-3333-4444-555555555555", []int64{1, 2, 5}},
		} {
			probe, err := tc.typ.Input(context.Background(), tc.input, -1)
			if err != nil {
				t.Fatal(err)
			}
			q, source, end := bloomCapture(t, e, "SELECT id FROM gist_network_rows WHERE "+tc.predicate)
			stage := hashFilterStage(t, q, source, []sqltype.Value{probe})
			assertBtreeGiSTCandidates(t, &stage, source, root, tc.want)
			stage.Close()
			end()
		}
		q, source, end := bloomCapture(t, e, "SELECT id FROM gist_network_rows WHERE o = NULL")
		defer end()
		stage := hashFilterStage(t, q, source, nil)
		defer stage.Close()
		assertBtreeGiSTCandidates(t, &stage, source, root, nil)
	})

	t.Run("cross-type int4 with gist_oid_ops falls back safely", func(t *testing.T) {
		enginetest.Run(t, e, "CREATE TABLE gist_cross_oid(id int, i int)")
		enginetest.Run(t, e, "INSERT INTO gist_cross_oid VALUES (1,-1),(2,10),(3,NULL)")
		enginetest.Run(t, e, "CREATE INDEX gist_cross_oid_idx ON gist_cross_oid USING gist(i gist_oid_ops)")
		q, source, end := bloomCapture(t, e, "SELECT id FROM gist_cross_oid WHERE i=10")
		defer end()
		stage := hashFilterStage(t, q, source, nil)
		defer stage.Close()
		if source.Planner.ScanDecision.Method != plan.FullScan || stage.HashCandidates != nil {
			t.Fatal("cross-type int4/gist_oid_ops should fall back to full scan", source.Planner.ScanDecision)
		}
		assertBtreeGiSTFilterRows(t, &stage, []int64{2})
	})

	t.Run("cancellation", func(t *testing.T) {
		q, source, end := bloomCapture(t, e, "SELECT id FROM gist_network_rows WHERE u<='11111111-2222-3333-4444-555555555555'::uuid")
		defer end()
		filter := exec.HashQueryFilter(q.Root)
		exec.AdmitScan(q.Root, source)
		state := &exec.State{Source: source, HashFilter: filter, Frame: q.Root.(*plan.ProjectNode).Frame, Retain: true}
		base, cancel := context.WithCancel(context.Background())
		defer cancel()
		during := &bloomPhaseContext{cancelAtErrCheck: &cancelAtErrCheck{Context: base, cancel: cancel, at: 3}, phase: "btreeGiSTOccurrences"}
		failed, err := exec.OpenNode(during, state, filter)
		if !errors.Is(err, context.Canceled) || failed.HashCandidates != nil || failed.Source != nil {
			t.Fatal("interrupted network membership walk produced a partial stage", err)
		}
	})

	t.Run("update and delete visibility", func(t *testing.T) {
		q, old, end := bloomCapture(t, e, "SELECT id FROM gist_network_rows WHERE o=2147483648::oid")
		defer end()
		enginetest.Run(t, e, "UPDATE gist_network_rows SET o=2147483649 WHERE id=3")
		enginetest.Run(t, e, "DELETE FROM gist_network_rows WHERE id=4")
		enginetest.Run(t, e, "INSERT INTO gist_network_rows(id,o) VALUES(7,2147483648)")
		oldStage := hashFilterStage(t, q, old, nil)
		defer oldStage.Close()
		assertBtreeGiSTCandidates(t, &oldStage, old, root, []int64{3, 4})

		qNow, nowSource, endNow := bloomCapture(t, e, "SELECT id FROM gist_network_rows WHERE o=2147483648::oid")
		defer endNow()
		nowRoot := e.Storage.IndexRoots[idxAddr]
		nowStage := hashFilterStage(t, qNow, nowSource, nil)
		defer nowStage.Close()
		assertBtreeGiSTCandidates(t, &nowStage, nowSource, nowRoot, []int64{7})
	})
}
