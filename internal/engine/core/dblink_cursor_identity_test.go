package core_test

import (
	"context"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func TestDblinkCursorIdentity(t *testing.T) {
	e := engine.New()
	installed := dblinkUnitInstall(t, e)
	view := e.CatalogRead()
	if len(installed.Members) != 40 || len(installed.Installation.Declarations) != 40 {
		t.Fatal("dblink manifest must have 40 members", len(installed.Members))
	}
	if err := extension.StockDblink.ValidateExtension(view, installed); err != nil {
		t.Fatal(err)
	}

	// Verify all 12 cursor slots (28..39) metadata and origin.
	for i, tc := range []struct {
		name, signature string
		result          uint32
		returnsSet      bool
		rows            float32
	}{
		{"dblink_open", "25,25", 25, false, 0},
		{"dblink_open", "25,25,16", 25, false, 0},
		{"dblink_open", "25,25,25", 25, false, 0},
		{"dblink_open", "25,25,25,16", 25, false, 0},
		{"dblink_fetch", "25,23", 2249, true, 1000},
		{"dblink_fetch", "25,23,16", 2249, true, 1000},
		{"dblink_fetch", "25,25,23", 2249, true, 1000},
		{"dblink_fetch", "25,25,23,16", 2249, true, 1000},
		{"dblink_close", "25", 25, false, 0},
		{"dblink_close", "25,16", 25, false, 0},
		{"dblink_close", "25,25", 25, false, 0},
		{"dblink_close", "25,25,16", 25, false, 0},
	} {
		slot := 28 + i
		p := view.MustProcedure(installed.Members[slot])
		symbol, err := extension.ProcedureSymbol(view, p)
		name, nameErr := extension.ProcedureInstallationName(view, p)
		binding, bindingErr := extension.ProcedureBindingName(view, p)
		if err != nil || nameErr != nil || bindingErr != nil ||
			symbol != tc.name || name != tc.name || binding != tc.name ||
			p.Origin.Declaration != slot || string(p.Signature) != tc.signature ||
			uint32(p.Result) != tc.result || !p.Strict || p.SecurityDefiner ||
			p.Volatility != expr.Volatile || p.CostEstimate() != 1 || p.RowEstimate() != tc.rows ||
			p.Installed != (catalog.InstalledRoutineDeclaration{Parallel: 'r', ReturnsSet: tc.returnsSet, Rows: tc.rows}) ||
			p.Display != (catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: tc.name, Binary: "$libdir/dblink", HasBinary: true}) ||
			!extension.StockDblink.SupportsRoutineEnvironment(p) || extension.StockDblink.SupportsConnectionRoutine(p) {
			t.Fatalf("incorrect cursor slot %d: %+v (%v %v %v)", slot, p, err, nameErr, bindingErr)
		}
	}

	// Scalar cursor binding and stale/mismatched carrier rejection.
	binder := enginetest.ExpressionBinder(t, context.Background(), e, sqltype.InputEnvironment{}, nil)
	for _, tc := range []struct {
		fn   string
		args []parser.Expr
		slot int
	}{
		{"dblink_open", []parser.Expr{enginetest.StringLiteral("c"), enginetest.StringLiteral("SELECT 1")}, 28},
		{"dblink_open", []parser.Expr{enginetest.StringLiteral("link"), enginetest.StringLiteral("c"), enginetest.StringLiteral("SELECT 1")}, 30},
		{"dblink_close", []parser.Expr{enginetest.StringLiteral("c")}, 36},
		{"dblink_close", []parser.Expr{enginetest.StringLiteral("link"), enginetest.StringLiteral("c")}, 38},
	} {
		node, err := binder.Bind(enginetest.FunctionCall(tc.fn, tc.args...), analyze.ExpressionPolicy{})
		if err != nil {
			t.Fatal(tc.fn, err)
		}
		n, ok := node.(plan.InstalledDblinkCursorExpr)
		if !ok {
			t.Fatalf("%s bound to %T, want InstalledDblinkCursorExpr", tc.fn, node)
		}
		p := view.MustProcedure(installed.Members[tc.slot])
		if n.Procedure != p || n.Ref.Address != p.Address() {
			t.Fatalf("%s bound to wrong procedure %v want %v", tc.fn, n.Procedure, p)
		}
		if err := stored.ValidateInstalledDblinkCursor(n, view); err != nil {
			t.Fatal(tc.fn, err)
		}
		badEpoch := n
		badEpoch.Ref.Epoch = ids.CatalogEpoch(9999)
		if stored.ValidateInstalledDblinkCursor(badEpoch, view) == nil {
			t.Fatalf("%s accepted stale epoch", tc.fn)
		}
		badProc := n
		badProc.Procedure = view.MustProcedure(installed.Members[39])
		if badProc.Procedure != n.Procedure && stored.ValidateInstalledDblinkCursor(badProc, view) == nil {
			t.Fatalf("%s accepted mismatched procedure", tc.fn)
		}
	}

	// SRF dblink_fetch binding, record shape validation and stale/bad carrier rejection.
	fromBinder := enginetest.ExpressionBinder(t, context.Background(), e, sqltype.InputEnvironment{}, nil)
	fromBinder.Clause.AggregateClause = "FROM"
	fetchRaw := enginetest.FunctionCall("dblink_fetch",
		enginetest.StringLiteral("c"), parser.LiteralExpr{Value: parser.Value{Kind: parser.IntegerValue, Integer: 1}})
	fetchNode, err := fromBinder.BindFunctionSource(fetchRaw)
	if err != nil {
		t.Fatal("bind dblink_fetch", err)
	}
	fn, ok := fetchNode.(plan.InstalledDblinkFetchExpr)
	if !ok {
		t.Fatalf("dblink_fetch bound to %T, want InstalledDblinkFetchExpr", fetchNode)
	}
	if err := stored.ValidateInstalledDblinkFetch(fn, view); err != nil {
		t.Fatal("deferred dblink_fetch validation", err)
	}
	int4, _ := view.LookupType(sqltype.Int4)
	shape, err := sqltype.RecordShape([]sqltype.CompositeMember{{Attribute: 1, Name: "i", Usage: int4.Usage()}})
	if err != nil {
		t.Fatal(err)
	}
	completed := fn
	completed.Usage = shape.Usage()
	if err := stored.ValidateInstalledDblinkFetch(completed, view); err != nil {
		t.Fatal("completed dblink_fetch validation", err)
	}
	badFetchEpoch := completed
	badFetchEpoch.Ref.Epoch = ids.CatalogEpoch(9999)
	if stored.ValidateInstalledDblinkFetch(badFetchEpoch, view) == nil {
		t.Fatal("dblink_fetch accepted stale epoch")
	}
	badFetchShape := completed
	badFetchShape.Usage = int4.Usage()
	if stored.ValidateInstalledDblinkFetch(badFetchShape, view) == nil {
		t.Fatal("dblink_fetch accepted non-record result usage")
	}
}
