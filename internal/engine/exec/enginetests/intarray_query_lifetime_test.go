package enginetests_test

import (
	"errors"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

type intarrayQueryAdmissionHost struct {
	exec.Host
	access       exec.RoutineAccess
	dependencies []catalog.ExpressionDependency
}

func (h intarrayQueryAdmissionHost) RoutineAdmission() (exec.RoutineAccess, []catalog.ExpressionDependency, error) {
	return h.access, h.dependencies, nil
}

func TestIntarrayQueryLifetime(t *testing.T) {
	e := engine.New()
	owner, done := enginetest.RoleOperation(t, e, "postgres")
	defer done()
	enginetest.RoleExecute(t, e, owner, "CREATE EXTENSION intarray")
	enginetest.RoleExecute(t, e, owner, "CREATE ROLE iq_denied LOGIN")
	enginetest.RoleExecute(t, e, owner, "REVOKE EXECUTE ON FUNCTION rboolop(query_int,integer[]) FROM PUBLIC")
	denied, deniedDone := enginetest.RoleOperation(t, e, "iq_denied")
	defer deniedDone()
	view := e.CatalogRead()
	installation := view.MustExtension(view.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: "intarray"})).Installation
	proc := view.MustProcedure(installation.Members[extension.IntarrayQueryProcedureStart+int(sqltype.IntarrayQueryReverse)])

	b := core.NewExpressionBinder(t.Context(), e, sqltype.InputEnvironment{}, owner, nil)
	nullQuery := parser.CastExpr{Child: parser.LiteralExpr{Value: parser.Value{Kind: parser.NullValue}}, TypeName: parser.TypeName{Name: "query_int"}, Syntax: parser.PostfixCast}
	e.Mu.Lock()
	ownerAuth, err := e.AuthorizationLocked(owner)
	if err != nil {
		e.Mu.Unlock()
		t.Fatal(err)
	}
	deniedAuth, err := e.AuthorizationLocked(denied)
	if err != nil {
		e.Mu.Unlock()
		t.Fatal(err)
	}
	b.Query.Auth, b.Params.NoParameters = &ownerAuth, true
	bound, err := b.BindFunctionProvider(enginetest.FunctionCall("rboolop", nullQuery, intarrayOwnershipCast("{22,NULL}")))
	e.Mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	call, ok := bound.(functions.IntarrayQuery)
	if !ok || call.RoutineReference != proc || call.Operation != sqltype.IntarrayQueryReverse {
		t.Fatalf("binder did not capture the live reverse routine: %T", bound)
	}
	var dep catalog.ExpressionDependency
	for _, d := range b.Dependencies {
		if d.Ref == call.Ref && d.Revision == proc.Revision() && d.Purpose == catalog.DefinitionDependency {
			dep = d
			break
		}
	}
	if dep.Ref == (ids.ObjectRef{}) {
		t.Fatal("real binding lacks its precise declaration lifetime")
	}

	scope, err := e.StartStatement(owner)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Finish(nil)
	program := exec.RoutineProgram{}
	host := intarrayQueryAdmissionHost{Host: scope.WriteHost(), access: deniedAuth.AdmissionAccess(), dependencies: b.Dependencies}
	base := exec.Context{EvalStatement: exec.EvalStatement{Context: t.Context(), Catalog: view, Host: host}, EvalAdmission: exec.EvalAdmission{RoutineProgram: &program}}
	checked := base
	checked.RoutineChecks, checked.RoutineRecipe = b.Dependencies, true
	referenced := base
	referenced.RoutineReferences = []ids.ObjectRef{call.Ref}
	for _, tc := range []struct {
		name string
		ctx  exec.Context
	}{{"direct", base}, {"checks", checked}, {"references", referenced}} {
		t.Run(tc.name, func(t *testing.T) {
			if err := exec.AdmitRoutineCall(&tc.ctx, call, true, false); err != nil {
				t.Fatal("strict NULL unexpectedly demanded EXECUTE", err)
			}
			value, err := call.Eval(&tc.ctx)
			if err != nil || !value.IsNull() || value.Type() != call.Usage.Type || len(program.Calls) != 0 {
				t.Fatal("strict NULL invoked the routine or validated the NULL array element", value, err)
			}
		})
	}

	foreignEngine := engine.New()
	foreignSession := enginetest.StartSession(t, foreignEngine, nil)
	enginetest.SessionSQL(t, foreignSession, "CREATE EXTENSION intarray")
	foreignView := foreignEngine.CatalogRead()
	foreignProcedure := foreignView.MustProcedure(proc.Address())
	foreignCall := call
	foreignCall.RoutineReference = foreignProcedure
	if err := exec.AdmitRoutineCall(&checked, foreignCall, true, false); err == nil || len(program.Calls) != 0 {
		t.Fatal("local checks laundered a foreign same-OID routine capture", err)
	}
	foreignRef := foreignView.CatalogOwner().Domain.Ref(call.Ref.Epoch, call.Ref.Address)
	wrongDomain, wrongRevision := dep, dep
	wrongDomain.Ref = foreignRef
	wrongRevision.Revision++
	staleRef := call.Ref
	staleRef.Epoch++
	for _, tc := range []struct {
		name   string
		checks []catalog.ExpressionDependency
		refs   []ids.ObjectRef
		recipe bool
	}{
		{"empty_checks_before_valid_ref", []catalog.ExpressionDependency{}, []ids.ObjectRef{call.Ref}, true},
		{"foreign_check", []catalog.ExpressionDependency{wrongDomain}, nil, true},
		{"wrong_revision", []catalog.ExpressionDependency{wrongRevision}, nil, true},
		{"foreign_ref", nil, []ids.ObjectRef{foreignRef}, false},
		{"stale_ref", nil, []ids.ObjectRef{staleRef}, false},
		{"missing_recipe", nil, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := base
			ctx.RoutineChecks, ctx.RoutineReferences, ctx.RoutineRecipe = tc.checks, tc.refs, tc.recipe
			if err := exec.AdmitRoutineCall(&ctx, call, true, false); err == nil || len(program.Calls) != 0 {
				t.Fatal("strict NULL admitted or consumed a call without its original lifetime", err)
			}
		})
	}

	state := catalog.CloneState(view.State())
	advanced := *proc
	advanced.ObjectRevision++
	state.SetDescriptor(proc.Address(), &advanced)
	advancedCtx := base
	host.access.Recapture(e.Catalog.Read(state))
	advancedCtx.Host, advancedCtx.Catalog = host, host.access.Catalog
	if _, err := host.access.Object(call.Ref); err != nil {
		t.Fatal("revision negative did not retain a live procedure address", err)
	}
	var conflict catalog.Conflict
	if err := exec.AdmitRoutineCall(&advancedCtx, call, true, false); !errors.As(err, &conflict) {
		t.Fatal("strict NULL accepted a stale direct binding", err)
	}
	advancedCtx.RoutineChecks, advancedCtx.RoutineRecipe = b.Dependencies, true
	if err := exec.AdmitRoutineCall(&advancedCtx, call, true, false); err != nil {
		t.Fatal("stored lifetime did not follow an unchanged declaration", err)
	}
	retired := catalog.CloneState(state)
	retired.RemoveDescriptor(proc.Address())
	host.access.Recapture(e.Catalog.Read(retired))
	advancedCtx.Host, advancedCtx.Catalog = host, host.access.Catalog
	if err := exec.AdmitRoutineCall(&advancedCtx, call, true, false); err == nil || len(program.Calls) != 0 {
		t.Fatal("strict NULL accepted a retired definition", err)
	}

	// Keep the selected identity, changing only invocation demand. This role
	// really lacks EXECUTE, rather than taking a shortcut through a fake host.
	nonnull := call
	for i, text := range []string{"22", "{22}"} {
		formal := call.Formals[i]
		value, err := formal.Input(t.Context(), text, -1)
		if err != nil {
			t.Fatal(err)
		}
		nonnull.Args[i] = plan.LiteralExpr{Info: expr.Info{Usage: formal.Usage()}, Value: value}
	}
	var diagnostic *sqlstate.Error
	if err := exec.AdmitRoutineCall(&checked, nonnull, true, false); !errors.As(err, &diagnostic) || diagnostic.Code != "42501" || len(program.Calls) != 0 {
		t.Fatal("nonnull call did not demand EXECUTE from the current role", err)
	}
}
