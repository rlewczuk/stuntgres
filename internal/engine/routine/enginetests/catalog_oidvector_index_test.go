package enginetests_test

import (
	"context"
	"errors"
	"stuntgres/internal/engine"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/sqltype"
	"testing"
)

func TestCatalogOIDVectorIndexClass(t *testing.T) {
	e := engine.New()
	view := e.CatalogRead()
	fact, ok := view.OperatorClass(10032)
	if !ok || fact.Name() != "oidvector_ops" || fact.Namespace().ObjectID != 11 || fact.Method != 403 || fact.Family != 1991 || fact.InputType != 30 || fact.StorageType != 0 || !fact.Default {
		t.Fatal("released class", fact)
	}
	class, ok := view.IndexClass(10032)
	if !ok {
		t.Fatal("class absent")
	}
	bound, err := routine.BindClassSupport(view, class)
	if err != nil {
		t.Fatal(err)
	}
	if support := bound.Support(1); support.Member != 10084 || support.Routine != 404 || support.Family != 1991 || support.Left != 30 || support.Right != 30 {
		t.Fatal("actual comparator association", support)
	}
	for strategy, operator := range []ids.OID{645, 647, 649, 648, 646} {
		member, ok := view.FamilyOperator(1991, 30, 30, int16(strategy+1), 's')
		if !ok || member.Address().ObjectID != ids.OID(10060+strategy) || member.Operator != operator || member.Method != 403 || member.SortFamily != 0 {
			t.Fatal("released vector operator", strategy, member)
		}
	}
	equalimage, ok := view.FamilySupport(1991, 30, 30, 4)
	if !ok || equalimage.Address().ObjectID != 10085 || equalimage.Function != 5051 {
		t.Fatal("equalimage association", equalimage)
	}
	procedure, ok := view.Procedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 404})
	if !ok || procedure.Builtin == nil || procedure.Result != 23 || string(procedure.Signature) != "30,30" || !procedure.Strict || !procedure.Display.Leakproof || procedure.Display.Source != "btoidvectorcmp" {
		t.Fatal("actual comparator declaration", procedure)
	}
	typ, _ := view.LookupType(sqltype.OidVector)
	comparison, err := routine.BindIndexOrdering(view, typ.Usage(), class)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		left, right []uint32
		sign        int
	}{{[]uint32{99}, []uint32{1, 2}, -1}, {nil, []uint32{0}, -1}, {[]uint32{2147483648}, []uint32{4294967295}, -1}, {[]uint32{1, 2}, []uint32{1, 2}, 0}} {
		a, err := sqltype.CatalogOIDVector(typ, tc.left)
		if err != nil {
			t.Fatal(err)
		}
		b, err := sqltype.CatalogOIDVector(typ, tc.right)
		if err != nil {
			t.Fatal(err)
		}
		sign, err := comparison.Compare(context.Background(), a, b, sqltype.InputEnvironment{})
		if err != nil || sign != tc.sign {
			t.Fatal(tc, sign, err)
		}
	}
	value, _ := sqltype.CatalogOIDVector(typ, []uint32{1})
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := comparison.Compare(canceled, value, value, sqltype.InputEnvironment{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	// Numeric coincidence does not transport a different engine's typed payload.
	other := engine.New()
	otherType, _ := other.CatalogRead().LookupType(sqltype.OidVector)
	foreign, _ := sqltype.CatalogOIDVector(otherType, []uint32{1})
	if otherType == typ {
		t.Fatal("engines share mutable type authority")
	}
	if _, err := comparison.Compare(context.Background(), foreign, value, sqltype.InputEnvironment{}); err == nil {
		t.Fatal("foreign generation admitted")
	}
	// Genuine provider selection cannot be replaced by a family with the same name.
	forged := sqltype.NewIndexClass(sqltype.IndexClassDefinition{OID: 10032, Method: 403, Family: 1989, Input: 30, Name: "oidvector_ops", FamilyName: "oid_ops"})
	if _, err := routine.BindClassSupport(view, forged); err == nil {
		t.Fatal("foreign family admitted")
	}
}
