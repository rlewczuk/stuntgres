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
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/sqltype"
)

func TestDblinkErrorIdentity(t *testing.T) {
	e := engine.New()
	installed := dblinkUnitInstall(t, e)
	view := e.CatalogRead()
	if len(installed.Members) != 41 || len(installed.Installation.Declarations) != 41 {
		t.Fatal("dblink manifest must have 41 members", len(installed.Members))
	}
	if err := extension.StockDblink.ValidateExtension(view, installed); err != nil {
		t.Fatal(err)
	}

	const slot = 40
	p := view.MustProcedure(installed.Members[slot])
	symbol, err := extension.ProcedureSymbol(view, p)
	name, nameErr := extension.ProcedureInstallationName(view, p)
	binding, bindingErr := extension.ProcedureBindingName(view, p)
	if err != nil || nameErr != nil || bindingErr != nil ||
		symbol != "dblink_error_message" || name != "dblink_error_message" || binding != "dblink_error_message" ||
		p.Origin.Declaration != slot || string(p.Signature) != "25" ||
		uint32(p.Result) != 25 || !p.Strict || p.SecurityDefiner ||
		p.Volatility != expr.Volatile || p.CostEstimate() != 1 || p.RowEstimate() != 0 ||
		p.Installed != (catalog.InstalledRoutineDeclaration{Parallel: 'r'}) ||
		p.Display != (catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: "dblink_error_message", Binary: "$libdir/dblink", HasBinary: true}) ||
		!extension.StockDblink.SupportsRoutineEnvironment(p) || extension.StockDblink.SupportsConnectionRoutine(p) {
		t.Fatalf("incorrect dblink_error_message slot %d: %+v (%v %v %v)", slot, p, err, nameErr, bindingErr)
	}

	binder := enginetest.ExpressionBinder(t, context.Background(), e, sqltype.InputEnvironment{}, nil)
	node, err := binder.BindFunctionProvider(enginetest.FunctionCall("dblink_error_message", enginetest.StringLiteral("c")))
	if err != nil {
		t.Fatal("bind dblink_error_message:", err)
	}
	n, ok := node.(plan.InstalledDblinkAsyncExpr)
	if !ok {
		t.Fatalf("dblink_error_message bound to %T, want InstalledDblinkAsyncExpr", node)
	}
	if n.Procedure != p || n.RoutineReference != p || n.Operation != functions.DblinkErrorMessage ||
		n.Operation.Name() != "dblink_error_message" || n.ResultOID() != 25 || n.Signature() != "25" {
		t.Fatalf("dblink_error_message lost identity: %+v", n)
	}
	if err := stored.ValidateInstalledDblinkAsync(n, view); err != nil {
		t.Fatal("validate dblink_error_message:", err)
	}
	rebuilt, err := n.Rebuild(n.Info, n.Children())
	if err != nil || !reflect.DeepEqual(n, rebuilt) || !n.SameSourceOccurrence(rebuilt) {
		t.Fatalf("dblink_error_message rebuild failed: %v", err)
	}

	for label, mutate := range map[string]func(*plan.InstalledDblinkAsyncExpr){
		"epoch": func(bad *plan.InstalledDblinkAsyncExpr) { bad.Ref.Epoch++ },
		"count": func(bad *plan.InstalledDblinkAsyncExpr) { bad.Count = 2 },
		"op":    func(bad *plan.InstalledDblinkAsyncExpr) { bad.Operation = functions.DblinkCancelQuery },
		"ref":   func(bad *plan.InstalledDblinkAsyncExpr) { bad.RoutineReference = nil },
		"slot": func(bad *plan.InstalledDblinkAsyncExpr) {
			cp := *bad.Procedure
			origin := *cp.Origin
			origin.Declaration--
			cp.Origin = &origin
			bad.Procedure, bad.RoutineReference = &cp, &cp
		},
		"symbol": func(bad *plan.InstalledDblinkAsyncExpr) {
			cp := *bad.Procedure
			cp.Display.Source = "dblink_cancel_query"
			bad.Procedure, bad.RoutineReference = &cp, &cp
		},
	} {
		bad := n
		mutate(&bad)
		if stored.ValidateInstalledDblinkAsync(bad, view) == nil {
			t.Fatalf("forged dblink_error_message carrier accepted: %s", label)
		}
	}
}
