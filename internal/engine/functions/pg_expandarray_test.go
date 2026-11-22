package functions

import (
	"context"
	"errors"
	"testing"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/sqltype"
)

func expandArrayTestNode(t *testing.T) (PGExpandArray, sqltype.Value) {
	t.Helper()
	types := arraySearchTestTypes()
	integer, array := types[sqltype.Int4], types[1007]
	seven, err := sqltype.Integer(integer, 7)
	if err != nil {
		t.Fatal(err)
	}
	eight, err := sqltype.Integer(integer, 8)
	if err != nil {
		t.Fatal(err)
	}
	value, err := sqltype.ArrayValue(array, []sqltype.ArrayDimension{{Lower: -2, Length: 3}}, []sqltype.Value{seven, sqltype.Null(integer), eight})
	if err != nil {
		t.Fatal(err)
	}
	shape, err := sqltype.RecordShape([]sqltype.CompositeMember{{Attribute: 1, Name: "x", Usage: integer.Usage()}, {Attribute: 2, Name: "n", Usage: integer.Usage()}})
	if err != nil {
		t.Fatal(err)
	}
	return PGExpandArray{Info: expr.Info{Usage: shape.Usage()}, Arg: arraySearchTestLiteral(value), ordinal: integer}, value
}

func TestPGExpandArrayCursor(t *testing.T) {
	n, value := expandArrayTestNode(t)
	ctx := context.Background()
	open := func(v sqltype.Value) expr.SourceCursor {
		t.Helper()
		cursor, err := openExpandArraySource(ctx, n.Usage.Type, v)
		if err != nil {
			t.Fatal(err)
		}
		return cursor
	}
	cursor, peer := open(value), open(value)
	if same, err := cursor.Value.SamePayload(ctx, value); err != nil || !same || cursor.Values != nil {
		t.Fatal("cursor must borrow immutable input", same, err)
	}
	check := func(row sqltype.Value, wantX, wantN int64, wantNull bool) {
		t.Helper()
		x, ordinal := row.CompositeField(0), row.CompositeField(1)
		if row.Type() != n.Usage.Type || x.Type() != value.Type().Element() || ordinal.Type() != n.ordinal || x.IsNull() != wantNull {
			t.Fatal("typed composite fields", row)
		}
		if !wantNull {
			if got, err := x.Integer(); err != nil || got != wantX {
				t.Fatal("x", got, err)
			}
		}
		if got, err := ordinal.Integer(); err != nil || got != wantN {
			t.Fatal("n", got, err)
		}
	}
	var first sqltype.Value
	for i, want := range []int64{7, 0, 8} {
		row, present, err := cursor.Next(ctx)
		if err != nil || !present || row.Type() != n.Usage.Type || row.CompositeField(0).Type() != value.Type().Element() {
			t.Fatal(i, row, present, err)
		}
		check(row, want, int64(i+1), i == 1)
		if i == 0 {
			first = row
		}
	}
	end, present, err := cursor.Next(ctx)
	if err != nil || present || !end.IsNull() || end.Type() != n.Usage.Type || cursor.Value.Type() != nil {
		t.Fatal("typed EOF must release payload", end, present, err)
	}
	row, present, err := peer.Next(ctx)
	if err != nil || !present || peer.Position != 1 {
		t.Fatal("independent cursor", row, present, err)
	}
	check(row, 7, 1, false)
	peer.Close()
	peer.Close()
	if peer.Value.Type() != nil || !peer.Exhausted {
		t.Fatal("close retains payload")
	}
	check(first, 7, 1, false)
	empty, err := sqltype.ArrayValue(value.Type(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []sqltype.Value{sqltype.Null(value.Type()), empty} {
		cursor := open(v)
		row, present, err := cursor.Next(ctx)
		if err != nil || present || !row.IsNull() || row.Type() != n.Usage.Type || cursor.Value.Type() != nil {
			t.Fatal("empty source", row, present, err)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := openExpandArraySource(cancelled, n.Usage.Type, value); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	cursor = open(value)
	if _, _, err := cursor.Next(cancelled); !errors.Is(err, context.Canceled) || cursor.Value.Type() != nil {
		t.Fatal("cancel must release payload", err)
	}
}

func TestPGExpandArrayProtocols(t *testing.T) {
	n, value := expandArrayTestNode(t)
	if err := n.Validate(); err != nil {
		t.Fatal(err)
	}
	rebuilt, err := n.Rebuild(n.Info, n.Children())
	if err != nil || rebuilt.ResultUsage().Type != n.Usage.Type || !n.SameSourceOccurrence(rebuilt) {
		t.Fatal("rebuild lost occurrence shape", err)
	}
	foreign, foreignValue := expandArrayTestNode(t)
	if foreign.Usage.Type == n.Usage.Type || foreignValue.Type().Element() == value.Type().Element() {
		t.Fatal("fixture must have distinct descriptor generations")
	}
	if _, err := n.Rebuild(n.Info, foreign.Children()); err == nil {
		t.Fatal("accepted foreign element generation")
	}
	if _, err := n.Rebuild(foreign.Info, n.Children()); err == nil {
		t.Fatal("accepted foreign output generation")
	}
	mixed := n
	mixed.ordinal = foreign.ordinal
	if err := mixed.Validate(); err == nil {
		t.Fatal("accepted foreign ordinal generation")
	}
	if _, err := n.Rebuild(n.Info, nil); err == nil {
		t.Fatal("accepted missing argument")
	}
	if _, err := openExpandArraySource(context.Background(), n.Usage.Type, foreignValue); err == nil {
		t.Fatal("cursor accepted foreign input generation")
	}
	cursor, err := openExpandArraySource(context.Background(), n.Usage.Type, value)
	if err != nil {
		t.Fatal(err)
	}
	cursor.Type = foreign.Usage.Type
	if _, _, err := cursor.Next(context.Background()); err == nil || cursor.Value.Type() != nil {
		t.Fatal("generation error must release input", err)
	}
	same := func(a, b expr.Expr) bool { return a == b }
	if !n.SameGroup(rebuilt, same, false) || n.SameGroup(foreign, same, false) {
		t.Fatal("group identity")
	}
	if allowed, set := n.SourceAllowed(); !allowed || !set || n.IntrinsicVolatility() != expr.Immutable || expr.PlanningFold(n) != expr.FoldNever || n.StrictNull() != expr.StrictNone {
		t.Fatal("source properties")
	}
	if _, ok, err := n.Written(expr.WrittenFunction); err != nil || !ok {
		t.Fatal("written function", ok, err)
	}
	if child, err := n.WrittenOperand(0); err != nil || child != n.Arg {
		t.Fatal("written operand", err)
	}
	render, err := n.Render()
	if err != nil || render.Namespace != "information_schema" || render.Name != "_pg_expandarray" || render.Replay.Validate() != nil {
		t.Fatal("qualified rendering", err)
	}
	definition, ok := Lookup("_pg_expandarray")
	if !ok || !definition.CatalogSelect || !definition.ExactSpelling || definition.ProbeCall == nil || definition.Bind == nil {
		t.Fatal("catalog-selected registration")
	}
	if _, ok := Lookup("_PG_EXPANDARRAY"); ok {
		t.Fatal("claimed quoted uppercase spelling")
	}
}
