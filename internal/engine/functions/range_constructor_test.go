package functions

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func TestRangeConstructorLookup(t *testing.T) {
	for _, name := range []string{"int4range", "int8range", "numrange", "tsrange", "tstzrange", "daterange"} {
		def, ok := Lookup(name)
		if !ok || def.Bind == nil || !def.ExactSpelling || !def.SharedGates {
			t.Fatalf("Lookup(%q) = %+v, %v", name, def, ok)
		}
	}
}

func TestRangeConstructorEvalAndProtocol(t *testing.T) {
	ctx := context.Background()
	types := inspectCarrierTypes()
	int4Desc := types[sqltype.Int4]
	textDesc := types[sqltype.Text]
	int4Range := types[sqltype.Int4Range]

	mustIn := func(d *sqltype.Descriptor, s string) sqltype.Value {
		t.Helper()
		v, err := d.Input(ctx, s, -1)
		if err != nil {
			t.Fatalf("%s.Input(%q): %v", d.Name(), s, err)
		}
		return v
	}
	mustOut := func(v sqltype.Value) string {
		t.Helper()
		s, err := v.Type().Output(ctx, v)
		if err != nil {
			t.Fatalf("%s.Output: %v", v.Type().Name(), err)
		}
		return s
	}

	// Non-strict evaluation: literal NULL on arg 0 must NOT short-circuit to NULL.
	var order []int
	arg0 := stringUnitArgument{Info: expr.Info{Usage: int4Desc.Usage()}, value: sqltype.Null(int4Desc), literal: true, order: &order, index: 0}
	arg1 := stringUnitArgument{Info: expr.Info{Usage: int4Desc.Usage()}, value: mustIn(int4Desc, "10"), order: &order, index: 1}
	node2, err := NewRangeConstructor(expr.Info{Usage: int4Range.Usage()}, "int4range", []expr.Expr{arg0, arg1})
	if err != nil {
		t.Fatalf("NewRangeConstructor 2-arg: %v", err)
	}
	c := &stringUnitContext{Context: ctx}
	val, err := node2.Eval(c)
	if err != nil {
		t.Fatalf("Eval 2-arg with literal NULL: %v", err)
	}
	if val.IsNull() || mustOut(val) != "(,10)" || !reflect.DeepEqual(order, []int{0, 1}) {
		t.Fatalf("got %v (null=%v, order=%v), want (,10)", val, val.IsNull(), order)
	}

	// 3-arg evaluation with explicit flags.
	order = nil
	a0 := stringUnitArgument{Info: expr.Info{Usage: int4Desc.Usage()}, value: mustIn(int4Desc, "0"), order: &order, index: 0}
	a1 := stringUnitArgument{Info: expr.Info{Usage: int4Desc.Usage()}, value: mustIn(int4Desc, "10"), order: &order, index: 1}
	a2 := stringUnitArgument{Info: expr.Info{Usage: textDesc.Usage()}, value: mustIn(textDesc, "(]"), order: &order, index: 2}
	node3, err := NewRangeConstructor(expr.Info{Usage: int4Range.Usage()}, "int4range", []expr.Expr{a0, a1, a2})
	if err != nil {
		t.Fatalf("NewRangeConstructor 3-arg: %v", err)
	}
	val, err = node3.Eval(c)
	if err != nil || mustOut(val) != "[1,11)" || !reflect.DeepEqual(order, []int{0, 1, 2}) {
		t.Fatalf("3-arg Eval: val=%v err=%v order=%v", val, err, order)
	}

	// 3-arg NULL flags returns SQLSTATE 22000.
	order = nil
	a2Null := stringUnitArgument{Info: expr.Info{Usage: textDesc.Usage()}, value: sqltype.Null(textDesc), literal: true, order: &order, index: 2}
	node3Null, err := NewRangeConstructor(expr.Info{Usage: int4Range.Usage()}, "int4range", []expr.Expr{a0, a1, a2Null})
	if err != nil {
		t.Fatalf("NewRangeConstructor 3-arg null flags: %v", err)
	}
	_, err = node3Null.Eval(c)
	var se *sqlstate.Error
	if !errors.As(err, &se) || se.Code != "22000" {
		t.Fatalf("expected SQLSTATE 22000 for NULL flags, got %v", err)
	}

	// Protocol hooks: Rebuild, Substitute, ValidateStoredProvider, Render, SameGroup, ResultNullability, Source.
	if err := node3.ValidateStoredProvider(); err != nil {
		t.Fatalf("ValidateStoredProvider: %v", err)
	}
	if node3.IntrinsicVolatility() != expr.Immutable {
		t.Fatalf("expected Immutable")
	}
	if nullable, known := node3.ResultNullability(0); nullable || !known {
		t.Fatalf("ResultNullability = (%v, %v), want (false, true)", nullable, known)
	}
	rebuiltNode, err := node3.Rebuild(node3.Info, []expr.Expr{a0, a1, a2})
	if err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if !node3.SameGroup(rebuiltNode, func(x, y expr.Expr) bool { return reflect.DeepEqual(x, y) }, false) {
		t.Fatalf("SameGroup failed for rebuilt node")
	}
	if _, err := node3.Rebuild(node3.Info, []expr.Expr{a0, a1}); err == nil {
		t.Fatalf("Rebuild accepted wrong child count")
	}
	subNode, err := node3.Substitute(node3.Info, []expr.Expr{a0, a1, a2})
	if err != nil {
		t.Fatalf("Substitute: %v", err)
	}
	if !node3.SameGroup(subNode, func(x, y expr.Expr) bool { return reflect.DeepEqual(x, y) }, false) {
		t.Fatalf("SameGroup failed for substituted node")
	}
	spec, err := node3.Render()
	if err != nil || spec.Namespace != "pg_catalog" || !spec.Replay.QuoteNamespace || spec.Replay.Validate == nil {
		t.Fatalf("Render = %+v, %v", spec, err)
	}
	if err := spec.Replay.Validate(); err != nil {
		t.Fatalf("Replay.Validate: %v", err)
	}
	if allowed, set := node3.SourceAllowed(); !allowed || set {
		t.Fatalf("SourceAllowed = (%v, %v), want (true, false)", allowed, set)
	}
	if node3.ScalarSourceOutName() != "int4range" {
		t.Fatalf("ScalarSourceOutName = %q", node3.ScalarSourceOutName())
	}
	if _, err := node3.OpenSource(c); err != nil {
		t.Fatalf("OpenSource: %v", err)
	}
}
