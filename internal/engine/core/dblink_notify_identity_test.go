package core_test

import (
	"context"
	"reflect"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/sqltype"
)

func TestDblinkNotifyInstalledIdentity(t *testing.T) {
	ctx := context.Background()
	e := engine.New()
	installed := dblinkUnitInstall(t, e)
	view := e.CatalogRead()
	foreign := engine.New()
	dblinkUnitInstall(t, foreign)
	b := enginetest.ExpressionBinder(t, ctx, e, sqltype.InputEnvironment{}, nil)
	b.Clause.AggregateClause = "SELECT"
	var calls [2]plan.InstalledDblinkNotifyExpr
	for i, signature := range [...]catalog.ProcedureSignature{"", "25"} {
		raw := enginetest.FunctionCall(functions.DblinkNotifyName)
		if i == 1 {
			raw = enginetest.FunctionCall(functions.DblinkNotifyName, enginetest.StringLiteral("not_executed"))
		}
		bound, err := b.BindFunctionProvider(raw)
		if err != nil {
			t.Fatal(err)
		}
		n, ok := bound.(plan.InstalledDblinkNotifyExpr)
		if !ok || n.Named != (i == 1) || n.Ref.Address != installed.Members[26+i] || n.Procedure != view.MustProcedure(n.Ref.Address) || n.RoutineReference != n.Procedure {
			t.Fatalf("overload %d lost installed ownership: %T", i, bound)
		}
		calls[i] = n
		p := n.Procedure
		symbol, err := extension.ProcedureSymbol(view, p)
		if err != nil || symbol != functions.DblinkNotifyName || p.Origin.Declaration != 26+i || p.Signature != signature || p.Result != 2249 ||
			!p.Strict || p.Volatility != expr.Volatile || p.SecurityDefiner || !p.Installed.ReturnsSet || p.Installed.Rows != 1000 || p.Installed.Parallel != 'r' {
			t.Fatal("wrong sealed declaration", i, symbol, p, err)
		}
		outputs, shape := p.OutputDeclaration(), n.Usage.Type
		if outputs == nil || outputs.Len() != 3 || outputs.Inputs() != i || (i == 1 && (outputs.Name(0) != "conname" || p.Installed.ArgumentNames[0] != "conname")) ||
			shape.ID() != 2249 || !shape.IsComposite() || shape.CompositeLen() != 3 || !n.Properties().StageDependent || n.PlanningFold() != expr.FoldNever {
			t.Fatal("wrong installed row source", i, n.Usage, outputs)
		}
		for j, name := range [...]string{"notify_name", "be_pid", "extra"} {
			id := [...]sqltype.ID{sqltype.Text, sqltype.Int4, sqltype.Text}[j]
			typ, _ := view.LookupType(id)
			field := shape.CompositeMember(j)
			if field.Attribute != int32(j+1) || field.Name != name || field.Usage != typ.Usage() || outputs.Type(j) != ids.OID(id) || outputs.Name(i+j) != name {
				t.Fatal("wrong OUT member", i, field)
			}
		}
		if err := stored.ValidateInstalledDblinkNotify(n, view); err != nil {
			t.Fatal(err)
		}
		dynamic, err := stored.HasDynamicSourceDependency(view, []catalog.ExpressionDependency{{Ref: n.Ref}}, nil)
		if err != nil || dynamic {
			t.Errorf("overload %d: endpoint notification drain classified as a dynamic local storage source: dynamic=%t err=%v", i, dynamic, err)
		}
		if stored.ValidateInstalledDblinkNotify(n, foreign.CatalogRead()) == nil {
			t.Fatal("accepted foreign catalog")
		}
		rebuilt, err := expr.Substitute(n, n.Info, n.Children())
		if err != nil || !reflect.DeepEqual(rebuilt, n) || !n.SameSourceOccurrence(rebuilt) {
			t.Fatal("substitution changed selected overload or occurrence", err)
		}
		mapped, err := stored.RemapExpression(n, func(ref ids.ObjectRef) ids.ObjectRef { return ref }, nil)
		if err != nil || !reflect.DeepEqual(mapped, n) {
			t.Fatal("identity remap changed source", err)
		}
		other := n
		other.Pos.Offset++
		if n.SameSourceOccurrence(other) {
			t.Fatal("distinct written calls coalesced")
		}
		for _, mutate := range []func(*plan.InstalledDblinkNotifyExpr){
			func(n *plan.InstalledDblinkNotifyExpr) { n.Named = !n.Named },
			func(n *plan.InstalledDblinkNotifyExpr) { n.Ref.Epoch++ },
			func(n *plan.InstalledDblinkNotifyExpr) { n.Ref.Address = installed.Members[26+(1-i)] },
			func(n *plan.InstalledDblinkNotifyExpr) { n.RoutineReference = nil },
			func(n *plan.InstalledDblinkNotifyExpr) { n.RoutineReference = view.MustProcedure(installed.Members[6]) },
			func(n *plan.InstalledDblinkNotifyExpr) { n.Usage = shape.CompositeMember(0).Usage },
		} {
			bad := n
			mutate(&bad)
			if stored.ValidateInstalledDblinkNotify(bad, view) == nil {
				t.Fatal("forged source carrier accepted", i)
			}
		}
		for _, mutate := range []func(*catalog.Procedure){
			func(p *catalog.Procedure) { p.Display.Source = "dblink_disconnect" },
			func(p *catalog.Procedure) { p.Installed.Outputs = nil },
			func(p *catalog.Procedure) { p.Implementation = extension.StockPgrowlocks },
			func(p *catalog.Procedure) { origin := *p.Origin; origin.Declaration = 26 + (1 - i); p.Origin = &origin },
		} {
			state := catalog.CloneState(view.State())
			bad := *p
			mutate(&bad)
			state.SetDescriptor(p.Address(), &bad)
			if extension.StockDblink.ValidateProcedure(e.Catalog.Read(state), &bad) == nil {
				t.Fatal("forged installed declaration accepted", i)
			}
		}
	}
	wrong := calls[0]
	wrong.Procedure, wrong.RoutineReference, wrong.Ref = calls[1].Procedure, calls[1].Procedure, calls[1].Ref
	if stored.ValidateInstalledDblinkNotify(wrong, view) == nil {
		t.Fatal("default call accepted the authentic named slot")
	}
	enginetest.Run(t, e, "ALTER FUNCTION dblink_get_notify() SET application_name='notify-environment'")
	current := e.CatalogRead()
	if current.MustProcedure(calls[0].Ref.Address).Configuration == nil {
		t.Fatal("ALTER did not publish a current environment")
	}
	if err := stored.ValidateInstalledDblinkNotify(calls[0], current); err != nil {
		t.Fatal("captured call rejected current authentic environment", err)
	}
}
