package enginetests_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// Public SQL behavior is covered by the shared reference definitions. These
// units exercise retained provider authority and typed expression-tree demand.
func TestDatetimeFormattingTypedConsumers(t *testing.T) {
	e := engine.New()
	ctx := context.Background()
	b := enginetest.ExpressionBinder(t, ctx, e, sqltype.InputEnvironment{}, nil)
	text := b.Type(sqltype.Text)
	for _, signature := range []struct {
		name           string
		source, result sqltype.ID
	}{
		{"to_char", sqltype.Timestamp, sqltype.Text}, {"to_char", sqltype.Timestamptz, sqltype.Text}, {"to_char", sqltype.Interval, sqltype.Text},
		{"to_date", sqltype.Text, sqltype.Date}, {"to_timestamp", sqltype.Text, sqltype.Timestamptz},
	} {
		source, result := b.Type(signature.source), b.Type(signature.result)
		template := "YYYY"
		datetimeFormatPlan, err := sqltype.BindDatetimeFormat(ctx, signature.name, result.Usage(), source.Usage(), &template)
		if err != nil {
			t.Fatal(err)
		}
		node := functions.DatetimeFormatting{Info: expr.Info{Usage: result.Usage(), Property: expr.Properties{Volatility: expr.Stable}}, Plan: datetimeFormatPlan, Args: [2]expr.Expr{
			plan.LiteralExpr{Info: expr.Info{Usage: source.Usage()}, Value: sqltype.Null(source)},
			plan.LiteralExpr{Info: expr.Info{Usage: text.Usage()}, Value: sqltype.String(text, template)},
		}}
		if exec.PlannedVolatility(node) != expr.Stable || plan.GenerationImmutable(node) {
			t.Fatal("lost intrinsic STABLE classification", signature)
		}
		if !b.SameGroupExpression(node, node) {
			t.Fatal("semantic identity lost", signature)
		}
		other := node
		other.Args[1] = plan.LiteralExpr{Info: expr.Info{Usage: text.Usage()}, Value: sqltype.String(text, "MM")}
		if b.SameGroupExpression(node, other) {
			t.Fatal("template omitted from semantic identity", signature)
		}
		value, err := node.Eval(&exec.Context{EvalStatement: exec.EvalStatement{Context: ctx}})
		if err != nil || !value.IsNull() || value.Type() != result {
			t.Fatal(value, err)
		}
		replacements := map[sqltype.ID]*sqltype.Descriptor{}
		for _, d := range sqltype.Builtins() {
			replacements[d.ID()] = d
		}
		rebound, changed, err := stored.RetagTypes(engine.New().CatalogRead(), node, func(d *sqltype.Descriptor) *sqltype.Descriptor { return replacements[d.ID()] })
		if err != nil || !changed {
			t.Fatal("provider rebind", rebound, changed, err)
		}
		retained := rebound.(functions.DatetimeFormatting)
		value, err = retained.Eval(&exec.Context{EvalStatement: exec.EvalStatement{Context: ctx}})
		if err != nil || value.Type() != replacements[signature.result] || node.ResultUsage().Type != result {
			t.Fatal("rebind changed source authority or retained obsolete result", value, err)
		}
	}
}

