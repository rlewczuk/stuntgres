package analyze

import (
	"fmt"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/plan"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"

	"stuntgres/internal/sqlstate"
)

// resolveIntaggAggregate analyzes an int_array_aggregate call's operands, its
// FILTER and its installed routine, and records the routine's identity.
func (b *Binder) resolveIntaggAggregate(raw parser.AggregateExpr, call parser.FunctionExpr) (expr.Expr, *catalog.Procedure, ids.ObjectRef, expr.Expr, error) {
	operands, err := functions.AnalyzeIntaggArguments(b, call)
	if err != nil {
		return nil, nil, ids.ObjectRef{}, nil, err
	}
	filter, err := b.BindAggregateFilter(raw)
	if err != nil {
		return nil, nil, ids.ObjectRef{}, nil, err
	}
	arg, routine, err := functions.ResolveIntagg(b, call, operands)
	if err != nil {
		return nil, nil, ids.ObjectRef{}, nil, err
	}
	installed, ok := routine.(installedExtensionRoutine)
	if !ok {
		return nil, nil, ids.ObjectRef{}, nil, fmt.Errorf("stuntgres: invalid installed intagg routine")
	}
	proc, ref, err := installed.intaggIdentity()
	if err != nil {
		return nil, nil, ids.ObjectRef{}, nil, err
	}
	return arg, proc, ref, filter, nil
}

func (b *Binder) bindIntaggAggregate(raw parser.AggregateExpr, name parser.ObjectName) (expr.Expr, error) {
	callRaw := parser.FunctionExpr{Name: name, Args: raw.Args, Star: raw.Star, Variadic: raw.Variadic, Pos: raw.Pos}
	arg, proc, ref, filter, err := b.resolveIntaggAggregate(raw, callRaw)
	if err != nil {
		return nil, err
	}
	array, ok := b.definitionArray(b.Type(sqltype.Int4))
	if !ok {
		return nil, fmt.Errorf("stuntgres: missing integer array descriptor")
	}
	properties := arg.Properties()
	properties.StageDependent = true
	info := b.Info(array.Usage(), raw.Pos, properties)
	auth, err := b.BindingAuthorization()
	if err != nil {
		return nil, err
	}
	view := auth.ReadCatalog()
	if proc.Aggregate == nil {
		return nil, fmt.Errorf("stuntgres: missing intagg owning definition")
	}
	var supports [2]expr.RoutineReference
	for i, identity := range proc.Aggregate.Helpers {
		helper, exists := view.Procedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: identity.ID})
		if !exists {
			return nil, fmt.Errorf("stuntgres: missing genuine intagg support declaration")
		}
		if err = extension.StockIntagg.ValidateProcedure(view, helper); err != nil {
			return nil, err
		}
		supports[i] = helper
		b.captureDependency(b.Host.CatalogOwner().Domain.Ref(view.Epoch(), helper.Address()), helper.Revision(), catalog.AggregateSupportDependency)
	}
	provider, err := functions.NewIntaggArrayAggregateProvider(arg.ResultUsage().Type, array.Usage(), b.Type(sqltype.ID(2281)), proc, supports)
	if err != nil {
		return nil, err
	}
	call := plan.AggregateCall{
		Provider:     provider,
		Arguments:    []expr.Expr{arg},
		Operation:    functions.AggregateArrayScalar,
		IncludeNulls: true,
		Procedure:    proc,
		Ref:          ref,
		Routine:      ref,
	}
	return b.finishAggregate(raw, call, filter, info)
}

// intaggIdentity records the installed intagg routine as a dependency, as
// the engine binder always appended it, and returns its reference.
func (r installedExtensionRoutine) intaggIdentity() (*catalog.Procedure, ids.ObjectRef, error) {
	p := r.procedure
	if extension.IntaggProviderOf(p) != extension.StockIntagg {
		return nil, ids.ObjectRef{}, fmt.Errorf("stuntgres: invalid installed intagg routine")
	}
	ref := r.binder.Host.CatalogOwner().Domain.Ref(r.catalog.Epoch(), p.Address())
	r.binder.dependency(ref, p.Revision())
	return p, ref, nil
}

// attachIntaggEnumeration admits int_array_enum where a set-returning call
// may appear and lifts it as the engine's set-returning unnest node.
func (r installedExtensionRoutine) attachIntaggEnumeration(call functions.IntaggEnumeration) (expr.Expr, error) {
	b := r.binder
	if b.Params.ExecuteParameters {
		return nil, expr.ErrorAt("0A000", "set-returning functions are not allowed in EXECUTE parameters", call.Pos)
	}
	if b.Consumer.PolicyConsumer && b.Query.Frame == 0 {
		return nil, sqlstate.New("0A000", "set-returning functions are not allowed in policy expressions")
	}
	if err := b.AdmitSetReturning(call.Pos); err != nil {
		return nil, err
	}
	proc, ref, err := r.intaggIdentity()
	if err != nil {
		return nil, err
	}
	call.RoutineReference = proc
	return plan.UnnestExpr{Info: call.Info, Args: []expr.Expr{call.Arg}, Procedure: proc, Ref: ref}, nil
}
