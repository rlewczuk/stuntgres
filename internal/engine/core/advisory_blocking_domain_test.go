package core_test

import (
	"context"
	"errors"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func TestAdvisoryBlockingDomainInput(t *testing.T) {
	e := engine.New()
	op, done := enginetest.RoleOperation(t, e, "postgres")
	defer done()
	for _, ddl := range []string{
		"CREATE DOMAIN public.advisory_inner AS integer CHECK(VALUE > 0)",
		"CREATE DOMAIN public.advisory_outer AS integer CHECK(VALUE >= 0)",
	} {
		enginetest.RoleExecute(t, e, op, ddl)
	}
	view := e.CatalogRead()
	outer := domainUnitType(t, view, "advisory_outer")
	target := outer.SQLType
	integer, _ := view.LookupType(sqltype.Int4)
	c := &exec.Context{EvalStatement: exec.EvalStatement{Context: context.Background(), Catalog: view}}
	// Volatile calls are not admitted in stored domain declarations. Exercise
	// the real active-frame executor instead, replacing only this context's
	// detached executable recipe after ordinary programme initialization.
	// Nothing is published or rendered as a supported SQL domain definition.
	if err := core.PrepareDomainChecks(c, outer); err != nil {
		t.Fatal(err)
	}
	probeBinder := enginetest.ExpressionBinder(t, context.Background(), e, sqltype.InputEnvironment{}, nil)
	base := target.DomainBase()
	probeBinder.Clause.DomainValueUsage = &base
	probeBinder.Consumer.CheckConsumer, probeBinder.Params.NoParameters = true, true
	probeBinder.Query.Namespace = &analyze.QueryNamespace{}
	probeRaw := enginetest.Statement(t, "SELECT pg_try_advisory_lock(NULL::integer, (VALUE::public.advisory_inner)::integer) IS NULL AND pg_blocking_pids(NULLIF((VALUE::public.advisory_inner)::integer,(VALUE::public.advisory_inner)::integer)) IS NULL AND CASE WHEN false THEN pg_safe_snapshot_blocking_pids(1/0) IS NULL ELSE true END").(*parser.Select).Targets[0]
	probe, err := probeBinder.BindBoolean(probeRaw, analyze.ProjectionContext, "CHECK")
	if err != nil {
		t.Fatal(err)
	}
	programme := c.PreparedDomainChecks[outer]
	programme.Expressions = []expr.Expr{probe}
	c.PreparedDomainChecks[outer] = programme
	for _, number := range []int64{1, 0} {
		value, err := sqltype.Integer(integer, number)
		if err != nil {
			t.Fatal(err)
		}
		err = c.CheckDomain(c.Context, target, value)
		if number == 1 && err != nil {
			t.Fatal("active outer frame failed nested conversion", err)
		}
		if number == 0 {
			var diagnostic *sqlstate.Error
			if !errors.As(err, &diagnostic) || diagnostic.Code != "23514" || diagnostic.DataType != "advisory_inner" {
				t.Fatal("NULL suppressed demanded nested conversion", err)
			}
		}
		if c.Domain.ValueActive || c.Input.DomainChecks != nil || c.Domain.FrameUsage.Type != nil || c.Domain.Value.Type() != nil {
			t.Fatal("domain frame/input escaped", c.Domain.FrameUsage, c.Input.DomainChecks)
		}
	}
	if err := c.CheckDomain(c.Context, target, sqltype.Null(integer)); err != nil {
		t.Fatal("NULL candidate", err)
	}
	if c.Domain.ValueActive || c.Input.DomainChecks != nil {
		t.Fatal("NULL frame escaped")
	}

	// The old fixed advisory cast keeps child properties and does not add a
	// cast routine reference. Compare that behavior at the real Binder port.
	b := enginetest.ExpressionBinder(t, context.Background(), e, sqltype.InputEnvironment{}, nil)
	raw := enginetest.Statement(t, "SELECT pg_advisory_lock(1::smallint)").(*parser.Select).Targets[0].(parser.FunctionExpr)
	argument, err := b.AnalyzeArgument(raw.Args[0], functions.AnalysisRequest{Intent: functions.DirectDeferredArgument})
	if err != nil {
		t.Fatal(err)
	}
	node, err := b.BindFunctionProvider(raw)
	if err != nil {
		t.Fatal(err)
	}
	cast := node.(functions.Advisory).Args[0].(plan.CoercionExpr)
	if cast.Properties() != argument.Expression.Properties() || expr.InfoOf(cast).RoutineReference != nil {
		t.Fatal("bare advisory coercion changed properties or routine identity", cast.Properties(), argument.Expression.Properties())
	}
	// Reconstruct an actual CASE child through the generic simplifier. The
	// inquiry follows the resulting child's properties, not stale outer facts.
	caseRaw := enginetest.Statement(t, "SELECT pg_blocking_pids(CASE WHEN true THEN 0 ELSE $1 END)").(*parser.Select).Targets[0]
	boundCase, err := b.Bind(caseRaw, analyze.ExpressionPolicy{Context: analyze.ProjectionContext})
	if err != nil {
		t.Fatal(err)
	}
	original := boundCase.(functions.BlockingInquiry)
	original.Property.RowDependent = true
	simplified, _, err := exec.SimplifyConditional(&exec.Context{EvalStatement: exec.EvalStatement{Context: context.Background()}}, original, false)
	if err != nil {
		t.Fatal(err)
	}
	rebuilt := simplified.(functions.BlockingInquiry)
	want := rebuilt.Arg.Properties()
	want.Volatility = expr.Volatile
	if rebuilt.Properties() != want || rebuilt.Properties().RowDependent || !original.Properties().RowDependent {
		t.Fatal("CASE reconstruction changed property rule or source", rebuilt.Properties(), want, original.Properties())
	}
	staged := expr.InfoOf(original)
	staged.Property.StageDependent = true
	substitute, err := expr.Substitute(original, staged, []expr.Expr{rebuilt.Arg})
	if err != nil || substitute.Properties() != staged.Property || substitute.ResultUsage() != staged.Usage || substitute.(functions.BlockingInquiry).Kind != original.Kind {
		t.Fatal("stage substitution lost supplied facts", substitute, err)
	}
}

func domainUnitType(t *testing.T, view catalog.Read, name string) *catalog.Type {
	t.Helper()
	addresses := view.Lookup(ids.NameKey{ClassID: ids.TypeClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PublicNamespaceOID}, Name: name})
	if len(addresses) != 1 {
		t.Fatal(name, addresses)
	}
	return view.MustType(addresses[0])
}
