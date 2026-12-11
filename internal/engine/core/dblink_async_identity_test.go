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
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func TestDblinkAsyncIdentity(t *testing.T) {
	e := engine.New()
	installed := dblinkUnitInstall(t, e)
	enginetest.Run(t, e, "CREATE TYPE da_identity_payload AS (label varchar(7))")
	view := e.CatalogRead()
	if len(installed.Members) != 26 || len(installed.Installation.Declarations) != 26 {
		t.Fatal("dblink manifest must have 26 members", len(installed.Members))
	}
	if err := extension.StockDblink.ValidateExtension(view, installed); err != nil {
		t.Fatal(err)
	}

	// Verify all 5 async slots (17..21) metadata and origin.
	for i, tc := range []struct {
		name, symbol, signature string
		result                  uint32
		returnsSet              bool
		rows                    float32
	}{
		{"dblink_send_query", "dblink_send_query", "25,25", 23, false, 0},
		{"dblink_is_busy", "dblink_is_busy", "25", 23, false, 0},
		{"dblink_get_result", "dblink_get_result", "25", 2249, true, 1000},
		{"dblink_get_result", "dblink_get_result", "25,16", 2249, true, 1000},
		{"dblink_cancel_query", "dblink_cancel_query", "25", 25, false, 0},
	} {
		slot := 17 + i
		p := view.MustProcedure(installed.Members[slot])
		symbol, err := extension.ProcedureSymbol(view, p)
		name, nameErr := extension.ProcedureInstallationName(view, p)
		binding, bindingErr := extension.ProcedureBindingName(view, p)
		if err != nil || nameErr != nil || bindingErr != nil ||
			symbol != tc.symbol || name != tc.name || binding != tc.name ||
			p.Origin.Declaration != slot || string(p.Signature) != tc.signature ||
			uint32(p.Result) != tc.result || !p.Strict || p.SecurityDefiner ||
			p.Volatility != expr.Volatile || p.CostEstimate() != 1 || p.RowEstimate() != tc.rows ||
			p.Installed != (catalog.InstalledRoutineDeclaration{Parallel: 'r', ReturnsSet: tc.returnsSet, Rows: tc.rows}) ||
			p.Display != (catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: tc.symbol, Binary: "$libdir/dblink", HasBinary: true}) ||
			!extension.StockDblink.SupportsRoutineEnvironment(p) || extension.StockDblink.SupportsConnectionRoutine(p) {
			t.Fatalf("incorrect async slot %d: %+v (%v %v %v)", slot, p, err, nameErr, bindingErr)
		}
	}

	// Scalar async binding & validation (dblink_send_query, dblink_is_busy, dblink_cancel_query).
	scalarBinder := enginetest.ExpressionBinder(t, context.Background(), e, sqltype.InputEnvironment{}, nil)
	for _, tc := range []struct {
		op   string
		args []parser.Expr
		slot int
	}{
		{"dblink_send_query", []parser.Expr{enginetest.StringLiteral("c"), enginetest.StringLiteral("SELECT 1")}, 17},
		{"dblink_is_busy", []parser.Expr{enginetest.StringLiteral("c")}, 18},
		{"dblink_cancel_query", []parser.Expr{enginetest.StringLiteral("c")}, 21},
	} {
		node, err := scalarBinder.BindFunctionProvider(enginetest.FunctionCall(tc.op, tc.args...))
		if err != nil {
			t.Fatal(tc.op, err)
		}
		n, ok := node.(plan.InstalledDblinkAsyncExpr)
		if !ok {
			t.Fatalf("%s bound to %T, want InstalledDblinkAsyncExpr", tc.op, node)
		}
		p := view.MustProcedure(installed.Members[tc.slot])
		if n.Procedure != p || n.RoutineReference != p || n.Operation.Name() != tc.op {
			t.Fatalf("%s lost identity", tc.op)
		}
		if err := stored.ValidateInstalledDblinkAsync(n, view); err != nil {
			t.Fatal(tc.op, err)
		}
		rebuilt, err := n.Rebuild(n.Info, n.Children())
		if err != nil || !reflect.DeepEqual(n, rebuilt) || !n.SameSourceOccurrence(rebuilt) {
			t.Fatalf("%s rebuild failed: %v", tc.op, err)
		}
		for label, mutate := range map[string]func(*plan.InstalledDblinkAsyncExpr){
			"epoch": func(bad *plan.InstalledDblinkAsyncExpr) { bad.Ref.Epoch++ },
			"count": func(bad *plan.InstalledDblinkAsyncExpr) { bad.Count = 3 },
			"op": func(bad *plan.InstalledDblinkAsyncExpr) {
				if bad.Operation == functions.DblinkSendQuery {
					bad.Operation = functions.DblinkIsBusy
				} else {
					bad.Operation = functions.DblinkSendQuery
				}
			},
			"ref": func(bad *plan.InstalledDblinkAsyncExpr) { bad.RoutineReference = nil },
		} {
			bad := n
			mutate(&bad)
			if stored.ValidateInstalledDblinkAsync(bad, view) == nil {
				t.Fatalf("forged scalar async carrier accepted: %s/%s", tc.op, label)
			}
		}
	}

	// Set-returning dblink_get_result binding, deferred record, forged rejection & remap.
	for i, tc := range []struct{ args, signature string }{
		{"'named'", "25"},
		{"'named',false", "25,16"},
	} {
		_, n := bindDblinkGetResultIdentity(t, e, tc.args)
		p := view.MustProcedure(installed.Members[19+i])
		if n.Procedure != p || n.RoutineReference != p || n.Ref != view.CatalogOwner().Domain.Ref(view.Epoch(), p.Address()) || n.Signature() != tc.signature {
			t.Fatalf("dblink_get_result(%s) lost identity", tc.args)
		}
		if err := stored.ValidateInstalledDblinkGetResult(n, view); err != nil {
			t.Fatal(err)
		}
	}

	b := enginetest.ExpressionBinder(t, context.Background(), e, sqltype.InputEnvironment{}, nil)
	b.Clause.AggregateClause = "FROM"
	raw := enginetest.FunctionCall("dblink_get_result", enginetest.StringLiteral("named"))
	unresolved, err := b.BindFunctionSource(raw)
	if err != nil {
		t.Fatal(err)
	}
	deferred := unresolved.(plan.InstalledDblinkGetResultExpr)
	if !deferred.Usage.Type.IsDeferredRecord() ||
		extension.ValidateDblinkGetResultCall(view, deferred.Procedure, deferred.DblinkGetResult) != nil ||
		stored.ValidateInstalledDblinkGetResult(deferred, view) != nil {
		t.Fatal("undeclared dblink_get_result record rejected")
	}
	if _, err := b.CompleteFunctionDefinitions(raw, deferred, nil); err == nil {
		t.Fatal("FROM accepted an undeclared dblink_get_result")
	}

	source, n := bindDblinkGetResultIdentity(t, e, "'named',false")
	target := engine.New()
	enginetest.Run(t, target, "CREATE SCHEMA da_identity_padding")
	dblinkUnitInstall(t, target)
	enginetest.Run(t, target, "CREATE TYPE da_identity_payload AS (label varchar(7))")
	_, want := bindDblinkGetResultIdentity(t, target, "'named',false")

	for label, mutate := range map[string]func(*plan.InstalledDblinkGetResultExpr){
		"epoch": func(bad *plan.InstalledDblinkGetResultExpr) { bad.Ref.Epoch++ },
		"slot": func(bad *plan.InstalledDblinkGetResultExpr) {
			p := *bad.Procedure
			origin := *p.Origin
			origin.Declaration--
			p.Origin = &origin
			bad.Procedure, bad.RoutineReference = &p, &p
		},
		"symbol": func(bad *plan.InstalledDblinkGetResultExpr) {
			p := *bad.Procedure
			p.Display.Source = "dblink_record"
			bad.Procedure, bad.RoutineReference = &p, &p
		},
		"shape": func(bad *plan.InstalledDblinkGetResultExpr) { bad.Usage = want.Usage },
	} {
		bad := n
		mutate(&bad)
		if stored.ValidateInstalledDblinkGetResult(bad, view) == nil {
			t.Fatalf("forged dblink_get_result carrier accepted: %s", label)
		}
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
	got := mapped.(*plan.FunctionFromNode).Calls[0].(plan.InstalledDblinkGetResultExpr)
	if got.Ref != want.Ref || got.Procedure != want.Procedure || got.RoutineReference != want.Procedure || !sqltype.SameRecordUsage(got.Usage, want.Usage) {
		t.Fatalf("remap lost reference or shape: got=%+v want=%+v", got.Ref, want.Ref)
	}
}

func bindDblinkGetResultIdentity(t *testing.T, e *core.Engine, args string) (*plan.FunctionFromNode, plan.InstalledDblinkGetResultExpr) {
	t.Helper()
	op, done := enginetest.RoleOperation(t, e, "postgres")
	defer done()
	q := enginetest.BindSelect(t, e, op, "SELECT * FROM dblink_get_result("+args+") AS r(v varchar(3), item da_identity_payload)")
	source := analyze.ViewFromRoot(q.Root).(*plan.FunctionFromNode)
	return source, source.Calls[0].(plan.InstalledDblinkGetResultExpr)
}
