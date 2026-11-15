package enginetests_test

import (
	"context"
	"strings"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/dump"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func jsonObjectUnitTypes() map[sqltype.ID]*sqltype.Descriptor {
	types := make(map[sqltype.ID]*sqltype.Descriptor)
	for _, d := range sqltype.Builtins() {
		types[d.ID()] = d
	}
	return types
}

func TestJSONObjectExpressionRetagRemapAndRendering(t *testing.T) {
	types, replacement := jsonObjectUnitTypes(), jsonObjectUnitTypes()
	eng := engine.New()
	view := eng.CatalogRead()
	binder := enginetest.ExpressionBinder(t, context.Background(), eng, sqltype.InputEnvironment{}, nil)
	for id := range types {
		types[id] = binder.Type(id)
	}
	for _, texts := range [][]string{{"[-2:1]={a,1,b,2}"}, {"[-2:-1]={a,b}", "[7:8]={1,2}"}} {
		args := make([]expr.Expr, len(texts))
		usages := make([]sqltype.Usage, len(texts))
		for i, text := range texts {
			value, err := types[1009].Input(context.Background(), text, -1)
			if err != nil {
				t.Fatal(err)
			}
			usages[i] = types[1009].Usage()
			args[i] = plan.LiteralExpr{Info: expr.Info{Usage: usages[i]}, Value: value}
		}
		plan, err := sqltype.BindBinary("json_object", types[sqltype.JSON].Usage(), usages...)
		if err != nil {
			t.Fatal(err)
		}
		original := functions.Binary{Info: expr.Info{Usage: types[sqltype.JSON].Usage()}, Plan: plan, Args: args}
		rebound, changed, err := stored.RetagTypes(view, original, func(d *sqltype.Descriptor) *sqltype.Descriptor { return replacement[d.ID()] })
		if err != nil || !changed {
			t.Fatal(changed, err)
		}
		next := rebound.(functions.Binary)
		if next.Plan.ResultUsage().Type != replacement[sqltype.JSON] || next.Args[0].ResultUsage().Type != replacement[1009] {
			t.Fatal(next)
		}
		got, err := next.Eval(&exec.Context{EvalStatement: exec.EvalStatement{Context: context.Background()}})
		if err != nil {
			t.Fatal(err)
		}
		text, err := got.JSONText()
		if err != nil || text != `{"a" : "1", "b" : "2"}` {
			t.Fatal(text, err)
		}
		mapped, err := stored.RemapExpression(original, func(ref ids.ObjectRef) ids.ObjectRef { return ref }, nil)
		if err != nil || !analyze.SameGroupExpression(original, mapped) {
			t.Fatal(mapped, err)
		}
		if !analyze.SameGroupExpression(original, original) {
			t.Fatal("lost expression identity")
		}
		persistent, err := (stored.ScalarRenderer{}).ScalarFunctionSQL(context.Background(), view, original)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(persistent, "pg_catalog.json_object(") {
			t.Fatal("lost symbolic call", persistent)
		}
		public, err := (stored.Deparser{Catalog: view}).SQL(context.Background(), original, stored.DeparseParent{})
		if err != nil {
			t.Fatal(err)
		}
		want := `"json_object"('[-2:1]={a,1,b,2}'::text[])`
		if len(texts) == 2 {
			want = `"json_object"('[-2:-1]={a,b}'::text[], '[7:8]={1,2}'::text[])`
		}
		if public != want {
			t.Fatal(public, want)
		}
		for slot := range texts {
			rawArgs := make([]parser.Expr, len(texts))
			for i := range rawArgs {
				rawArgs[i] = parser.LiteralExpr{Value: parser.Value{Kind: parser.NullValue}}
			}
			rawArgs[slot] = parser.ParameterExpr{Number: 1}
			raw := parser.FunctionExpr{Name: parser.ObjectName{Parts: []parser.Identifier{{Text: "pg_catalog"}, {Text: "json_object"}}}, Args: rawArgs}
			if err := dump.RestoreScalar(raw, false); err == nil {
				t.Fatal("Restore admitted parameter", slot)
			}
		}
	}
}

func TestJSONObjectExpressionGroupTraversal(t *testing.T) {
	types := jsonObjectUnitTypes()
	usage := types[1009].Usage()
	column := plan.ColumnExpr{Info: expr.Info{Usage: usage, Property: expr.Properties{RowDependent: true}}}
	binaryPlan, err := sqltype.BindBinary("json_object", types[sqltype.JSON].Usage(), usage, usage)
	if err != nil {
		t.Fatal(err)
	}
	bound := functions.Binary{Info: expr.Info{Usage: types[sqltype.JSON].Usage()}, Plan: binaryPlan, Args: []expr.Expr{column, column}}
	binder := enginetest.ExpressionBinder(t, context.Background(), engine.New(), sqltype.InputEnvironment{}, nil)
	rewritten, err := binder.RewriteGroup(bound, []expr.Expr{column})
	if err != nil {
		t.Fatal(err)
	}
	next := rewritten.(functions.Binary)
	for _, arg := range next.Args {
		if _, ok := arg.(plan.GroupExpr); !ok {
			t.Fatal(arg)
		}
	}
	if _, ok := bound.Args[0].(plan.ColumnExpr); !ok {
		t.Fatal("mutated original arguments")
	}
	var count int
	plan.ExpressionChildren(bound, func(child expr.Expr) {
		if !analyze.SameGroupExpression(child, column) {
			t.Fatal(child)
		}
		count++
	})
	if count != 2 {
		t.Fatal(count)
	}
}

func TestJSONObjectBinderSignatureBoundaries(t *testing.T) {
	binder := enginetest.ExpressionBinder(t, context.Background(), engine.New(), sqltype.InputEnvironment{}, nil)
	pos := parser.Position{Offset: 14, Character: 14}
	unknown := parser.LiteralExpr{Value: parser.Value{Kind: parser.StringValue, Text: "{a,1}", Pos: pos}}
	for _, tc := range []struct {
		name string
		args []parser.Expr
	}{
		{"json_object", []parser.Expr{parser.LiteralExpr{Value: parser.Value{Kind: parser.IntegerValue, Integer: 1, Pos: pos}}}},
		{"json_object", []parser.Expr{unknown, unknown, unknown}},
	} {
		raw := parser.FunctionExpr{Name: parser.ObjectName{Parts: []parser.Identifier{{Text: "pg_catalog", Pos: pos}, {Text: tc.name, Pos: pos}}}, Args: tc.args, Pos: pos}
		if _, err := binder.BindFunctionProvider(raw); err == nil {
			t.Fatal("admitted incompatible or adjacent signature", tc.name)
		}
	}
	for _, variadic := range []bool{false, true} {
		raw := parser.FunctionExpr{Name: parser.ObjectName{Parts: []parser.Identifier{{Text: "pg_catalog", Pos: pos}, {Text: "json_object", Pos: pos}}}, Args: []parser.Expr{unknown}, Variadic: variadic, Pos: pos}
		node, err := binder.BindFunctionProvider(raw)
		if err != nil {
			t.Fatal(err)
		}
		call, ok := node.(functions.Binary)
		if !ok || len(call.Args) != 1 || call.Args[0].ResultUsage().Type.ID() != 1009 || node.ResultUsage().Type.ID() != sqltype.JSON || node.SourcePosition() != pos {
			t.Fatal(node)
		}
	}
}
