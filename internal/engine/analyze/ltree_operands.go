package analyze

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// bindLtreeOperands binds the selected ltree call's operands into caller-owned
// slots. The caller has already validated the procedure, call syntax and arity,
// and passes args/formals cut to count. Properties start at Immutable and merge
// every operand in selected input order; member checks, diagnostics, dependency
// registration and node construction stay with each caller.
func (b *Binder) bindLtreeOperands(
	selected sqlCallableSelection,
	raw parser.FunctionExpr,
	count int,
	args []expr.Expr,
	formals []*sqltype.Descriptor,
) (expr.Properties, error) {
	properties := expr.Properties{Volatility: expr.Immutable}
	for i := range count {
		arg := selected.args[i]
		if arg == nil {
			operand, err := b.comparisonOperand(raw.Args[i])
			if err != nil {
				return expr.Properties{}, err
			}
			arg, err = b.CoerceConditional(operand, selected.Inputs[i], "function")
			if err != nil {
				return expr.Properties{}, err
			}
		}
		args[i], formals[i] = arg, selected.Inputs[i].Type
		properties = expr.MergeProperties(properties, arg.Properties())
	}
	return properties, nil
}
