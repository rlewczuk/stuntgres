package functions

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"

	"stuntgres/internal/sqlstate"
)

func bindAnyValue(b AggregateBinder, raw parser.AggregateExpr, name parser.ObjectName) (expr.Expr, error) {
	// A valid single-argument call needs no operand/type slice allocation. Invalid
	// arities still transform every child before limit/namespace/signature checks.
	var singleType [1]string
	types := singleType[:]
	if len(raw.Args) != 1 {
		types = make([]string, len(raw.Args))
	}
	var operand Argument
	for i, child := range raw.Args {
		bound, err := comparisonOperand(b, child)
		if err != nil {
			return nil, err
		}
		operand = bound
		types[i] = diagnosticNameOrUnknown(bound.Usage.Type)
	}
	filter, err := b.AnalyzeAggregateFilter(raw)
	if err != nil {
		return nil, err
	}
	arg, err := resolveAnyValueSignature(b, raw, name, operand.Expression, operand.Usage, types)
	if err != nil {
		return nil, err
	}
	binding := WindowAggregateBinding{Arguments: [2]expr.Expr{arg}, Usage: unmodifiedInputUsage(arg)}
	call, info, err := buildAnyValueCall(b, raw, binding)
	if err != nil {
		return nil, err
	}
	return b.FinishAggregate(raw, call, filter, info)
}

func buildAnyValueCall(b AggregateBinder, raw parser.AggregateExpr, binding WindowAggregateBinding) (AggregateCall, expr.Info, error) {
	arg := binding.Arguments[0]
	usage := binding.Usage
	call := AggregateCall{Provider: NewAnyValue(usage), Arguments: []expr.Expr{arg}, Operation: aggregateAnyValue}
	routine, err := b.BuiltinRoutineReference(AggregateRoutineProvider, "any_value", sqltype.AnyElement)
	if err != nil {
		return AggregateCall{}, expr.Info{}, err
	}
	call.Routine = routine
	return call, inputCollatedInfo(b, usage, raw.Pos, arg), nil
}

// resolveAnyValueSignature resolves any_value(anyelement); the JSON array
// aggregates share its polymorphic resolution.
func resolveAnyValueSignature(
	b Binder,
	raw parser.AggregateExpr,
	name parser.ObjectName,
	argument expr.Expr,
	usage sqltype.Usage,
	types []string,
) (expr.Expr, error) {
	if len(raw.Args) > 100 {
		return nil, aggregateLimitError(raw.Pos)
	}
	visible, err := b.BuiltinVisible(name)
	if err != nil {
		return nil, err
	}
	switch resolveAnyValue(visible, raw.Star, len(raw.Args), usage) {
	case Missing:
		return nil, ResolutionError(name, raw.Pos, types, false)
	case unknownPolymorphic:
		return nil, sqlstate.New("42804", "could not determine polymorphic type because input has type unknown")
	}
	return argument, nil
}

func windowAnyValue(b AggregateBinder, raw parser.AggregateExpr, name parser.ObjectName) (WindowAggregateBinding, error) {
	operands, types, filter, err := windowAggregateOperands(b, raw, plainTypeName)
	if err != nil {
		return WindowAggregateBinding{}, err
	}
	operand := firstOperand(operands)
	arg, err := resolveAnyValueSignature(b, raw, name, operand.Expression, sqltype.Usage{Type: operand.Usage.Type}, types)
	if err != nil {
		return WindowAggregateBinding{}, err
	}
	return WindowAggregateBinding{Arguments: [2]expr.Expr{arg}, Filter: filter, Usage: unmodifiedInputUsage(arg), build: buildAnyValueCall}, nil
}
