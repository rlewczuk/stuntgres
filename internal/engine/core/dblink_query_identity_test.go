package core_test

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/sqltype"
)

func TestDblinkQueryIdentity(t *testing.T) {
	e := engine.New()
	installed := dblinkUnitInstall(t, e)
	enginetest.Run(t, e, "CREATE TYPE dq_identity_payload AS (label varchar(7))")
	view := e.CatalogRead()
	if err := extension.StockDblink.ValidateExtension(view, installed); err != nil {
		t.Fatal(err)
	}
	for i, tc := range []struct{ args, signature string }{
		{"'named'::text,'query'", "25,25"},
		{"'named','query',false", "25,25,16"},
		{"'query'", "25"},
		{"'query',false", "25,16"},
	} {
		_, n := bindDblinkQueryIdentity(t, e, tc.args)
		p := view.MustProcedure(installed.Members[13+i])
		if n.Procedure != p || n.RoutineReference != p || n.Ref != view.CatalogOwner().Domain.Ref(view.Epoch(), p.Address()) || n.Signature() != tc.signature || p.Origin.Declaration != 13+i {
			t.Fatal("binding lost the ordinary winner's installed identity", tc.args, n.Signature(), n.Ref)
		}
		if p.Name() != "dblink" || p.Result != 2249 || p.RoutineKind != catalog.FunctionRoutine || !p.Strict || p.SecurityDefiner || p.Volatility != expr.Volatile || p.CostEstimate() != 1 || p.RowEstimate() != 1000 ||
			p.Installed != (catalog.InstalledRoutineDeclaration{Parallel: 'r', ReturnsSet: true, Rows: 1000}) ||
			p.Display != (catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: "dblink_record", Binary: "$libdir/dblink", HasBinary: true}) ||
			!extension.StockDblink.SupportsRoutineEnvironment(p) || extension.StockDblink.SupportsConnectionRoutine(p) {
			t.Fatal("incorrect query declaration", tc.args, p)
		}
		if err := stored.ValidateInstalledDblinkQuery(n, view); err != nil {
			t.Fatal(err)
		}
	}

	b := enginetest.ExpressionBinder(t, context.Background(), e, sqltype.InputEnvironment{}, nil)
	b.Clause.AggregateClause = "FROM"
	raw := enginetest.FunctionCall("dblink", enginetest.StringLiteral("unexecuted query"))
	unresolved, err := b.BindFunctionSource(raw)
	if err != nil {
		t.Fatal(err)
	}
	deferred := unresolved.(plan.InstalledDblinkQueryExpr)
	if !deferred.Usage.Type.IsDeferredRecord() || extension.ValidateDblinkQueryCall(view, deferred.Procedure, deferred.DblinkQuery) != nil || stored.ValidateInstalledDblinkQuery(deferred, view) != nil {
		t.Fatal("undeclared record rejected")
	}
	_, err = b.CompleteFunctionDefinitions(raw, deferred, nil)
	if err == nil {
		t.Fatal("FROM accepted an undeclared result")
	}

	source, n := bindDblinkQueryIdentity(t, e, "'named','query',false")
	if n.Usage.Type.CompositeLen() != 2 || n.Usage.Type.CompositeMember(0).Usage.Type.ID() != sqltype.VarChar || n.Usage.Type.CompositeMember(0).Usage.Typmod != 7 ||
		n.Usage.Type.CompositeMember(1).Usage.Type.CompositeMember(0).Usage.Typmod != 11 ||
		n.IntrinsicVolatility() != expr.Volatile || n.PlanningFold() != expr.FoldNever {
		t.Fatal("call did not retain the caller's ordered typed source", n.Usage)
	}
	children := n.Children()
	rebuilt, err := n.Rebuild(n.Info, children)
	children[0] = nil
	if err != nil || !reflect.DeepEqual(n, rebuilt) || !n.SameSourceOccurrence(rebuilt) {
		t.Fatal("rebuild lost the capture or borrowed child storage", err)
	}
	member := n.Usage.Type.CompositeMember(0)
	member.Usage.Typmod++
	shape, err := sqltype.RecordShape([]sqltype.CompositeMember{member, n.Usage.Type.CompositeMember(1)})
	if err != nil {
		t.Fatal(err)
	}
	different := n
	different.Usage = shape.Usage()
	if n.SameSourceOccurrence(different) || n.SameGroup(different, func(a, b expr.Expr) bool { return reflect.DeepEqual(a, b) }, false) {
		t.Fatal("distinct source record definitions were conflated")
	}

	state := catalog.CloneState(view.State())
	current := *n.Procedure
	current.SecurityDefiner = true
	current.Configuration = catalog.NewRoutineConfiguration([]string{"application_name=query-environment"})
	current.Cost, current.Rows, current.Parallel = 19, 5, 's'
	state.SetDescriptor(current.Address(), &current)
	if err := stored.ValidateInstalledDblinkQuery(n, e.Catalog.Read(state)); err != nil {
		t.Fatal("captured query did not follow current routine configuration", err)
	}
	target := engine.New()
	enginetest.Run(t, target, "CREATE SCHEMA dq_identity_padding")
	dblinkUnitInstall(t, target)
	enginetest.Run(t, target, "CREATE TYPE dq_identity_payload AS (label varchar(7))")
	_, want := bindDblinkQueryIdentity(t, target, "'named','query',false")
	for name, mutate := range map[string]func(*plan.InstalledDblinkQueryExpr){
		"epoch": func(bad *plan.InstalledDblinkQueryExpr) { bad.Ref.Epoch++ },
		"slot": func(bad *plan.InstalledDblinkQueryExpr) {
			p := *bad.Procedure
			origin := *p.Origin
			origin.Declaration--
			p.Origin = &origin
			bad.Procedure, bad.RoutineReference = &p, &p
		},
		"symbol": func(bad *plan.InstalledDblinkQueryExpr) {
			p := *bad.Procedure
			p.Display.Source = "dblink"
			bad.Procedure, bad.RoutineReference = &p, &p
		},
		"operand": func(bad *plan.InstalledDblinkQueryExpr) {
			info := expr.InfoOf(bad.Args[0])
			counterfeit := *info.Usage.Type
			info.Usage.Type = &counterfeit
			bad.Args[0] = plan.LiteralExpr{Info: info}
		},
		"shape": func(bad *plan.InstalledDblinkQueryExpr) { bad.Usage = want.Usage },
	} {
		bad := n
		mutate(&bad)
		if stored.ValidateInstalledDblinkQuery(bad, view) == nil {
			t.Fatal("forged carrier accepted", name)
		}
	}

	if n.Ref.Address == want.Ref.Address || stored.ValidateInstalledDblinkQuery(n, target.CatalogRead()) == nil {
		t.Fatal("remap needs a distinct installed address and catalog authority")
	}
	destination := target.CatalogRead()
	remap := stored.ViewQueryRemapper{
		Catalog: destination,
		Ref: func(ref ids.ObjectRef) ids.ObjectRef {
			if ref == n.Ref {
				return want.Ref
			}
			return ref
		},
		Type: analyze.RecordTypeMapper(func(typ *sqltype.Descriptor) *sqltype.Descriptor {
			if typ == nil {
				return nil
			}
			if typ == n.Usage.Type.CompositeMember(1).Usage.Type {
				return want.Usage.Type.CompositeMember(1).Usage.Type
			}
			mapped, _ := destination.LookupType(typ.ID())
			return mapped
		}),
		Procedure: func(p *catalog.Procedure) (*catalog.Procedure, error) {
			if p != n.Procedure {
				return nil, fmt.Errorf("unexpected capture %v", p)
			}
			return want.Procedure, nil
		},
	}
	mapped, err := remap.Query(source)
	if err != nil {
		t.Fatal(err)
	}
	got := mapped.(*plan.FunctionFromNode).Calls[0].(plan.InstalledDblinkQueryExpr)
	if got.Ref != want.Ref || got.Procedure != want.Procedure || got.RoutineReference != want.Procedure || got.Usage.Type == n.Usage.Type || !sqltype.SameRecordUsage(got.Usage, want.Usage) {
		t.Fatal("remap lost new reference, provider or member authority", got.Ref, got.Usage)
	}
}

func bindDblinkQueryIdentity(t *testing.T, e *core.Engine, args string) (*plan.FunctionFromNode, plan.InstalledDblinkQueryExpr) {
	t.Helper()
	op, done := enginetest.RoleOperation(t, e, "postgres")
	defer done()
	q := enginetest.BindSelect(t, e, op, "SELECT * FROM dblink("+args+") AS r(v varchar(3), item dq_identity_payload)")
	source := analyze.ViewFromRoot(q.Root).(*plan.FunctionFromNode)
	return source, source.Calls[0].(plan.InstalledDblinkQueryExpr)
}
