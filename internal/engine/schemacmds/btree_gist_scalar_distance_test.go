package schemacmds_test

import (
	"context"
	"strings"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func TestBtreeGiSTScalarDistanceIdentity(t *testing.T) {
	ctx := context.Background()
	e := engine.New()
	op, done := enginetest.RoleOperation(t, e, "postgres")
	defer done()
	extensionUnitPublish(t, e, op, cubeUnitStage(t, e, op, "btree_gist", ""))
	before := e.CatalogRead()
	ext := before.MustExtension(before.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: "btree_gist"}))
	var procedure *catalog.Procedure
	for p := range catalog.DefinitionProceduresNamedAt(before, nil, ext.TargetNamespace, "int8_dist") {
		if p.Signature == "20,20" {
			procedure = p
		}
	}
	if procedure == nil {
		t.Fatal("missing installed bigint distance declaration")
	}
	typ, _ := before.LookupType(sqltype.Int8)
	a, _ := sqltype.Integer(typ, 9007199254740993)
	b, _ := sqltype.Integer(typ, 9007199254740992)
	args := [2]expr.Expr{
		plan.LiteralExpr{Info: expr.Info{Usage: typ.Usage()}, Value: a},
		plan.LiteralExpr{Info: expr.Info{Usage: typ.Usage()}, Value: b},
	}
	binder := enginetest.ExpressionBinder(t, ctx, e, sqltype.InputEnvironment{}, nil)
	bound, err := binder.BindSelectedOperatorRoutine(procedure, args[:], parser.Position{})
	if err != nil {
		t.Fatal(err)
	}
	call, ok := bound.(plan.InstalledBtreeGiSTExpr)
	if !ok || call.CallRoutineReference() != procedure || call.Ref.Address != procedure.Address() || call.ResultUsage().Type != typ {
		t.Fatalf("invalid scalar routine capture: %T", bound)
	}
	rebuilt, err := expr.Substitute(call, expr.InfoOf(call), call.Children())
	if n, ok := rebuilt.(plan.InstalledBtreeGiSTExpr); err != nil || !ok || n.Ref != call.Ref || n.RoutineReference != procedure {
		t.Fatalf("reconstruction lost declaration: %v, %v", rebuilt, err)
	}
	evaluate := func(view catalog.Read, n plan.InstalledBtreeGiSTExpr) (sqltype.Value, error) {
		return n.Eval(&exec.Context{EvalStatement: exec.EvalStatement{Context: ctx, Catalog: view}})
	}
	assertDistance := func(view catalog.Read, n plan.InstalledBtreeGiSTExpr) {
		t.Helper()
		v, err := evaluate(view, n)
		got, decode := v.Integer()
		if v.Type() != typ || got != 1 || err != nil || decode != nil {
			t.Fatalf("captured bigint result: %d, %v, %v", got, err, decode)
		}
	}
	assertDistance(before, call)

	enginetest.RoleExecute(t, e, op, "ALTER FUNCTION public.int8_dist(bigint,bigint) RENAME TO retained_delta")
	current := e.CatalogRead()
	live := current.MustProcedure(call.Ref.Address)
	if live == procedure || live.Name() != "retained_delta" || procedure.Name() != "int8_dist" {
		t.Fatal("procedure descriptor identity was not retained across relabel")
	}
	assertDistance(current, call)
	renderer := stored.Deparser{Catalog: current}
	text, err := renderer.SQL(ctx, call, stored.DeparseParent{})
	if err != nil || !strings.Contains(text, "retained_delta(") {
		t.Fatalf("deparse did not follow the retained declaration: %q, %v", text, err)
	}
	mapper := stored.ViewQueryRemapper{
		Catalog: current,
		Ref: func(old ids.ObjectRef) ids.ObjectRef {
			return old
		},
		Type: func(typ *sqltype.Descriptor) *sqltype.Descriptor { return typ },
		Procedure: func(original *catalog.Procedure) (*catalog.Procedure, error) {
			if original != procedure {
				t.Fatal("retag did not receive the original authority")
			}
			return live, nil
		},
	}
	query := &plan.ValuesNode{Rows: [][]expr.Expr{{call}}}
	mapped, err := mapper.Query(query)
	if err != nil {
		t.Fatal(err)
	}
	retagged := mapped.(*plan.ValuesNode).Rows[0][0].(plan.InstalledBtreeGiSTExpr)
	if retagged.RoutineReference != live || retagged.Ref != call.Ref || call.RoutineReference != procedure {
		t.Fatal("scalar retag substituted or mutated the wrong capture")
	}
	assertDistance(current, retagged)

	fake := *procedure
	fake.Origin = nil
	for _, corrupt := range []func(*plan.InstalledBtreeGiSTExpr){
		func(n *plan.InstalledBtreeGiSTExpr) { n.RoutineReference = &fake },
		func(n *plan.InstalledBtreeGiSTExpr) { n.Ref.Address.ObjectID++ },
		func(n *plan.InstalledBtreeGiSTExpr) { n.Args[1] = nil },
	} {
		detached := call
		corrupt(&detached)
		if _, err := evaluate(current, detached); err == nil || stored.ValidateInstalledBtreeGiST(detached, current) == nil {
			t.Fatal("detached installed scalar authority was accepted")
		}
	}

	enginetest.RoleExecute(t, e, op, "ALTER FUNCTION public.retained_delta(bigint,bigint) COST 2 PARALLEL RESTRICTED")
	assertDistance(e.CatalogRead(), call)
	enginetest.RoleExecute(t, e, op, "ALTER FUNCTION public.retained_delta(bigint,bigint) SECURITY DEFINER SET application_name TO 'distance-body'")
	configured := e.CatalogRead()
	body := configured.MustProcedure(call.Ref.Address)
	if body.Configuration == nil || !body.SecurityDefiner || body.Cost != 2 || body.Parallel != 'r' {
		t.Fatal("distance routine lost its current execution environment or planner attributes")
	}
	if got, err := routine.ValidateStoredRoutineDescriptor(configured, procedure); err != nil || got != body {
		t.Fatalf("retained declaration did not follow current execution environment: %v, %v", got, err)
	}
	if err := stored.ValidateInstalledBtreeGiST(call, configured); err != nil {
		t.Fatal(err)
	}
}
