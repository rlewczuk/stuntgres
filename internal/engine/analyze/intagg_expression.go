package analyze

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

type intaggAggregateBinding struct {
	argument  expr.Expr
	procedure *catalog.Procedure
	ref       ids.ObjectRef
	usage     sqltype.Usage
}

// resolveIntaggAggregate analyzes the operands, FILTER and installed identity;
// it does not build a provider or register an aggregate.
func (b *Binder) resolveIntaggAggregate(raw parser.AggregateExpr, name parser.ObjectName) (intaggAggregateBinding, expr.Expr, error) {
	call := parser.FunctionExpr{Name: name, Args: raw.Args, Star: raw.Star, Variadic: raw.Variadic, Pos: raw.Pos}
	operands, err := functions.AnalyzeIntaggArguments(b, call)
	if err != nil {
		return intaggAggregateBinding{}, nil, err
	}
	filter, err := b.BindAggregateFilter(raw)
	if err != nil {
		return intaggAggregateBinding{}, nil, err
	}
	arg, routine, err := functions.ResolveIntagg(b, call, operands)
	if err != nil {
		return intaggAggregateBinding{}, nil, err
	}
	installed, ok := routine.(installedExtensionRoutine)
	if !ok {
		return intaggAggregateBinding{}, nil, fmt.Errorf("stuntgres: invalid installed intagg routine")
	}
	proc, ref, err := installed.intaggIdentity()
	if err != nil {
		return intaggAggregateBinding{}, nil, err
	}
	array, ok := b.definitionArray(b.Type(sqltype.Int4))
	if !ok {
		return intaggAggregateBinding{}, nil, fmt.Errorf("stuntgres: missing integer array descriptor")
	}
	return intaggAggregateBinding{argument: arg, procedure: proc, ref: ref, usage: array.Usage()}, filter, nil
}

func (b *Binder) bindIntaggAggregate(raw parser.AggregateExpr, name parser.ObjectName) (expr.Expr, error) {
	signature, filter, err := b.resolveIntaggAggregate(raw, name)
	if err != nil {
		return nil, err
	}
	call, info, err := b.buildIntaggAggregate(raw, signature)
	if err != nil {
		return nil, err
	}
	return b.finishAggregate(raw, call, filter, info)
}

func (b *Binder) buildIntaggAggregate(raw parser.AggregateExpr, signature intaggAggregateBinding) (plan.AggregateCall, expr.Info, error) {
	arg, proc, ref := signature.argument, signature.procedure, signature.ref
	properties := arg.Properties()
	properties.StageDependent = true
	info := b.Info(signature.usage, raw.Pos, properties)
	auth, err := b.BindingAuthorization()
	if err != nil {
		return plan.AggregateCall{}, expr.Info{}, err
	}
	view := auth.ReadCatalog()
	if proc.Aggregate == nil {
		return plan.AggregateCall{}, expr.Info{}, fmt.Errorf("stuntgres: missing intagg owning definition")
	}
	var supports [2]expr.RoutineReference
	for i, identity := range proc.Aggregate.Helpers {
		helper, exists := view.Procedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: identity.ID})
		if !exists {
			return plan.AggregateCall{}, expr.Info{}, fmt.Errorf("stuntgres: missing genuine intagg support declaration")
		}
		if err = extension.StockIntagg.ValidateProcedure(view, helper); err != nil {
			return plan.AggregateCall{}, expr.Info{}, err
		}
		supports[i] = helper
		b.captureDependency(b.Host.CatalogOwner().Domain.Ref(view.Epoch(), helper.Address()), helper.Revision(), catalog.AggregateSupportDependency)
	}
	provider, err := functions.NewIntaggArrayAggregateProvider(arg.ResultUsage().Type, signature.usage, b.Type(sqltype.Internal), proc, supports)
	if err != nil {
		return plan.AggregateCall{}, expr.Info{}, err
	}
	return plan.AggregateCall{
		Provider:     provider,
		Arguments:    []expr.Expr{arg},
		Operation:    functions.AggregateArrayScalar,
		IncludeNulls: true,
		Procedure:    proc,
		Ref:          ref,
		Routine:      ref,
	}, info, nil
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
