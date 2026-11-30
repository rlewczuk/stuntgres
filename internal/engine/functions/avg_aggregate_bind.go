package functions

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func bindAvg(b AggregateBinder, raw parser.AggregateExpr, name parser.ObjectName) (expr.Expr, error) {
	var operand Argument
	var types []string
	if len(raw.Args) > 1 && len(raw.Args) <= 100 {
		types = make([]string, len(raw.Args))
	}
	// Transform every child before resolution, retaining only the unary operand.
	for i, child := range raw.Args {
		o, err := comparisonOperand(b, child)
		if err != nil {
			return nil, err
		}
		if i == 0 {
			operand = o
		}
		if types != nil {
			types[i] = diagnosticNameOrUnknown(o.Usage.Type)
		}
	}
	filter, err := b.AnalyzeAggregateFilter(raw)
	if err != nil {
		return nil, err
	}
	binding, err := resolveAvgSignature(b, raw, name, operand, types)
	if err != nil {
		return nil, err
	}
	call, info, err := buildAvgCall(b, raw, binding)
	if err != nil {
		return nil, err
	}
	return b.FinishAggregate(raw, call, filter, info)
}

func buildAvgCall(b AggregateBinder, raw parser.AggregateExpr, binding WindowAggregateBinding) (AggregateCall, expr.Info, error) {
	arg := binding.Arguments[0]
	typ := arg.ResultUsage().Type
	var provider AggregateProvider
	var operation AggregateOperation
	switch binding.Usage.Type.ID() {
	case sqltype.Interval:
		operation = AggregateIntervalAvg
		provider = newIntervalAvg(binding.Usage)
	case sqltype.Numeric:
		operation = AggregateNumericAvg
		provider = NewNumericAvg(typ, binding.Usage)
	case sqltype.Float8:
		operation = AggregateFloatAvg
		provider = NewFloatAvg(typ, binding.Usage)
	}
	call := AggregateCall{Provider: provider, Arguments: []expr.Expr{arg}, Operation: operation}
	routine, err := b.BuiltinRoutineReference(AggregateRoutineProvider, "avg", typ.ID())
	if err != nil {
		return AggregateCall{}, expr.Info{}, err
	}
	call.Routine = routine
	return call, b.Info(binding.Usage, raw.Pos, expr.Properties{}), nil
}

func resolveAvgSignature(b Binder, raw parser.AggregateExpr, name parser.ObjectName, operand Argument, types []string) (WindowAggregateBinding, error) {
	if len(raw.Args) > 100 {
		return WindowAggregateBinding{}, aggregateLimitError(raw.Pos)
	}
	visible, err := b.BuiltinVisible(name)
	if err != nil {
		return WindowAggregateBinding{}, err
	}
	typ := operand.Usage.Type
	if len(raw.Args) == 1 {
		types = []string{diagnosticNameOrUnknown(typ)}
	}
	if !visible || raw.Star || len(raw.Args) != 1 {
		return WindowAggregateBinding{}, ResolutionError(name, raw.Pos, types, false)
	}
	if typ == nil {
		return WindowAggregateBinding{}, aggregateUnknownError(name, raw.Pos)
	}
	var result *sqltype.Descriptor
	switch typ {
	case b.Type(sqltype.Interval):
		result = typ
	case b.Type(sqltype.Int2), b.Type(sqltype.Int4), b.Type(sqltype.Int8), b.Type(sqltype.Numeric):
		result = b.Type(sqltype.Numeric)
	case b.Type(sqltype.Float4), b.Type(sqltype.Float8):
		result = b.Type(sqltype.Float8)
	default:
		return WindowAggregateBinding{}, ResolutionError(name, raw.Pos, types, false)
	}
	arg, err := finalizeOperand(b, operand, typ)
	if err != nil {
		return WindowAggregateBinding{}, err
	}
	return WindowAggregateBinding{Arguments: [2]expr.Expr{arg}, Usage: result.Usage(), build: buildAvgCall}, nil
}

func windowAvg(b AggregateBinder, raw parser.AggregateExpr, name parser.ObjectName) (WindowAggregateBinding, error) {
	operands, types, filter, err := windowAggregateOperands(b, raw, plainTypeName)
	if err != nil {
		return WindowAggregateBinding{}, err
	}
	binding, err := resolveAvgSignature(b, raw, name, firstOperand(operands), types)
	if err != nil {
		return WindowAggregateBinding{}, err
	}
	binding.Filter = filter
	return binding, nil
}