func TestDatetimeFormattingBindingAuthority(t *testing.T) {
	ctx := context.Background()
	zone, err := sqltype.ResolveZone("UTC")
	if err != nil {
		t.Fatal(err)
	}
	b := enginetest.ExpressionBinder(t, ctx, engine.New(), sqltype.InputEnvironment{Zone: zone}, nil)
	text := func(s string) parser.Expr {
		return parser.LiteralExpr{Value: parser.Value{Kind: parser.StringValue, Text: s}}
	}
	raw := func(name string, args ...parser.Expr) parser.FunctionExpr {
		return parser.FunctionExpr{Name: parser.ObjectName{Parts: []parser.Identifier{{Text: name}}}, Args: args, Pos: parser.Position{Character: 8}}
	}
	for _, signature := range []struct {
		name, source string
		result       sqltype.ID
	}{
		{"to_char", "timestamp", sqltype.Text}, {"to_char", "timestamptz", sqltype.Text}, {"to_char", "interval", sqltype.Text},
		{"to_date", "text", sqltype.Date}, {"to_timestamp", "text", sqltype.Timestamptz},
	} {
		var input parser.Expr = text("2006")
		if signature.source != "text" {
			value := "2006-01-01"
			if signature.source == "interval" {
				value = "25 months"
			}
			input = parser.TypedLiteralExpr{TypeName: parser.TypeName{Name: signature.source}, Text: value}
		}
		bound, err := b.BindFunctionProvider(raw(signature.name, input, text("YYYY")))
		if err != nil {
			t.Fatal(signature, err)
		}
		node, ok := bound.(functions.DatetimeFormatting)
		if !ok || node.ResultUsage().Type.ID() != signature.result || node.ResultUsage().Typmod != -1 || node.Properties().Volatility != expr.Stable {
			t.Fatal("signature authority", signature, bound)
		}
	}
	integer := parser.LiteralExpr{Value: parser.Value{Kind: parser.IntegerValue, Integer: 1}}
	bound, err := b.BindFunctionProvider(raw("to_char", integer, text("FM9")))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := bound.(functions.NumericFormatting); !ok {
		t.Fatal("numeric overload did not route to its owner", bound)
	}
	bound, err = b.BindFunctionProvider(raw("to_timestamp", integer))
	if err != nil {
		t.Fatal(err)
	}
	call, ok := bound.(interface {
		expr.Composite
		expr.Intrinsic
	})
	if !ok {
		t.Fatal("epoch overload lacks typed call metadata", bound)
	}
	args := call.Children()
	if len(args) != 1 || args[0].ResultUsage() != b.Type(sqltype.Float8).Usage() ||
		call.ResultUsage() != b.Type(sqltype.Timestamptz).Usage() ||
		call.IntrinsicVolatility() != expr.Immutable || !expr.PropertiesMatch(call.Properties(), expr.ExactImmutable) {
		t.Fatal("epoch overload signature or properties", call)
	}
	declaration, ok := expr.InfoOf(call).RoutineReference.(*catalog.Procedure)
	if !ok || declaration.RoutineOID() != 1158 || declaration.Signature != "701" ||
		declaration.Builtin == nil || declaration.Builtin.Providers != functions.DatetimeRoutineProvider ||
		!declaration.Strict || declaration.Volatility != expr.Immutable || declaration.Builtin.Parallel != 's' {
		t.Fatal("epoch overload declaration", declaration)
	}
	view := b.BindingCatalog()
	owned, _ := catalog.DescriptorAt(view, b.DefinitionReader(), declaration.Address())
	dependency := catalog.ExpressionDependency{
		Ref:      view.CatalogOwner().Domain.Ref(view.Epoch(), declaration.Address()),
		Revision: declaration.Revision(),
		Purpose:  catalog.DefinitionDependency,
	}
	if owned != declaration || !slices.Contains(b.Dependencies, dependency) {
		t.Fatal("epoch overload did not capture owned declaration and revision", dependency)
	}
	for _, c := range []struct {
		call    parser.FunctionExpr
		visible bool
		code    string
	}{
		{raw("to_char", parser.LiteralExpr{Value: parser.Value{Kind: parser.NullValue}}, text("YYYY")), true, "42725"},
		{raw("to_char", parser.TypedLiteralExpr{TypeName: parser.TypeName{Name: "time"}, Text: "12:00"}, text("HH24")), true, "0A000"},
		{raw("to_date", integer, text("YYYY")), true, "42883"},
		{raw("to_date", text("2006"), text("YYYY")), false, "42883"},
		{raw("to_date", text("2006"), text("YYYY"), text("extra")), true, "42883"},
	} {
		call := c.call
		if !c.visible {
			// A schema-qualified name outside pg_catalog hides the builtin.
			call.Name.Parts = append([]parser.Identifier{{Text: "public"}}, call.Name.Parts...)
		}
		_, err := b.BindFunctionProvider(call)
		var diagnostic *sqlstate.Error
		if !errors.As(err, &diagnostic) || diagnostic.Code != c.code || diagnostic.Position != "8" {
			t.Fatal("binder diagnostic/ownership", c, err)
		}
	}
}
