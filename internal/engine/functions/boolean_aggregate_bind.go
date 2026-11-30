package functions

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func bindBooleanAggregate(b AggregateBinder, raw parser.AggregateExpr, name parser.ObjectName) (expr.Expr, error) {
	operands := make([]Argument, len(raw.Args))
	types := make([]string, len(raw.Args))
	for i, child := range raw.Args {
		operand, err := comparisonOperand(b, child)
		if err != nil {
			return nil, err
		}
		operands[i] = operand
		types[i] = diagnosticNameOrUnknown(operand.Usage.Type)
	}
	filter, err := b.AnalyzeAggregateFilter(raw)
	if err != nil {
		return nil, err
	}
	arg, err := resolveBooleanAggregateSignature(b, raw, name, operands, types)
	if err != nil {
		return nil, err
	}
	binding := WindowAggregateBinding{Arguments: [2]expr.Expr{arg}, Usage: arg.ResultUsage().Type.Usage()}
	call, info, err := buildBooleanAggregateCall(b, raw, binding)
	if err != nil {
		return nil, err
	}
	return b.FinishAggregate(raw, call, filter, info)
}

func buildBooleanAggregateCall(b AggregateBinder, raw parser.AggregateExpr, binding WindowAggregateBinding) (AggregateCall, expr.Info, error) {
	operation := aggregateAnd
	if raw.Name == "bool_or" {
		operation = aggregateOr
	}
	call := AggregateCall{Provider: NewBooleanAggregateProvider(binding.Usage, operation == aggregateAnd), Arguments: []expr.Expr{binding.Arguments[0]}, Operation: operation}
	routine, err := b.BuiltinRoutineReference(AggregateRoutineProvider, raw.Name, sqltype.Bool)
	if err != nil {
		return AggregateCall{}, expr.Info{}, err
	}
	call.Routine = routine
	return call, b.Info(binding.Usage, raw.Pos, expr.Properties{}), nil
}

// resolveBooleanAggregateSignature resolves and coerces the callable
// without registering ordinary aggregate state.
func resolveBooleanAggregateSignature(b Binder, raw parser.AggregateExpr, name parser.ObjectName, operands []Argument, types []string) (expr.Expr, error) {
	if len(operands) > 100 {
		return nil, aggregateLimitError(raw.Pos)
	}
	visible, err := b.BuiltinVisible(name)
	if err != nil {
		return nil, err
	}
	typ := b.Type(sqltype.Bool)
	if !visible || raw.Star || len(operands) != 1 || (operands[0].Usage.Type != nil && operands[0].Usage.Type.BaseType() != typ) {
		return nil, ResolutionError(name, raw.Pos, types, false)
	}
	return coerceConditional(b, operands[0], typ.Usage(), raw.Name)
}

func windowBooleanAggregate(b AggregateBinder, raw parser.AggregateExpr, name parser.ObjectName) (WindowAggregateBinding, error) {
	operands, types, filter, err := windowAggregateOperands(b, raw, plainTypeName)
	if err != nil {
		return WindowAggregateBinding{}, err
	}
	arg, err := resolveBooleanAggregateSignature(b, raw, name, operands, types)
	if err != nil {
		return WindowAggregateBinding{}, err
	}
	return WindowAggregateBinding{Arguments: [2]expr.Expr{arg}, Filter: filter, Usage: arg.ResultUsage().Type.Usage(), build: buildBooleanAggregateCall}, nil
}
