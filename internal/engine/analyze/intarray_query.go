package analyze

import (
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func (b *Binder) bindSelectedIntarrayQuery(
	raw parser.FunctionExpr,
	selected sqlCallableSelection,
	operation sqltype.IntarrayQueryOperation,
) (expr.Expr, error) {
	if err := functions.ValidateCallSyntax(b, raw); err != nil {
		return nil, err
	}
	if len(raw.Args) != 2 || len(raw.ArgNames) != 0 || raw.Variadic {
		return nil, b.functionSignatureError(raw)
	}
	procedure := selected.Procedure
	result, ok := b.authorityType(selected.auth, sqltype.ID(procedure.Result))
	if !ok {
		return nil, fmt.Errorf("stuntgres: missing intarray query result type")
	}
	namespace, ok := b.authorityNamespace(selected.auth, procedure.Namespace())
	if !ok {
		return nil, fmt.Errorf("stuntgres: missing intarray query namespace")
	}
	var args [2]expr.Expr
	var formals [2]*sqltype.Descriptor
	properties := expr.Properties{Volatility: expr.Immutable}
	for i := range args {
		arg := selected.args[i]
		if arg == nil {
			operand, err := b.comparisonOperand(raw.Args[i])
			if err != nil {
				return nil, err
			}
			arg, err = b.CoerceConditional(operand, selected.Inputs[i], "function")
			if err != nil {
				return nil, err
			}
		}
		args[i], formals[i] = arg, selected.Inputs[i].Type
		properties = expr.MergeProperties(properties, arg.Properties())
	}
	info := b.Info(result.Usage(), raw.Pos, properties)
	info.RoutineReference = procedure
	view := selected.auth.ReadCatalog()
	ref := view.CatalogOwner().Domain.Ref(view.Epoch(), procedure.Address())
	node := functions.IntarrayQuery{
		Info:      info,
		Args:      args,
		Formals:   formals,
		Operation: operation,
		Ref:       ref,
		Member:    uint8(extension.IntarrayQueryProcedureStart + int(operation)),
		Namespace: namespace.Name(),
		Name:      procedure.Name(),
	}
	if err := node.Validate(); err != nil {
		return nil, err
	}
	b.dependency(ref, procedure.Revision())
	return node, nil
}
