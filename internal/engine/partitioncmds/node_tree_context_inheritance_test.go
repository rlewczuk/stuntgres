package partitioncmds_test

import (
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

func TestNodeTreeContextInheritanceProjection(t *testing.T) {
	e := engine.New()
	parent := inheritanceUnitRelation(e, "projection_parent", 22901, "a", "b")
	child := inheritanceUnitRelation(e, "projection_child", 22902, "b", "a")
	read := inheritanceUnitView(e, parent, child)
	input := analyze.LikeInput{Source: parent, TargetSlots: []int{1, 0}}
	leftRef := read.CatalogOwner().Domain.Ref(read.Epoch(), parent.Address())
	leftRef.Address.SubID = parent.Attributes[0]
	rightRef := read.CatalogOwner().Domain.Ref(read.Epoch(), child.Address())
	rightRef.Address.SubID = child.Attributes[1]
	left := plan.ColumnExpr{Info: expr.Info{Usage: parent.Columns[0].Usage}, Origin: leftRef, Slot: 0}
	right := plan.ColumnExpr{Info: expr.Info{Usage: child.Columns[1].Usage}, Origin: rightRef, Slot: 1}
	if same, err := analyze.CompareOwnerRowExpressions(left, right, input, child, read); err != nil || !same {
		t.Fatal("stable attribute/slot projection", same, err)
	}
	bad := left
	bad.Origin.Address.SubID = 99
	if _, err := analyze.CompareOwnerRowExpressions(bad, right, input, child, read); err == nil {
		t.Fatal("missing source attribute accepted")
	}
	bad = left
	bad.Slot = 2
	if _, err := analyze.CompareOwnerRowExpressions(bad, right, input, child, read); err == nil {
		t.Fatal("out-of-bounds source slot accepted")
	}
	foreign := engine.New().CatalogRead()
	bad = left
	bad.Origin = foreign.CatalogOwner().Domain.Ref(read.Epoch(), leftRef.Address)
	if _, err := analyze.CompareOwnerRowExpressions(bad, right, input, child, read); err == nil {
		t.Fatal("foreign domain row projection accepted")
	}
	badInput := input
	badInput.TargetSlots = []int{2, 0}
	if _, err := analyze.CompareOwnerRowExpressions(left, right, badInput, child, read); err == nil {
		t.Fatal("out-of-bounds destination projection accepted")
	}
	regclass, _ := read.LookupType(sqltype.Regclass)
	value := sqltype.String(regclass, "22901")
	payload, err := sqltype.NewNodeTreeConst(t.Context(), regclass.Usage(), value)
	if err != nil {
		t.Fatal(err)
	}
	literal := plan.LiteralExpr{Info: expr.Info{Usage: regclass.Usage(), ReleaseTree: payload}, Value: value}
	other := literal
	other.Value = sqltype.String(regclass, "22902")
	before, err := payload.AppendPayload(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if same, err := analyze.CompareOwnerRowExpressions(literal, other, input, child, read); err != nil || same {
		t.Fatal("row projection relocated an object Const", same, err)
	}
	if same, err := analyze.CompareOwnerRowExpressions(literal, literal, input, child, read); err != nil || !same {
		t.Fatal("unchanged Const rejected", same, err)
	}
	after, err := literal.ReleaseTree.AppendPayload(t.Context(), nil)
	if err != nil || string(after) != string(before) || literal.ReleaseTree != payload || literal.RegclassRef != (ids.ObjectRef{}) {
		t.Fatal("pure row validation mutated exact backing", err)
	}
}
