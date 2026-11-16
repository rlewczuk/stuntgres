package enginetests_test

import (
	"context"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func TestArrayCompareBinding(t *testing.T) {
	e := engine.New()
	for _, tc := range []struct {
		q     string
		types []sqltype.ID
		batch bool
	}{
		{"SELECT $1 IN(1,2147483648)", []sqltype.ID{20}, true},
		{"SELECT $1 IN($2)", []sqltype.ID{25, 25}, false},
		{"SELECT $1 IN($1,1)", []sqltype.ID{23}, true},
		{"SELECT $1 IN($1)", []sqltype.ID{25}, false},
		{"SELECT $1=ANY($2)", []sqltype.ID{25, 1009}, true},
		{"SELECT $1=ANY(ARRAY[1,2])", []sqltype.ID{23}, true},
		{"SELECT 1=ANY($1)", []sqltype.ID{1007}, true},
	} {
		t.Run(tc.q, func(t *testing.T) {
			b := enginetest.ExpressionBinder(t, context.Background(), e, sqltype.InputEnvironment{}, nil)
			raw := enginetest.Statement(t, tc.q).(*parser.Select).Targets[0]
			node, err := b.Bind(raw, analyze.ExpressionPolicy{Context: analyze.ProjectionContext})
			if err != nil {
				t.Fatal(err)
			}
			_, batch := node.(plan.ScalarArrayComparisonExpr)
			if batch != tc.batch {
				t.Fatalf("lowering=%T batch=%t", node, tc.batch)
			}
			if node.ResultUsage().Type.ID() != 16 || node.ResultUsage().Typmod != -1 || node.ResultUsage().Collation.ID != 0 || node.Properties().RowDependent || !node.Properties().ParameterDependent || node.Properties().StageDependent || node.Properties().Volatility != expr.Immutable {
				t.Fatal(node.ResultUsage(), node.Properties())
			}
			manifest, err := b.Finish()
			if err != nil || manifest.Count != len(tc.types) {
				t.Fatal(manifest, err)
			}
			for i, typ := range tc.types {
				if manifest.Types[i].Type.ID() != typ {
					t.Fatal(manifest.Types, tc.types)
				}
			}
		})
	}
	for _, tc := range []struct{ q, code string }{
		{"SELECT 1 IN(1,TRUE)", "42883"}, {"SELECT 1 NOT IN(1,TRUE)", "42883"},
		{"SELECT 1=ANY(1)", "42809"}, {"SELECT NULL::INT=ANY(ARRAY[TRUE])", "42883"},
		{"SELECT $1,$1 IN(1,2147483648)", "42P08"},
		{"SELECT $1::INT,$1=ANY($1)", "42809"},
	} {
		b := enginetest.ExpressionBinder(t, context.Background(), e, sqltype.InputEnvironment{}, nil)
		raw := enginetest.Statement(t, tc.q).(*parser.Select)
		e.Mu.Lock()
		auth, err := e.AuthorizationLocked(binderOperation(b))
		b.Query.Auth = &auth
		if err == nil {
			_, err = b.BindSelect(raw, false)
		}
		e.Mu.Unlock()
		enginetest.State(t, err, tc.code)
	}
	enginetest.Run(t, e, "CREATE TABLE ac_unit(i INT,j BIGINT)")
	for _, tc := range []struct{ q, code string }{
		{"SELECT '2147483648' IN(i,j) FROM ac_unit", "22003"},
		{"SELECT '2147483648' IN(1,2147483648,i,j) FROM ac_unit", "22003"},
		{"SELECT $1 IN(i,j) FROM ac_unit", "42P08"},
		{"SELECT $1 IN(1,2147483648,i),$1 FROM ac_unit", ""},
		{"SELECT $1 IN($1,2147483648,i),$1 FROM ac_unit", ""},
		// The existing query-argument walker must count only our frame's Vars.
		{"SELECT '2147483648' IN((SELECT ac_unit.i),2147483648) FROM ac_unit", "22003"},
		{"SELECT '2147483648' IN((SELECT i FROM ac_unit LIMIT 1),2147483648) FROM ac_unit", ""},
	} {
		b := enginetest.ExpressionBinder(t, context.Background(), e, sqltype.InputEnvironment{}, nil)
		raw := enginetest.Statement(t, tc.q).(*parser.Select)
		e.Mu.Lock()
		auth, err := e.AuthorizationLocked(binderOperation(b))
		b.Query.Auth = &auth
		if err == nil {
			_, err = b.BindSelect(raw, false)
		}
		e.Mu.Unlock()
		if tc.code == "" {
			if err != nil {
				t.Fatal(tc.q, err)
			}
		} else {
			enginetest.State(t, err, tc.code)
		}
	}
}

func TestArrayCompareCommonType(t *testing.T) {
	e := engine.New()
	b := enginetest.ExpressionBinder(t, context.Background(), e, sqltype.InputEnvironment{}, nil)
	integer := func(id sqltype.ID) analyze.ComparisonOperand {
		return analyze.ComparisonOperand{Node: plan.ParameterExpr{Info: b.Info(b.Type(id).Usage(), parser.Position{}, expr.Properties{}), Number: 1}}
	}
	unknown := analyze.ComparisonOperand{Node: plan.ParameterExpr{Number: 1}}
	common, err := analyze.CommonExpressionUsage(b.BindingCatalog(), []analyze.ComparisonOperand{unknown, integer(sqltype.Int4), integer(sqltype.Int8)}, b.Type(sqltype.Text).Usage(), "")
	if err != nil || common.Type.ID() != 20 || len(b.Params.Parameters) != 0 {
		t.Fatal(common, err, b.Params.Parameters)
	}
	common, err = analyze.CommonExpressionUsage(b.BindingCatalog(), []analyze.ComparisonOperand{integer(sqltype.Int4), integer(sqltype.Bool)}, b.Type(sqltype.Text).Usage(), "")
	if err != nil || common.Type != nil {
		t.Fatal("category mismatch must silently decline batching", common, err)
	}
	_, err = analyze.CommonExpressionUsage(b.BindingCatalog(), []analyze.ComparisonOperand{integer(sqltype.Int4), integer(sqltype.Bool)}, b.Type(sqltype.Text).Usage(), "ARRAY")
	enginetest.State(t, err, "42804")
	// Lexical frame identity, not dependence flags, distinguishes Vars.
	local := plan.ColumnExpr{Info: b.Info(b.Type(sqltype.Int4).Usage(), parser.Position{}, expr.Properties{RowDependent: true}), Frame: b.Query.FrameID()}
	other := local
	other.Frame++
	if !b.InListHasVar(local) || b.InListHasVar(other) || b.InListHasVar(plan.ParameterExpr{Info: expr.Info{Property: expr.Properties{RowDependent: true}}}) {
		t.Fatal("IN Var classification lost lexical identity")
	}
}

// binderOperation and binderEngine read a binder's host state in tests.
func binderOperation(b *analyze.Binder) *session.Operation { return b.Host.(*core.BindingHost).Op }
