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
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func TestDblinkConnectionIdentity(t *testing.T) {
	e := engine.New()
	installed := dblinkUnitInstall(t, e)
	view := e.CatalogRead()
	if len(installed.Members) != 28 || len(installed.Installation.Declarations) != 28 {
		t.Fatal("selected manifest is not twenty-eight authentic origins")
	}
	for offset, tc := range []struct {
		slot                    int
		name, symbol, signature string
		result                  uint32
		strict, definer         bool
	}{
		{6, "dblink_connect", "dblink_connect", "25", 25, true, false},
		{7, "dblink_connect", "dblink_connect", "25,25", 25, true, false},
		{8, "dblink_connect_u", "dblink_connect", "25", 25, true, true},
		{9, "dblink_connect_u", "dblink_connect", "25,25", 25, true, true},
		{10, "dblink_disconnect", "dblink_disconnect", "", 25, true, false},
		{11, "dblink_disconnect", "dblink_disconnect", "25", 25, true, false},
		{12, "dblink_get_connections", "dblink_get_connections", "", 1009, false, false},
		{22, "dblink_exec", "dblink_exec", "25,25", 25, true, false},
		{23, "dblink_exec", "dblink_exec", "25,25,16", 25, true, false},
		{24, "dblink_exec", "dblink_exec", "25", 25, true, false},
		{25, "dblink_exec", "dblink_exec", "25,16", 25, true, false},
	} {
		p := view.MustProcedure(installed.Members[tc.slot])
		symbol, err := extension.ProcedureSymbol(view, p)
		name, nameErr := extension.ProcedureInstallationName(view, p)
		binding, bindingErr := extension.ProcedureBindingName(view, p)
		if err != nil || nameErr != nil || bindingErr != nil || symbol != tc.symbol || name != tc.name || binding != tc.name || p.Origin.Declaration != tc.slot || string(p.Signature) != tc.signature || uint32(p.Result) != tc.result || p.Strict != tc.strict || p.SecurityDefiner != tc.definer || p.Volatility != expr.Volatile || p.Installed.Parallel != 'r' {
			t.Fatal("immutable SQL identity/shared symbol", offset, symbol, name, binding, err, nameErr, bindingErr)
		}
		if p.Owner != installed.Owner || p.Origin.Installation != installed.Installation || p.RoutineKind != catalog.FunctionRoutine ||
			p.Installed != (catalog.InstalledRoutineDeclaration{Parallel: 'r'}) ||
			p.Display != (catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: tc.symbol, Binary: "$libdir/dblink", HasBinary: true}) {
			t.Fatal("invalid installation owner, origin, or declaration presentation", offset)
		}
		if err := (stored.ProcedureProvider{}).Validate(view, p); err != nil {
			t.Fatal("shared provider rejected authentic connection declaration", offset, err)
		}
		state := catalog.CloneState(view.State())
		configured := *p
		configured.SecurityDefiner = !p.SecurityDefiner
		configured.Configuration = catalog.NewRoutineConfiguration([]string{"application_name=connection-environment"})
		configured.Parallel, configured.Cost = 's', 19
		state.SetDescriptor(configured.Address(), &configured)
		if err := (stored.ProcedureProvider{}).Validate(e.Catalog.Read(state), &configured); err != nil {
			t.Fatal("shared provider rejected current connection environment", offset, err)
		}
		if routine.SameRoutineDeclaration(&configured, p) {
			t.Fatal("exact declaration equality relaxed for current attributes")
		}
		if current, err := routine.ValidateStoredRoutineDescriptor(e.Catalog.Read(state), p); err != nil || current != &configured {
			t.Fatal("authentic original carrier did not follow current environment", offset, err)
		}
		if p.SecurityDefiner != tc.definer || p.Configuration != nil || p.Parallel != 0 || p.Cost != 0 {
			t.Fatal("current admission mutated original capture", offset)
		}
		for _, mutate := range []func(*catalog.Procedure){
			func(p *catalog.Procedure) { p.Display.Source = p.Name() + "_spoof" },
			func(p *catalog.Procedure) { p.Origin = nil },
			func(p *catalog.Procedure) { origin := *p.Origin; origin.Declaration = 0; p.Origin = &origin },
			func(p *catalog.Procedure) { p.Result = 2249 },
			func(p *catalog.Procedure) { p.Strict = !p.Strict },
			func(p *catalog.Procedure) { p.Volatility = expr.Immutable },
			func(p *catalog.Procedure) { p.Signature = "16" },
			func(p *catalog.Procedure) { p.Installed.ArgumentNames[0] = "sql" },
			func(p *catalog.Procedure) { p.Installed.Defaults = 1 },
			func(p *catalog.Procedure) { p.Installed.ReturnsSet = true },
			func(p *catalog.Procedure) { p.Installed.Parallel = 's' },
		} {
			state := catalog.CloneState(view.State())
			bad := *p
			mutate(&bad)
			state.SetDescriptor(bad.Address(), &bad)
			if extension.StockDblink.ValidateProcedure(e.Catalog.Read(state), &bad) == nil {
				t.Fatal("forged installed connection declaration accepted", offset)
			}
			if (stored.ProcedureProvider{}).Validate(e.Catalog.Read(state), &bad) == nil {
				t.Fatal("shared provider accepted forged connection declaration", offset)
			}
			if _, err := routine.ValidateStoredRoutineDescriptor(view, &bad); err == nil {
				t.Fatal("current-environment fallback accepted forged original capture", offset)
			}
		}
	}
	for _, slot := range []int{0, 1, 2, 5} {
		state := catalog.CloneState(view.State())
		unsupported := *view.MustProcedure(installed.Members[slot])
		unsupported.SecurityDefiner = true
		unsupported.Configuration = catalog.NewRoutineConfiguration([]string{"application_name=not-a-connection-body"})
		state.SetDescriptor(unsupported.Address(), &unsupported)
		if extension.StockDblink.SupportsConnectionRoutine(&unsupported) || (stored.ProcedureProvider{}).Validate(e.Catalog.Read(state), &unsupported) == nil {
			t.Fatal("non-connection dblink body acquired routine environment", slot)
		}
	}
	b := enginetest.ExpressionBinder(t, context.Background(), e, sqltype.InputEnvironment{}, nil)
	node, err := b.BindFunctionProvider(enginetest.FunctionCall("dblink_connect_u", enginetest.StringLiteral("named"), enginetest.StringLiteral("dbname=not_executed password=not_executed")))
	if err != nil {
		t.Fatal(err)
	}
	n, ok := node.(plan.InstalledDblinkConnectionExpr)
	if !ok || n.Operation != functions.DblinkConnectU || n.Count != 2 || n.Ref.Address != installed.Members[9] || n.CallRoutineReference() != n.Procedure {
		t.Fatalf("authentic connection recipe lost: %T", node)
	}
	if err := stored.ValidateInstalledDblinkConnection(n, view); err != nil {
		t.Fatal(err)
	}
	children := n.Children()
	children[0] = children[1]
	if reflect.DeepEqual(n.Args[0], n.Args[1]) {
		t.Fatal("Children exposed retained operand slots")
	}
	rebuilt, err := n.Rebuild(n.Info, n.Children())
	if err != nil {
		t.Fatal(err)
	}
	copy := rebuilt.(plan.InstalledDblinkConnectionExpr)
	if copy.Procedure != n.Procedure || copy.Ref != n.Ref || copy.Info != n.Info || !reflect.DeepEqual(copy.Args, n.Args) {
		t.Fatal("rebuild changed captured identity")
	}
	for _, mutate := range []func(*plan.InstalledDblinkConnectionExpr){
		func(n *plan.InstalledDblinkConnectionExpr) { n.Count = 3 },
		func(n *plan.InstalledDblinkConnectionExpr) { n.Operation = functions.DblinkConnect },
		func(n *plan.InstalledDblinkConnectionExpr) { n.ExecHasFlag = true },
		func(n *plan.InstalledDblinkConnectionExpr) { n.Ref.Epoch++ },
		func(n *plan.InstalledDblinkConnectionExpr) { n.RoutineReference = nil },
		func(n *plan.InstalledDblinkConnectionExpr) { n.Args[0] = nil },
	} {
		bad := n
		mutate(&bad)
		if stored.ValidateInstalledDblinkConnection(bad, view) == nil {
			t.Fatal("forged connection carrier accepted")
		}
	}

	// These nonnull calls cannot execute successfully without an endpoint.
	// The unknown "false" must select TEXT, but a typed boolean must not.
	selector := enginetest.StringLiteral("no connection")
	command := enginetest.StringLiteral("not executed")
	flag := parser.LiteralExpr{Value: parser.Value{Kind: parser.BooleanValue, Boolean: false}}
	for _, tc := range []struct {
		slot    int
		args    []parser.Expr
		hasFlag bool
	}{
		{22, []parser.Expr{selector, enginetest.StringLiteral("false")}, false},
		{23, []parser.Expr{selector, command, flag}, true},
		{24, []parser.Expr{command}, false},
		{25, []parser.Expr{command, flag}, true},
	} {
		node, err := b.BindFunctionProvider(enginetest.FunctionCall("dblink_exec", tc.args...))
		if err != nil {
			t.Fatalf("binding slot %d: %v", tc.slot, err)
		}
		n, ok := node.(plan.InstalledDblinkConnectionExpr)
		p := view.MustProcedure(installed.Members[tc.slot])
		if !ok || n.Operation != functions.DblinkExec || n.Count != len(tc.args) || n.ExecHasFlag != tc.hasFlag ||
			n.Procedure != p || n.CallRoutineReference() != p || n.Ref.Address != p.Address() ||
			n.Ref.Epoch != view.Epoch() || n.Signature() != string(p.Signature) {
			t.Fatalf("lost selected dblink_exec slot %d: %T", tc.slot, node)
		}
		if n.ResultUsage().Type.ID() != sqltype.Text || n.Properties().Volatility != expr.Volatile || !n.Properties().StageDependent ||
			n.StrictNull() != expr.StrictAfterBare || n.PlanningFold() != expr.FoldNever {
			t.Fatal("invalid dblink_exec planning properties", tc.slot)
		}
		children := n.Children()
		for i, child := range children {
			want := sqltype.Text
			if tc.hasFlag && i == n.Count-1 {
				want = sqltype.Bool
			}
			if child.ResultUsage().Type.ID() != want {
				t.Fatal("incorrect formal argument type", tc.slot, i, child.ResultUsage())
			}
		}
		if err := stored.ValidateInstalledDblinkConnection(n, view); err != nil {
			t.Fatal(err)
		}
		operands := n.ReferenceOperands()
		if operands.Variadic || operands.Count != n.Count || !reflect.DeepEqual(operands.Inline[:operands.Count], children) {
			t.Fatal("reference operands lost selected formals", tc.slot)
		}
		referenced, err := n.Rereference(operands, n.ObjectReference(), nil)
		if err != nil || !reflect.DeepEqual(referenced, n) {
			t.Fatal("reference rebuild lost dblink_exec shape", tc.slot, err)
		}
		stale := n
		if n.Count < len(n.Args) {
			stale.Args[n.Count] = children[0]
		}
		rebuilt, err := stale.Rebuild(n.Info, children)
		if err != nil || !reflect.DeepEqual(rebuilt, n) || !n.SameSourceOccurrence(rebuilt) {
			t.Fatal("expression rebuild lost dblink_exec shape or retained an unused argument", tc.slot, err)
		}
		bad := n
		bad.ExecHasFlag = !bad.ExecHasFlag
		if n.SameSourceOccurrence(bad) || stored.ValidateInstalledDblinkConnection(bad, view) == nil {
			t.Fatal("forged terminal BOOL metadata accepted", tc.slot)
		}
		if tc.hasFlag {
			bad = n
			bad.Args[n.Count-1] = n.Args[0]
			if stored.ValidateInstalledDblinkConnection(bad, view) == nil {
				t.Fatal("TEXT accepted in terminal BOOL slot", tc.slot)
			}
			if _, err := n.Rebuild(n.Info, bad.Children()); err == nil {
				t.Fatal("rebuild accepted TEXT in terminal BOOL slot", tc.slot)
			}
		}
	}
}
