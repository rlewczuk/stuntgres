package enginetests_test

import (
	"context"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func TestJSONArrayLengthEvaluationAndRetag(t *testing.T) {
	types, replacement := map[sqltype.ID]*sqltype.Descriptor{}, map[sqltype.ID]*sqltype.Descriptor{}
	for _, d := range sqltype.Builtins() {
		types[d.ID()] = d
	}
	for _, d := range sqltype.Builtins() {
		replacement[d.ID()] = d
	}
	for _, id := range []sqltype.ID{sqltype.JSON, sqltype.JSONB} {
		name := "json_array_length"
		if id == sqltype.JSONB {
			name = "jsonb_array_length"
		}
		t.Run(name, func(t *testing.T) {
			d := types[id]
			v, err := d.Input(context.Background(), `[[],{},null]`, -1)
			if err != nil {
				t.Fatal(err)
			}
			u := types[sqltype.Int4].Usage()
			p, err := sqltype.BindBinary(name, u, d.Usage())
			if err != nil {
				t.Fatal(err)
			}
			expr := functions.Binary{Info: expr.Info{Usage: u}, Plan: p, Args: []expr.Expr{plan.LiteralExpr{Info: expr.Info{Usage: d.Usage()}, Value: v}}}
			got, err := expr.Eval(&exec.Context{EvalStatement: exec.EvalStatement{Context: context.Background()}})
			if err != nil {
				t.Fatal(err)
			}
			rebound, changed, err := stored.RetagTypes(engine.New().CatalogRead(), expr, func(old *sqltype.Descriptor) *sqltype.Descriptor { return replacement[old.ID()] })
			if err != nil || !changed {
				t.Fatal(changed, err)
			}
			next, ok := rebound.(functions.Binary)
			if !ok || next.Plan.Name() != name || next.Plan.ResultUsage().Type != replacement[sqltype.Int4] || next.Args[0].ResultUsage().Type != replacement[id] {
				t.Fatal(rebound)
			}
			result, err := next.Eval(&exec.Context{EvalStatement: exec.EvalStatement{Context: context.Background()}})
			retagged, retagErr := got.Retag(replacement[sqltype.Int4])
			if err != nil || retagErr != nil || result != retagged {
				t.Fatal(result, retagged, err, retagErr)
			}
			length, failure := result.Integer()
			if failure != nil || length != 3 {
				t.Fatal(name, result, failure)
			}
			if expr.Plan.ResultUsage().Type != types[sqltype.Int4] || expr.Args[0].ResultUsage().Type != d {
				t.Fatal("source expression mutated")
			}
		})
	}
}

func TestJSONArrayLengthParameterProperties(t *testing.T) {
	for _, tc := range []struct {
		name string
		id   sqltype.ID
	}{{"json_array_length", sqltype.JSON}, {"jsonb_array_length", sqltype.JSONB}} {
		t.Run(tc.name, func(t *testing.T) {
			b := enginetest.ExpressionBinder(t, context.Background(), engine.New(), sqltype.InputEnvironment{}, nil)
			pos := parser.Position{Offset: 7, Character: 8}
			raw := parser.FunctionExpr{Name: parser.ObjectName{Parts: []parser.Identifier{{Text: tc.name, Pos: pos}}}, Args: []parser.Expr{parser.ParameterExpr{Number: 1, Pos: parser.Position{Offset: 25, Character: 26}}}, Pos: pos}
			bound, err := b.Bind(raw, analyze.ExpressionPolicy{Context: analyze.ProjectionContext})
			if err != nil {
				t.Fatal(err)
			}
			node, ok := bound.(functions.Binary)
			if !ok || node.Plan.Name() != tc.name || bound.ResultUsage() != b.Type(sqltype.Int4).Usage() || b.Params.Parameters[1].Type.ID() != tc.id {
				t.Fatal(bound, b.Params.Parameters[1])
			}
			if !bound.Properties().ParameterDependent || bound.Properties().Volatility != expr.Immutable {
				t.Fatal(bound.Properties())
			}
		})
	}
}

func TestJSONArrayLengthLiteralDeparse(t *testing.T) {
	eng := engine.New()
	view := eng.CatalogRead()
	b := enginetest.ExpressionBinder(t, context.Background(), eng, sqltype.InputEnvironment{}, nil)
	for _, tc := range []struct {
		id                    sqltype.ID
		name, source, literal string
	}{
		{sqltype.JSON, "json_array_length", ` ["it's",1] `, `' ["it''s",1] '::json`},
		{sqltype.JSONB, "jsonb_array_length", ` ["it's",1] `, `'["it''s", 1]'::jsonb`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			typ := b.Type(tc.id)
			value, err := typ.Input(context.Background(), tc.source, -1)
			if err != nil {
				t.Fatal(err)
			}
			arg := plan.LiteralExpr{Info: expr.Info{Usage: typ.Usage()}, Value: value}
			renderer := stored.Deparser{Catalog: view}
			got, err := renderer.Literal(context.Background(), arg)
			if err != nil || got != tc.literal {
				t.Fatalf("literal=%q err=%v want=%q", got, err, tc.literal)
			}
			usage := b.Type(sqltype.Int4).Usage()
			plan, err := sqltype.BindBinary(tc.name, usage, typ.Usage())
			if err != nil {
				t.Fatal(err)
			}
			expr := functions.Binary{Info: expr.Info{Usage: usage}, Plan: plan, Args: []expr.Expr{arg}}
			got, err = renderer.SQL(context.Background(), expr, stored.DeparseParent{})
			want := tc.name + "(" + tc.literal + ")"
			if err != nil || got != want {
				t.Fatalf("call=%q err=%v want=%q", got, err, want)
			}
		})
	}
}
