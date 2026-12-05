package enginetests_test

import (
	"context"
	"strings"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/analyze"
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

func jsonStripUnitBind(t *testing.T, b *analyze.Binder, q string) expr.Expr {
	t.Helper()
	raw := enginetest.Statement(t, q).(*parser.Select).Targets[0]
	node, err := b.Bind(raw, analyze.ExpressionPolicy{Context: analyze.ProjectionContext})
	if err != nil {
		t.Fatal(err)
	}
	return node
}

func TestJSONStripNullsBindingInferenceAndProperties(t *testing.T) {
	testStripBindingInference(t, sqltype.JSON, "json_strip_nulls")
}

func TestJSONBStripNullsBindingInferenceAndProperties(t *testing.T) {
	testStripBindingInference(t, sqltype.JSONB, "jsonb_strip_nulls")
}

func testStripBindingInference(t *testing.T, id sqltype.ID, name string) {
	ctx := context.Background()
	b := enginetest.ExpressionBinder(t, ctx, engine.New(), sqltype.InputEnvironment{}, nil)
	node := jsonStripUnitBind(t, b, "SELECT "+name+"(strip_in_arrays => $2,target => $1)")
	e := node.(functions.JSONStripNulls)
	for i, id := range []sqltype.ID{id, sqltype.Bool} {
		if b.Params.Parameters[i+1].Type.ID() != id || e.Args[i].ResultUsage().Type.ID() != id {
			t.Fatal("formal inference", i)
		}
	}
	if !node.Properties().ParameterDependent || node.Properties().Volatility != expr.Immutable || stored.PlannedIntrinsicVolatility(node) != expr.Immutable {
		t.Fatal(node.Properties())
	}
	for _, q := range []string{`SELECT json_strip_nulls(NULL,missing)`, `SELECT json_strip_nulls(missing,NULL)`} {
		binder := enginetest.ExpressionBinder(t, ctx, engine.New(), sqltype.InputEnvironment{}, nil)
		q = strings.ReplaceAll(q, "json_strip_nulls", name)
		if _, err := binder.Bind(enginetest.Statement(t, q).(*parser.Select).Targets[0], analyze.ExpressionPolicy{Context: analyze.ProjectionContext}); err == nil {
			t.Fatal("strict NULL hid binding error", q)
		}
	}
	for _, tc := range []struct {
		q          string
		volatility expr.Volatility
	}{
		{`SELECT json_strip_nulls('{}')`, expr.Immutable}, {`SELECT json_strip_nulls(NULL,NULL)`, expr.Immutable},
	} {
		binder := enginetest.ExpressionBinder(t, ctx, engine.New(), sqltype.InputEnvironment{}, nil)
		n := jsonStripUnitBind(t, binder, strings.ReplaceAll(tc.q, "json_strip_nulls", name))
		if n.Properties().Volatility != tc.volatility || exec.PlannedVolatility(n) != tc.volatility || stored.PlannedIntrinsicVolatility(n) != expr.Immutable {
			t.Fatal(tc.q, n.Properties(), exec.PlannedVolatility(n))
		}
		call := n.(functions.JSONStripNulls)
		if n.ResultUsage().Type.ID() != id || call.Plan.Name() != name {
			t.Fatal("lost strip-family result identity")
		}
		if call.WrittenCount == 1 {
			flag, err := call.Args[1].Eval(&exec.Context{EvalStatement: exec.EvalStatement{Context: ctx}})
			if err != nil || flag != sqltype.Boolean(binder.Type(sqltype.Bool), false) {
				t.Fatal("default is not an owning typed false", flag, err)
			}
		}
	}
	// Use the existing typed binder witness for a volatile Boolean child,
	// without depending on unrelated function-argument predicate syntax.
	binder := enginetest.ExpressionBinder(t, ctx, engine.New(), sqltype.InputEnvironment{}, nil)
	randomText := parser.CastExpr{Child: datetimeMakeRaw("random"), TypeName: parser.TypeName{Name: "text"}}
	randomBool := parser.CastExpr{Child: randomText, TypeName: parser.TypeName{Name: "boolean"}}
	volatile, err := binder.BindFunctionProvider(datetimeMakeRaw(name, datetimeMakeString("{}"), randomBool))
	if err != nil {
		t.Fatal(err)
	}
	if volatile.Properties().Volatility != expr.Volatile || exec.PlannedVolatility(volatile) != expr.Volatile || stored.PlannedIntrinsicVolatility(volatile) != expr.Immutable || plan.GenerationImmutable(volatile) {
		t.Fatal("volatile Boolean child lost", volatile.Properties(), exec.PlannedVolatility(volatile))
	}
}

func TestJSONStripNullsBindingRetagRemap(t *testing.T) {
	testStripBindingRetag(t, sqltype.JSON, "json_strip_nulls", `{"b":[1]}`)
}

func TestJSONBStripNullsBindingRetagRemap(t *testing.T) {
	testStripBindingRetag(t, sqltype.JSONB, "jsonb_strip_nulls", `{"b": [1]}`)
}

func testStripBindingRetag(t *testing.T, id sqltype.ID, name, want string) {
	ctx := context.Background()
	eng := engine.New()
	view := eng.CatalogRead()
	b := enginetest.ExpressionBinder(t, ctx, eng, sqltype.InputEnvironment{}, nil)
	e := jsonStripUnitBind(t, b, `SELECT `+name+`(strip_in_arrays => true,target => '{"a":null,"b":[null,1]}')`).(functions.JSONStripNulls)
	fresh := jsonObjectUnitTypes()
	next, changed, err := stored.RetagTypes(view, e, func(d *sqltype.Descriptor) *sqltype.Descriptor { return fresh[d.ID()] })
	if err != nil || !changed {
		t.Fatal(next, changed, err)
	}
	n := next.(functions.JSONStripNulls)
	for i, arg := range n.Children() {
		if arg.ResultUsage().Type != fresh[e.Args[i].ResultUsage().Type.ID()] {
			t.Fatal("retag lost authority", i)
		}
	}
	if n.WrittenSlots != e.WrittenSlots || n.Labels != e.Labels || exec.PlannedVolatility(n) != expr.Immutable {
		t.Fatal("retag lost presentation/volatility")
	}
	got, err := n.Eval(&exec.Context{EvalStatement: exec.EvalStatement{Context: ctx}})
	if err != nil {
		t.Fatal(err)
	}
	out, err := fresh[id].Output(ctx, got)
	if err != nil || out != want || n.Plan.Name() != name {
		t.Fatal(out, err)
	}
	mapped, err := stored.RemapExpression(e, func(ref ids.ObjectRef) ids.ObjectRef { return ref }, nil)
	if err != nil || !analyze.SameGroupExpression(e, mapped) || exec.PlannedVolatility(mapped) != expr.Immutable {
		t.Fatal(mapped, err)
	}
	different := e
	different.Args[1] = plan.LiteralExpr{Info: b.Info(b.Type(sqltype.Bool).Usage(), parser.Position{}, expr.Properties{Volatility: expr.Immutable}), Value: sqltype.Boolean(b.Type(sqltype.Bool), false)}
	if analyze.SameGroupExpression(e, different) {
		t.Fatal("group identity ignored Boolean formal")
	}
	var children []expr.Expr
	plan.ExpressionChildren(e, func(child expr.Expr) { children = append(children, child) })
	if len(children) != 2 || !analyze.SameGroupExpression(children[0], e.Args[0]) || !analyze.SameGroupExpression(children[1], e.Args[1]) {
		t.Fatal("formal traversal", children)
	}
}

func TestJSONStripNullsBindingStoredPresentation(t *testing.T) {
	testStripBindingStored(t, sqltype.JSON, "json_strip_nulls")
}

func TestJSONBStripNullsBindingStoredPresentation(t *testing.T) {
	testStripBindingStored(t, sqltype.JSONB, "jsonb_strip_nulls")
}

func testStripBindingStored(t *testing.T, id sqltype.ID, name string) {
	ctx := context.Background()
	for _, tc := range []struct{ q, want string }{
		{`SELECT json_strip_nulls(' {"a":null,"b":[null]} ')`, `{"b":[null]}`},
		{`SELECT pg_catalog.json_strip_nulls(strip_in_arrays := true,target := '{"a":null,"b":[null]}')`, `{"b":[]}`},
		{`SELECT json_strip_nulls(target => '{"a":null}',strip_in_arrays => false)`, `{}`},
		{`SELECT json_strip_nulls('{"b":[null]}'::json,VARIADIC true)`, `{"b":[]}`},
		{`SELECT json_strip_nulls(VARIADIC '{"b":[null]}'::json)`, `{"b":[null]}`},
		{`SELECT json_strip_nulls(target => '{"b":[null]}'::json,VARIADIC strip_in_arrays => true)`, `{"b":[]}`},
	} {
		eng := engine.New()
		query := strings.ReplaceAll(tc.q, "json_strip_nulls", name)
		if id == sqltype.JSONB {
			query = strings.ReplaceAll(query, "::json", "::jsonb")
			tc.want = strings.ReplaceAll(tc.want, `":[`, `": [`)
		}
		previous := ""
		for round := range 3 {
			b := enginetest.ExpressionBinder(t, ctx, eng, sqltype.InputEnvironment{}, nil)
			raw := enginetest.Statement(t, query).(*parser.Select).Targets[0]
			node, err := b.Bind(raw, analyze.ExpressionPolicy{Context: analyze.ProjectionContext})
			if err != nil {
				t.Fatal(err)
			}
			value, err := node.Eval(&exec.Context{EvalStatement: exec.EvalStatement{Context: ctx}})
			if err != nil {
				t.Fatal(err)
			}
			text, err := value.Type().Output(ctx, value)
			if err != nil || text != tc.want {
				t.Fatal(text, err)
			}
			if err := b.CaptureViewLiterals(raw, node, analyze.ViewTargetLiteral, 0); err != nil {
				t.Fatal(err)
			}
			renderer := stored.QueryRenderer{View: stored.NewView(stored.ViewParts{Capture: analyze.ViewCapture{Literals: b.Capture.Literals, CastUsages: b.Capture.CastUsages}}), Frame: b.Query.FrameID()}
			emitted, err := renderer.ExpressionSQL(ctx, eng.CatalogRead(), raw, analyze.ViewLiteralPath{Clause: analyze.ViewTargetLiteral})
			if err != nil || round > 0 && emitted != previous {
				t.Fatal(emitted, previous, err)
			}
			if !strings.Contains(emitted, name+"(") {
				t.Fatal("lost strip-family serialized identity", emitted)
			}
			if strings.Contains(tc.q, "strip_in_arrays") && !strings.Contains(emitted, "strip_in_arrays") {
				t.Fatal("lost label", emitted)
			}
			if strings.Contains(tc.q, "VARIADIC") && !strings.Contains(emitted, "VARIADIC") {
				t.Fatal("lost variadic marker", emitted)
			}
			previous, query = emitted, "SELECT "+emitted
		}
	}
}
