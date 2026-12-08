package schemacmds_test

import (
	"context"
	"database/sql/driver"
	"errors"
	"math"
	"reflect"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// Spies exercise evaluator demand, not a substituted PostgreSQL oracle.
type conditionalSpy struct {
	expr.Info
	value   sqltype.Value
	calls   *int
	failure error
}

func (e conditionalSpy) Eval(ctx expr.Context) (sqltype.Value, error) {
	c := evalContext(ctx)
	if err := exec.EvaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	*e.calls++
	return e.value, e.failure
}

func TestConditionalRuntimeDemand(t *testing.T) {
	e := engine.New()
	integer, _ := e.CatalogRead().LookupType(sqltype.Int4)
	boolean, _ := e.CatalogRead().LookupType(sqltype.Bool)
	value, _ := sqltype.Integer(integer, 1)
	other, _ := sqltype.Integer(integer, 2)
	ctx := &exec.Context{EvalStatement: exec.EvalStatement{Context: context.Background()}}
	calls := [5]int{}
	spy := func(i int, v sqltype.Value) expr.Expr {
		return conditionalSpy{expr.Info{Usage: v.Type().Usage(), Property: expr.Properties{RowDependent: true}}, v, &calls[i], nil}
	}
	comparison, err := sqltype.BindComparison(integer, integer, sqltype.CollationRef{}, false)
	if err != nil {
		t.Fatal(err)
	}
	info := expr.Info{Usage: integer.Usage()}
	searched := plan.CaseExpr{Info: info, Arms: []plan.CaseBranch{{Condition: spy(0, sqltype.Boolean(boolean, true)), Result: spy(1, value)}, {Condition: spy(2, sqltype.Boolean(boolean, true)), Result: spy(3, other)}}, Otherwise: spy(4, other)}
	got, err := searched.Eval(ctx)
	if err != nil || !reflect.DeepEqual(got, value) || calls != [5]int{1, 1, 0, 0, 0} {
		t.Fatal(got, calls, err)
	}
	calls = [5]int{}
	binder := enginetest.ExpressionBinder(t, context.Background(), e, sqltype.InputEnvironment{}, nil)
	raw := enginetest.Statement(t, "SELECT CASE 1 WHEN 2 THEN 2 WHEN 1 THEN 1 ELSE 2 END").(*parser.Select).Targets[0]
	bound, err := binder.Bind(raw, analyze.ExpressionPolicy{Context: analyze.ProjectionContext})
	if err != nil {
		t.Fatal(err)
	}
	simple := bound.(plan.CaseExpr)
	simple.Test = spy(0, value)
	simple.Arms[0].Condition, simple.Arms[0].Result = spy(1, other), spy(2, other)
	simple.Arms[1].Condition, simple.Arms[1].Result = spy(3, value), spy(4, value)
	e.Mu.Lock()
	auth, err := e.AuthorizationLocked(binder.Host.(*core.BindingHost).Op)
	e.Mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	scope := &core.StatementScope{}
	scope.RoutineAuth = auth
	scope.RoutineDependencies = binder.Dependencies
	ctx.Host, ctx.Catalog = core.HostOf(scope), auth.Catalog
	got, err = simple.Eval(ctx)
	if err != nil || !reflect.DeepEqual(got, value) || calls != [5]int{1, 1, 0, 1, 1} {
		t.Fatal(got, calls, err)
	}
	calls = [5]int{}
	coalesce := plan.ConditionalExpr{Info: info, Kind: parser.Coalesce, Args: []expr.Expr{spy(0, sqltype.Null(integer)), spy(1, value), spy(2, other)}}
	got, err = coalesce.Eval(ctx)
	if err != nil || !reflect.DeepEqual(got, value) || calls != [5]int{1, 1, 0, 0, 0} {
		t.Fatal(got, calls, err)
	}
	calls = [5]int{}
	nullif := plan.ConditionalExpr{Info: info, Kind: parser.NullIf, Args: []expr.Expr{spy(0, sqltype.Null(integer)), spy(1, value)}, Comparison: comparison}
	got, err = nullif.Eval(ctx)
	if err != nil || !got.IsNull() || calls != [5]int{1, 1, 0, 0, 0} {
		t.Fatal(got, calls, err)
	}
	calls = [5]int{}
	extrema := plan.ConditionalExpr{Info: info, Kind: parser.Greatest, Args: []expr.Expr{spy(0, other), spy(1, sqltype.Null(integer)), spy(2, value), spy(3, other)}, Comparison: comparison}
	got, err = extrema.Eval(ctx)
	if err != nil || !reflect.DeepEqual(got, other) || calls != [5]int{1, 1, 1, 1, 0} {
		t.Fatal(got, calls, err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := searched.Eval(&exec.Context{EvalStatement: exec.EvalStatement{Context: canceled}}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
func TestConditionalAnalysisOrderAndMetadata(t *testing.T) {
	e := engine.New()
	for _, tc := range []struct {
		expr   string
		id     sqltype.ID
		params []sqltype.ID
	}{
		{"COALESCE($1,1)", sqltype.Int4, []sqltype.ID{sqltype.Int4}},
		{"CASE WHEN $1 THEN 1 ELSE 2 END", sqltype.Int4, []sqltype.ID{sqltype.Bool}},
		{"NULLIF($1,1)", sqltype.Int4, []sqltype.ID{sqltype.Int4}},
		{"COALESCE($1,NULL)", sqltype.Text, []sqltype.ID{sqltype.Text}},
		{"NULLIF(1,2147483648)", sqltype.Int4, nil},
		{"NULLIF(1,2.2)", sqltype.Numeric, nil},
		{"CASE WHEN TRUE THEN 1 ELSE 2147483648 END", sqltype.Int8, nil},
	} {
		b := enginetest.ExpressionBinder(t, context.Background(), e, sqltype.InputEnvironment{}, nil)
		ast := enginetest.Statement(t, "SELECT "+tc.expr+" FROM t").(*parser.Select)
		node, err := b.Bind(ast.Targets[0], analyze.ExpressionPolicy{Context: analyze.ProjectionContext})
		if err != nil {
			t.Fatal(tc.expr, err)
		}
		if node.ResultUsage().Type.ID() != tc.id || node.ResultUsage().Typmod != -1 {
			t.Fatal(tc, node.ResultUsage())
		}
		p, err := b.Finish()
		if err != nil {
			t.Fatal(err)
		}
		if p.Count != len(tc.params) {
			t.Fatal(p)
		}
		for i, id := range tc.params {
			if p.Types[i].Type.ID() != id {
				t.Fatal(p)
			}
		}
	}
	for _, tc := range []struct{ q, code, message, position, detail string }{
		{"SELECT COALESCE($1,1),COALESCE($1,TRUE) FROM t", "42804", "COALESCE types integer and boolean cannot be matched", "35", ""},
		{"SELECT CASE $1 WHEN 1 THEN 2 END FROM t", "42883", "operator does not exist: text = integer", "16", ""},
		{"SELECT $1,COALESCE($1,1) FROM t", "42P08", "inconsistent types deduced for parameter $1", "8", "integer versus text"},
	} {
		b := enginetest.ExpressionBinder(t, context.Background(), e, sqltype.InputEnvironment{}, nil)
		ast := enginetest.Statement(t, tc.q).(*parser.Select)
		var nodes []expr.Expr
		var err error
		for _, raw := range ast.Targets {
			var node expr.Expr
			node, err = b.Bind(raw, analyze.ExpressionPolicy{Context: analyze.ProjectionContext})
			if err != nil {
				break
			}
			nodes = append(nodes, node)
		}
		if err == nil {
			for _, node := range nodes {
				_, err = b.FinalizeProjection(node)
				if err != nil {
					break
				}
			}
		}
		var d *sqlstate.Error
		if !errors.As(err, &d) || d.Code != tc.code || d.Message != tc.message || d.Position != tc.position || d.Detail != tc.detail {
			t.Fatal(tc, err)
		}
	}
}

func TestConditionalCoercionOperandPosition(t *testing.T) {
	e := engine.New()
	for _, q := range []string{"SELECT COALESCE(DATE '2000-01-01',TIME '00:00:00') FROM t", "SELECT CASE WHEN TRUE THEN TIME '00:00:00' ELSE DATE '2000-01-01' END FROM t"} {
		b := enginetest.ExpressionBinder(t, context.Background(), e, sqltype.InputEnvironment{}, nil)
		raw := enginetest.Statement(t, q).(*parser.Select).Targets[0]
		_, err := b.Bind(raw, analyze.ExpressionPolicy{Context: analyze.ProjectionContext})
		var d *sqlstate.Error
		// Typed literals retain the STRING token's location, not the type name.
		wantPosition := "40"
		wantMessage := "COALESCE could not convert type time without time zone to date"
		if _, ok := raw.(parser.CaseExpr); ok {
			wantPosition = "33"
			wantMessage = "CASE/WHEN could not convert type time without time zone to date"
		}
		if !errors.As(err, &d) || d.Code != "42846" || d.Message != wantMessage || d.Position != wantPosition || d.Detail != "" || d.Hint != "" {
			t.Fatalf("%s: got %#v (%v), want 42846 %q at %s", q, d, err, wantMessage, wantPosition)
		}
	}
}
func TestConditionalPlanningDemand(t *testing.T) {
	e := engine.New()
	ctx := &exec.Context{EvalStatement: exec.EvalStatement{Context: context.Background()}}
	for _, tc := range []struct {
		expr string
		code string
	}{
		{"CASE WHEN TRUE THEN 1 ELSE 1/0 END", ""}, {"CASE WHEN FALSE THEN 1/0 ELSE 1 END", ""}, {"COALESCE(1,1/0)", ""},
		{"CASE WHEN $1 THEN 1 ELSE 1/0 END", "22012"}, {"COALESCE($1,1/0)", "22012"},
		{"CASE WHEN $1 THEN (CASE WHEN TRUE THEN 1 ELSE CAST(CAST($2 AS TEXT) AS INTEGER) END)/0 ELSE 1 END", "22012"},
	} {
		b := enginetest.ExpressionBinder(t, context.Background(), e, sqltype.InputEnvironment{}, nil)
		raw := enginetest.Statement(t, "SELECT "+tc.expr+" FROM t").(*parser.Select).Targets[0]
		node, err := b.Bind(raw, analyze.ExpressionPolicy{Context: analyze.ProjectionContext})
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = exec.PreflightCoercions(ctx, node)
		if tc.code == "" {
			if err != nil {
				t.Fatal(tc, err)
			}
		} else {
			enginetest.State(t, err, tc.code)
		}
	}
	b := enginetest.ExpressionBinder(t, context.Background(), e, sqltype.InputEnvironment{}, nil)
	raw := enginetest.Statement(t, "SELECT CASE WHEN $1 THEN 1 ELSE CAST(CAST($2 AS TEXT) AS INTEGER) END FROM t").(*parser.Select).Targets[0]
	node, err := b.Bind(raw, analyze.ExpressionPolicy{Context: analyze.ProjectionContext})
	if err != nil {
		t.Fatal(err)
	}
	boolean, _ := e.CatalogRead().LookupType(sqltype.Bool)
	text, _ := e.CatalogRead().LookupType(sqltype.Text)
	ctx.Parameters = []sqltype.Value{sqltype.Boolean(boolean, true), sqltype.String(text, "bad")}
	planned, _, err := exec.PreflightCoercions(ctx, node)
	if err != nil {
		t.Fatal("skipped parameter cast was eagerly evaluated", err)
	}
	got, err := planned.Eval(ctx)
	if err != nil {
		t.Fatal(err)
	}
	n, err := got.Integer()
	if err != nil || n != 1 {
		t.Fatal(got, err)
	}
	ctx.Parameters[0] = sqltype.Boolean(boolean, false)
	_, err = planned.Eval(ctx)
	enginetest.State(t, err, "22P02")
}

func TestConditionalConservativeAuthorizationAndOrigins(t *testing.T) {
	e := engine.New()
	owner, finish := enginetest.RoleOperation(t, e, "postgres")
	defer finish()
	enginetest.RoleExecute(t, e, owner, "CREATE USER reader")
	enginetest.RoleExecute(t, e, owner, "CREATE TABLE secret(a INT,b INT,s VARCHAR(3),r VARCHAR(3))")
	enginetest.RoleExecute(t, e, owner, "INSERT INTO secret VALUES(1,2,'x','y')")
	for _, tc := range []struct {
		q, name string
		mod     int32
	}{
		{"SELECT CASE WHEN TRUE THEN a ELSE a END FROM secret", "a", -1},
		{"SELECT COALESCE(s,r) FROM secret", "coalesce", 7},
		{"SELECT CASE WHEN TRUE THEN s ELSE r END FROM secret", "r", 7},
		{"SELECT CASE WHEN TRUE THEN s END FROM secret", "case", -1},
		{"SELECT NULLIF(s,r) FROM secret", "nullif", -1},
	} {
		result := enginetest.RoleExecute(t, e, owner, tc.q)
		schema := result.Rows.Schema()[0]
		if schema.Name != tc.name || schema.Usage.Typmod != tc.mod || schema.OriginTable != 0 || schema.OriginAttribute != 0 || schema.NullabilityKnown {
			t.Fatal(tc, schema)
		}
		result.Rows.Close()
	}
	column := enginetest.RoleTableRef(t, e, "secret")
	column.Address.SubID = 1
	reader, _ := e.Roles().Lookup("reader")
	if err := enginetest.SetObjectACL(e, context.Background(), column, authorization.ACLValue{Explicit: true, Entries: []authorization.ACLEntry{{Grantor: e.RoleStore.Published.Root.Read(authorization.PrincipalRef{}).LookupRef("postgres"), Grantee: authorization.ACLGrantee{Role: reader.Ref}, Privileges: authorization.SelectPrivilege}}}); err != nil {
		t.Fatal(err)
	}
	enginetest.RoleExecute(t, e, owner, "SET SESSION AUTHORIZATION reader")
	for _, q := range []string{"SELECT CASE WHEN TRUE THEN 1 ELSE a END FROM secret", "SELECT COALESCE(1,a) FROM secret", "SELECT CASE a WHEN 1 THEN 2 ELSE 3 END FROM secret"} {
		r := enginetest.RoleExecute(t, e, owner, q)
		r.Rows.Close()
	}
	for _, q := range []string{"SELECT CASE WHEN TRUE THEN 1 ELSE b END FROM secret", "SELECT COALESCE(1,b) FROM secret", "SELECT CASE 1 WHEN b THEN 2 ELSE 3 END FROM secret"} {
		enginetest.RoleError(t, e, owner, q, "42501", "permission denied for table secret", "")
	}
}

func TestConditionalTieRepresentationAndNameExecution(t *testing.T) {
	e := engine.New()
	floating := eType(t, e, sqltype.Float8)
	negative, err := sqltype.Float(floating, math.Copysign(0, -1))
	if err != nil {
		t.Fatal(err)
	}
	positive, err := sqltype.Float(floating, 0)
	if err != nil {
		t.Fatal(err)
	}
	info := expr.Info{Usage: floating.Usage()}
	comparison, err := sqltype.BindComparison(floating, floating, sqltype.CollationRef{}, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []parser.ConditionalKind{parser.Greatest, parser.Least} {
		node := plan.ConditionalExpr{Info: info, Kind: kind, Args: []expr.Expr{plan.LiteralExpr{Info: info, Value: negative}, plan.LiteralExpr{Info: info, Value: positive}}, Comparison: comparison}
		got, err := node.Eval(&exec.Context{EvalStatement: exec.EvalStatement{Context: context.Background()}})
		if err != nil {
			t.Fatal(err)
		}
		number, err := got.Float()
		if err != nil || !math.Signbit(number) {
			t.Fatal("tie lost first representation", number, err)
		}
	}
	name := eType(t, e, sqltype.Name)
	for _, tc := range []struct {
		expr string
		want string
		null bool
	}{
		{"COALESCE($1,'other')", "same", false},
		{"NULLIF($1,text('same'))", "", true},
		{"GREATEST($1,'other')", "same", false},
		{"CASE $1 WHEN 'same' THEN $1 ELSE 'other' END", "same", false},
	} {
		b := enginetest.ExpressionBinder(t, context.Background(), e, sqltype.InputEnvironment{}, nil)
		b.Params.Parameters[1] = name.Usage()
		raw := enginetest.Statement(t, "SELECT "+tc.expr+" FROM t").(*parser.Select).Targets[0]
		node, err := b.Bind(raw, analyze.ExpressionPolicy{Context: analyze.ProjectionContext})
		if err != nil {
			t.Fatal(tc, err)
		}
		if node.ResultUsage().Type != name {
			t.Fatal(tc, node.ResultUsage())
		}
		got, err := node.Eval(&exec.Context{EvalStatement: exec.EvalStatement{Context: context.Background(), Parameters: []sqltype.Value{sqltype.String(name, "same")}}})
		if err != nil {
			t.Fatal(tc, err)
		}
		if got.IsNull() != tc.null {
			t.Fatal(tc, got)
		}
		if !tc.null {
			text, err := got.Text()
			if err != nil || text != tc.want {
				t.Fatal(tc, text, err)
			}
		}
	}
	mood, err := sqltype.Enum(45000, "mood", "public.mood", []string{"z", "a"})
	if err != nil {
		t.Fatal(err)
	}
	wrapped, err := sqltype.Domain(45001, "wrapped", "public.wrapped", mood.Usage())
	if err != nil {
		t.Fatal(err)
	}
	first, err := wrapped.Input(context.Background(), "z", -1)
	if err != nil {
		t.Fatal(err)
	}
	last, err := wrapped.Input(context.Background(), "a", -1)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		expr string
		want sqltype.Value
	}{
		{"GREATEST($1,$2,$3)", last},
		{"LEAST($1,$2,$3)", first},
	} {
		b := enginetest.ExpressionBinder(t, context.Background(), e, sqltype.InputEnvironment{}, nil)
		for number := 1; number <= 3; number++ {
			b.Params.Parameters[number] = wrapped.Usage()
		}
		raw := enginetest.Statement(t, "SELECT "+tc.expr+" FROM t").(*parser.Select).Targets[0]
		node, err := b.Bind(raw, analyze.ExpressionPolicy{Context: analyze.ProjectionContext})
		if err != nil {
			t.Fatal(tc.expr, err)
		}
		if node.ResultUsage().Type != wrapped {
			t.Fatal("enum extrema lost domain result descriptor", node.ResultUsage())
		}
		for _, parameters := range [][]sqltype.Value{
			{first, sqltype.Null(wrapped), last},
			{sqltype.Null(wrapped), sqltype.Null(wrapped), sqltype.Null(wrapped)},
		} {
			got, err := node.Eval(&exec.Context{EvalStatement: exec.EvalStatement{Context: context.Background(), Parameters: parameters}})
			if err != nil {
				t.Fatal(tc.expr, err)
			}
			want := tc.want
			if parameters[0].IsNull() {
				want = sqltype.Null(wrapped)
			}
			if got.Type() != wrapped || !reflect.DeepEqual(got, want) {
				t.Fatal("enum extrema lost domain identity, declaration order or NULL", tc.expr, got, want)
			}
		}
	}
}

func TestConditionalStoredDefaultRetagProviders(t *testing.T) {
	source, target := engine.New(), engine.New()
	b := enginetest.ExpressionBinder(t, context.Background(), source, sqltype.InputEnvironment{}, nil)
	b.Consumer.DefaultConsumer = true
	raw := enginetest.Statement(t, "SELECT CASE 2147483648 WHEN 2147483648 THEN COALESCE(NULL,NULLIF(2147483649,2147483650)) ELSE GREATEST(2147483651,2147483652) END FROM t").(*parser.Select).Targets[0]
	node, err := b.Bind(raw, analyze.ExpressionPolicy{Context: analyze.ProjectionContext})
	if err != nil {
		t.Fatal(err)
	}
	retained := func(old *sqltype.Descriptor) *sqltype.Descriptor {
		if old.ID() == sqltype.Int8 || old.ID() == sqltype.Bool {
			return eType(t, target, old.ID())
		}
		return old
	}
	retagged, changed, err := stored.RetagTypes(target.CatalogRead(), node, retained)
	if err != nil || !changed {
		t.Fatal(changed, err)
	}
	mapper := stored.ViewQueryRemapper{Catalog: target.CatalogRead(), Type: func(d *sqltype.Descriptor) *sqltype.Descriptor { return d }, Procedure: replacementProcedurePolicyFixture(source, target)}
	query, err := mapper.Query(&plan.ValuesNode{Rows: [][]expr.Expr{{retagged}}})
	if err != nil {
		t.Fatal(err)
	}
	retagged = query.(*plan.ValuesNode).Rows[0][0]
	got, err := retagged.Eval(&exec.Context{EvalStatement: exec.EvalStatement{Context: context.Background()}})
	if err != nil {
		t.Fatal(err)
	}
	number, err := got.Integer()
	if err != nil || number != 2147483649 || got.Type() != eType(t, target, sqltype.Int8) {
		t.Fatal(number, got.Type(), err)
	}
	old, err := node.Eval(&exec.Context{EvalStatement: exec.EvalStatement{Context: context.Background()}})
	if err != nil || old.Type() != eType(t, source, sqltype.Int8) {
		t.Fatal("retag mutated old default", old, err)
	}
	if _, err := stored.DefaultSQL(context.Background(), target.CatalogRead(), retagged); err != nil {
		t.Fatal("retagged serialization provider ownership", err)
	}
}

func TestConditionalEnumStoredExtremaRetagProviders(t *testing.T) {
	ctx := context.Background()
	source, target := engine.New(), engine.New()
	for _, e := range []*core.Engine{source, target} {
		op, done := enginetest.RoleOperation(t, e, "postgres")
		domainUnitPublish(t, e, domainUnitStage(t, e, op, "CREATE TYPE mood AS ENUM ('z','a')"))
		domainUnitPublish(t, e, domainUnitStage(t, e, op, "CREATE DOMAIN wrapped AS mood"))
		done()
	}
	oldEnum := domainUnitType(t, source.CatalogRead(), "mood").SQLType
	oldDomain := domainUnitType(t, source.CatalogRead(), "wrapped").SQLType
	newEnum := domainUnitType(t, target.CatalogRead(), "mood").SQLType
	newDomain := domainUnitType(t, target.CatalogRead(), "wrapped").SQLType
	if oldEnum == newEnum || oldDomain == newDomain {
		t.Fatal("ownership fixture did not remint descriptors")
	}
	retained := func(old *sqltype.Descriptor) *sqltype.Descriptor {
		switch old {
		case oldEnum:
			return newEnum
		case oldDomain:
			return newDomain
		default:
			return old
		}
	}
	bind := func(e *core.Engine, expression string) expr.Expr {
		t.Helper()
		b := enginetest.ExpressionBinder(t, ctx, e, sqltype.InputEnvironment{}, nil)
		b.Consumer.DefaultConsumer = true
		raw := enginetest.Statement(t, "SELECT "+expression+" FROM t").(*parser.Select).Targets[0]
		node, err := b.Bind(raw, analyze.ExpressionPolicy{Context: analyze.ProjectionContext})
		if err != nil {
			t.Fatal(err)
		}
		return node
	}
	assertValue := func(node expr.Expr, domain *sqltype.Descriptor, label string, null bool) {
		t.Helper()
		got, err := node.Eval(&exec.Context{EvalStatement: exec.EvalStatement{Context: ctx}})
		if err != nil || got.Type() != domain || got.IsNull() != null || node.ResultUsage().Type != domain {
			t.Fatal("stored extrema identity/NULL", got, node.ResultUsage(), err)
		}
		if !null {
			text, err := domain.Output(ctx, got)
			if err != nil || text != label {
				t.Fatal("stored extrema declaration order", text, label, err)
			}
		}
	}
	for _, tc := range []struct {
		expression, label string
		null              bool
	}{
		{"GREATEST('z'::wrapped,NULL::wrapped,'a'::wrapped)", "a", false},
		{"LEAST('z'::wrapped,NULL::wrapped,'a'::wrapped)", "z", false},
		{"GREATEST(NULL::wrapped,NULL::wrapped)", "", true},
		{"LEAST(NULL::wrapped,NULL::wrapped)", "", true},
	} {
		t.Run(tc.expression, func(t *testing.T) {
			node := bind(source, tc.expression)
			before := expr.InfoOf(node)
			assertValue(node, oldDomain, tc.label, tc.null)
			rendered, err := stored.DefaultSQL(ctx, source.CatalogRead(), node)
			if err != nil {
				t.Fatal("original stored rendering", err)
			}
			assertValue(bind(source, rendered), oldDomain, tc.label, tc.null)
			next, changed, err := stored.RetagTypes(engine.New().CatalogRead(), node, retained)
			if err != nil || !changed {
				t.Fatal("stored extrema reownership", changed, err)
			}
			assertValue(next, newDomain, tc.label, tc.null)
			original, reminted := node.(plan.ConditionalExpr), next.(plan.ConditionalExpr)
			expectedInfo := before
			expectedInfo.Usage.Type = newDomain
			// The retained payload belongs to the destination's type generation.
			if before.ReleaseTree == nil || reminted.Info.ReleaseTree == nil || reminted.Info.ReleaseTree == before.ReleaseTree {
				t.Fatal("reownership kept the source node-tree payload")
			}
			expectedInfo.ReleaseTree = reminted.Info.ReleaseTree
			if original.Info != before || reminted.Info != expectedInfo {
				t.Fatal("reownership changed Usage fields, properties or positions")
			}
			oldProvider, err := sqltype.BindOrdering(oldDomain.Usage())
			if err != nil {
				t.Fatal(err)
			}
			newProvider, err := sqltype.BindOrdering(newDomain.Usage())
			if err != nil || !original.Comparison.Equal(oldProvider) || !reminted.Comparison.Equal(newProvider) {
				t.Fatal("stored extrema provider ownership", err)
			}
			if &original.Args[0] == &reminted.Args[0] {
				t.Fatal("reownership retained mutable operand slice")
			}
			for i := range original.Args {
				if original.Args[i].ResultUsage().Type != oldDomain || reminted.Args[i].ResultUsage().Type != newDomain {
					t.Fatal("reownership mutated original operands")
				}
				oldValue, err := original.Args[i].Eval(&exec.Context{EvalStatement: exec.EvalStatement{Context: ctx}})
				if err != nil || oldValue.Type() != oldDomain {
					t.Fatal("original operand datum ownership", oldValue, err)
				}
				newValue, err := reminted.Args[i].Eval(&exec.Context{EvalStatement: exec.EvalStatement{Context: ctx}})
				if err != nil || newValue.Type() != newDomain || newValue.IsNull() != oldValue.IsNull() {
					t.Fatal("reminted operand datum ownership", newValue, err)
				}
			}
			rendered, err = stored.DefaultSQL(ctx, target.CatalogRead(), next)
			if err != nil {
				t.Fatal("reminted stored rendering", err)
			}
			assertValue(bind(target, rendered), newDomain, tc.label, tc.null)
			assertValue(node, oldDomain, tc.label, tc.null)
			if _, err := stored.DefaultSQL(ctx, source.CatalogRead(), node); err != nil {
				t.Fatal("original stored ownership changed", err)
			}
			invalid := reminted
			invalid.Comparison = oldProvider
			if _, err := stored.DefaultSQL(ctx, target.CatalogRead(), invalid); err == nil {
				t.Fatal("renderer accepted foreign comparison ownership")
			}
		})
	}
}

func TestConditionalInsertPlanningLockBoundary(t *testing.T) {
	for _, mode := range []string{"success", "authority", "descriptor", "shape", "epoch", "preflight", "relock", "teardown"} {
		t.Run(mode, func(t *testing.T) {
			e := engine.New()
			enginetest.Run(t, e, "CREATE TABLE t(i INT4)")
			enginetest.Run(t, e, "CREATE ROLE actor LOGIN")
			actor, _ := e.Roles().Lookup("actor")
			ctx := &castPreflightContext{Context: context.Background(), e: e, t: t, cancelAt: mode}
			op, done, err := enginetest.Operation(e, context.Background())
			if err != nil {
				t.Fatal(err)
			}
			defer done()
			ctx.Context = op.Ctx
			op.Ctx = ctx
			scope, err := e.StartStatement(op)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if !scope.Finished {
					_ = scope.Finish(context.Canceled)
				}
			}()
			var restore func()
			ctx.visit = func() {
				if scope.View != nil {
					t.Error("INSERT captured data before planning/revalidation")
				}
				if scope.LockedRef.Domain() != e.Catalog.Domain || scope.LockedDescriptor == nil {
					t.Error("INSERT lost locked relation identity")
				}
				switch mode {
				case "authority":
					op.Session.Mu.Lock()
					op.Session.Authorization.State.CurrentUser = actor.Ref
					op.Session.Mu.Unlock()
				case "teardown":
					op.Session.RequestEnd(session.CleanClose)
				case "descriptor", "shape":
					address := scope.LockedRef.Address
					original := e.Catalog.State.Get(address)
					replacement := *scope.LockedDescriptor.(*catalog.Relation)
					replacement.ObjectRevision++
					if mode == "shape" {
						replacement.Attributes = append([]int32(nil), replacement.Attributes...)
						replacement.Attributes[0]++
					} else {
						replacement.Comment = "compatible metadata revision"
					}
					e.Catalog.State.SetDescriptor(address, &replacement)
					restore = func() { e.Catalog.State.SetDescriptor(address, original) }
				case "epoch":
					original := e.Catalog.State.Epoch()
					e.Catalog.State.SetEpoch(e.Catalog.State.Epoch() + 1)
					restore = func() { e.Catalog.State.SetEpoch(original) }
				}
			}
			result, executeErr := scope.Execute(enginetest.Statement(t, "INSERT INTO t VALUES(CASE WHEN TRUE THEN 1+2 ELSE CAST(CAST($1 AS TEXT) AS INTEGER) END)"), 1, func(c context.Context, signature analyze.ParameterInfo, frame []sqltype.Value, environment sqltype.InputEnvironment) error {
				value, err := signature.Types[0].Type.Input(c, "bad", -1)
				if err != nil {
					return err
				}
				frame[0] = value
				ctx.armed = true
				return nil
			})
			ctx.armed = false
			if restore != nil {
				e.Mu.Lock()
				restore()
				e.Mu.Unlock()
			}
			capturedView := scope.View != nil
			finishErr := scope.Finish(executeErr)
			done()
			if finishErr != executeErr {
				t.Error(finishErr, executeErr)
			}
			if !ctx.entered {
				t.Error("INSERT planning never entered unlocked checkpoint")
			}
			switch mode {
			case "success":
				if executeErr != nil || result.Count != 1 {
					t.Error(result, executeErr)
				}
			case "authority":
				enginetest.State(t, executeErr, "42501")
			case "descriptor", "shape", "epoch":
				if !errors.Is(executeErr, ids.ErrCatalogReplaced) {
					t.Error(executeErr)
				}
			default:
				if !errors.Is(executeErr, context.Canceled) {
					t.Error(executeErr)
				}
			}
			if mode != "success" && (result.Rows != nil || capturedView) {
				t.Error("failed INSERT planning captured data")
			}
			want := int64(0)
			if mode == "success" {
				want = 1
			}
			published := enginetest.Run(t, e, "SELECT i FROM t")
			if published.Rows != nil {
				if err := published.Rows.Close(); err != nil {
					t.Error(err)
				}
			}
			if published.Count != want {
				t.Errorf("INSERT publication count %d, want %d", published.Count, want)
			}
		})
	}
}

func TestConditionalDefaultDecisivePolicy(t *testing.T) {
	bad := "CAST(CAST('oops' AS TEXT) AS INTEGER)=1"
	for _, tc := range []struct {
		expr string
		want bool
	}{
		{"CASE WHEN TRUE THEN FALSE AND " + bad + " ELSE FALSE END", false},
		{"CASE WHEN TRUE THEN TRUE OR " + bad + " ELSE FALSE END", true},
		{"COALESCE(NULL,FALSE AND " + bad + ")", false},
		{"COALESCE(NULL,TRUE OR " + bad + ")", true},
	} {
		t.Run(tc.expr, func(t *testing.T) {
			e := engine.New()
			enginetest.Run(t, e, "CREATE TABLE d(a BOOL DEFAULT ("+tc.expr+"),k INT DEFAULT 1)")
			view := e.CatalogRead()
			ref := enginetest.RoleTableRef(t, e, "d")
			d := view.MustRelation(ref.Address)
			original := d.ColumnMeta.Defaults[d.Attributes[0]]
			c := &exec.Context{EvalStatement: exec.EvalStatement{Context: context.Background()}}
			planned, changed, err := exec.PreflightCoercionsWithPolicy(c, original.Expression, true)
			if err != nil || !changed {
				t.Fatal(planned, changed, err)
			}
			if planned.Properties() != original.Expression.Properties() || planned.ResultUsage() != original.Expression.ResultUsage() || planned.SourcePosition() != original.Expression.SourcePosition() {
				t.Fatal("analysis metadata changed")
			}
			value, err := planned.Eval(c)
			if err != nil {
				t.Fatal(err)
			}
			truth, err := plan.TruthOf(value)
			if err != nil || truth == plan.Unknown || (truth == plan.True) != tc.want {
				t.Fatal(truth, err, tc.want)
			}
			_, _, err = exec.PreflightCoercions(c, original.Expression)
			var diagnostic *sqlstate.Error
			want := sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "22P02", Message: `invalid input syntax for type integer: "oops"`}
			if !errors.As(err, &diagnostic) || *diagnostic != want {
				t.Fatalf("ordinary policy: %#v (%v), want %#v", diagnostic, err, want)
			}
			enginetest.Run(t, e, "INSERT INTO d VALUES(DEFAULT,DEFAULT)")
			enginetest.Run(t, e, "CREATE TABLE src(i INT)")
			if r := enginetest.Run(t, e, "INSERT INTO d(k) SELECT i FROM src"); r.Count != 0 {
				t.Fatal(r.Count)
			}
			enginetest.Run(t, e, "INSERT INTO d(k) VALUES(1)")
			enginetest.Run(t, e, "INSERT INTO src VALUES(1)")
			if r := enginetest.Run(t, e, "INSERT INTO d(k) SELECT i FROM src"); r.Count != 1 {
				t.Fatal(r.Count)
			}
			if err := (core.RelationProvider).Validate(view, d); err != nil {
				t.Fatal("stored definition invalid", err)
			}
			if !reflect.DeepEqual(d.ColumnMeta.Defaults[d.Attributes[0]], original) {
				t.Fatal("stored default changed")
			}
		})
	}
	for _, expr := range []string{
		"CASE WHEN TRUE THEN TRUE AND " + bad + " ELSE FALSE END",
		"CASE WHEN TRUE THEN FALSE OR " + bad + " ELSE FALSE END",
		"COALESCE(NULL,NULL AND " + bad + ")",
		"COALESCE(NULL,NULL OR " + bad + ")",
	} {
		e := engine.New()
		enginetest.Run(t, e, "CREATE TABLE d(a BOOL DEFAULT ("+expr+"))")
		ref := enginetest.RoleTableRef(t, e, "d")
		d := e.CatalogRead().MustRelation(ref.Address)
		_, _, err := exec.PreflightCoercionsWithPolicy(&exec.Context{EvalStatement: exec.EvalStatement{Context: context.Background()}}, d.ColumnMeta.Defaults[d.Attributes[0]].Expression, true)
		enginetest.State(t, err, "22P02")
		enginetest.Run(t, e, "INSERT INTO d VALUES(FALSE)")
	}
}

func TestConditionalInsertPlanningPriorityAtomicity(t *testing.T) {
	e := engine.New()
	enginetest.Run(t, e, "CREATE TABLE d(id INT NOT NULL,v INT DEFAULT CAST(CAST('declared' AS TEXT) AS INTEGER))")
	enginetest.Run(t, e, "INSERT INTO d VALUES(0,9)")
	enginetest.Run(t, e, "CREATE ROLE actor LOGIN")
	actor, _ := e.Roles().Lookup("actor")
	for _, denied := range []bool{false, true} {
		op, done, err := enginetest.Operation(e, context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if denied {
			op.Session.Mu.Lock()
			op.Session.Authorization.State.CurrentUser = actor.Ref
			op.Session.Mu.Unlock()
		}
		scope, err := e.StartStatement(op)
		if err != nil {
			done()
			t.Fatal(err)
		}
		_, executeErr := scope.Execute(enginetest.Statement(t, "INSERT INTO d(id) VALUES(CASE WHEN TRUE THEN CAST(CAST('supplied' AS TEXT) AS INTEGER) ELSE 0 END)"), 0, nil)
		finishErr := scope.Finish(executeErr)
		done()
		if finishErr != executeErr {
			t.Fatal(finishErr, executeErr)
		}
		var diagnostic *sqlstate.Error
		want := sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "22P02", Message: `invalid input syntax for type integer: "supplied"`}
		if !errors.As(executeErr, &diagnostic) || *diagnostic != want {
			t.Fatalf("supplied/default/ACL priority: %#v (%v), want %#v", diagnostic, executeErr, want)
		}
	}
	r := enginetest.Run(t, e, "SELECT * FROM d")
	got := enginetest.Tuples(r)
	r.Rows.Close()
	if !reflect.DeepEqual(got, [][]driver.Value{{int64(0), int64(9)}}) {
		t.Fatal("partial supplied/default publication", got)
	}
	enginetest.Run(t, e, "CREATE TABLE t(i INT NOT NULL)")
	enginetest.Run(t, e, "INSERT INTO t VALUES(5)")
	q := "INSERT INTO t VALUES(COALESCE(1,CAST(CAST($1 AS TEXT) AS INTEGER))),(CASE WHEN TRUE THEN CAST(CAST($1 AS TEXT) AS INTEGER) ELSE 0 END)"
	_, err := enginetest.Execute(e, context.Background(), enginetest.Statement(t, q), []driver.NamedValue{{Ordinal: 1, Value: "bad"}})
	enginetest.State(t, err, "22P02")
	r = enginetest.Run(t, e, "SELECT i FROM t")
	got = enginetest.Tuples(r)
	r.Rows.Close()
	if !reflect.DeepEqual(got, [][]driver.Value{{int64(5)}}) {
		t.Fatal("partial later-row publication", got)
	}
	if r := enginetest.Run(t, e, q, "7"); r.Count != 2 {
		t.Fatal(r.Count)
	}
	r = enginetest.Run(t, e, "SELECT i FROM t ORDER BY i")
	got = enginetest.Tuples(r)
	r.Rows.Close()
	if !reflect.DeepEqual(got, [][]driver.Value{{int64(1)}, {int64(5)}, {int64(7)}}) {
		t.Fatal("healthy INSERT reuse", got)
	}
}

// evalContext recovers the engine evaluation context in test probes. A nil or
// foreign context yields nil.
func evalContext(ctx expr.Context) *exec.Context {
	c, _ := ctx.(*exec.Context)
	return c
}

func eType(t *testing.T, e *core.Engine, id sqltype.ID) *sqltype.Descriptor {
	t.Helper()
	typ, ok := e.CatalogRead().LookupType(id)
	if !ok {
		t.Fatal(id)
	}
	return typ
}

// The importer arms this context after analysis/import. The first following
// cancellation checkpoint is preflight entry. TryLock observes lock ownership
// deterministically, without sleeps, goroutines, or a production test hook.
type castPreflightContext struct {
	context.Context
	e        *core.Engine
	t        *testing.T
	armed    bool
	entered  bool
	cancelAt string
	visit    func()
}

func (c *castPreflightContext) Err() error {
	if !c.armed {
		return c.Context.Err()
	}
	if !c.e.Mu.TryLock() {
		if !c.entered {
			c.t.Error("SELECT preflight entered with Engine.mu held")
			return context.Canceled
		}
		if c.cancelAt == "relock" {
			return context.Canceled
		}
		return c.Context.Err()
	}
	defer c.e.Mu.Unlock()
	if !c.entered {
		c.entered = true
		c.visit()
	}
	if c.cancelAt == "preflight" {
		return context.Canceled
	}
	return c.Context.Err()
}
