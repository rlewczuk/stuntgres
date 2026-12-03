package functions

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"

	"stuntgres/internal/sqlstate"
)

func bindArrayAggregate(b AggregateBinder, raw parser.AggregateExpr, name parser.ObjectName) (expr.Expr, error) {
	var small [1]string
	var types []string
	if len(raw.Args) <= 1 {
		types = small[:len(raw.Args)]
	} else if len(raw.Args) <= 100 {
		types = make([]string, len(raw.Args))
	}
	var operand Argument
	for i, child := range raw.Args {
		o, err := comparisonOperand(b, child)
		if err != nil {
			return nil, err
		}
		operand = o
		if types != nil {
			types[i] = b.DiagnosticTypeName(o.Usage.Type)
		}
	}
	filter, err := b.AnalyzeAggregateFilter(raw)
	if err != nil {
		return nil, err
	}
	arg, usage, err := resolveArrayAggregateSignature(b, raw, name, operand, types)
	if err != nil {
		return nil, err
	}
	call, info, err := buildArrayAggregateCall(b, raw, WindowAggregateBinding{Arguments: [2]expr.Expr{arg}, Usage: usage})
	if err != nil {
		return nil, err
	}
	return b.FinishAggregate(raw, call, filter, info)
}

func buildArrayAggregateCall(b AggregateBinder, raw parser.AggregateExpr, binding WindowAggregateBinding) (AggregateCall, expr.Info, error) {
	arg, usage := binding.Arguments[0], binding.Usage
	properties := arg.Properties()
	properties.StageDependent = true
	info := b.Info(usage, raw.Pos, properties)
	info.CollationConflict, info.CollationExplicit = arg.CollationIndeterminate(), arg.ExplicitCollation()
	input := arg.ResultUsage().Type
	formal := arrayAggregateFormal(input)
	arrays := formal == sqltype.AnyArray
	operation := AggregateArrayScalar
	if arrays {
		operation = AggregateArrayArray
	}
	routine, err := b.BuiltinRoutineReference(AggregateRoutineProvider, "array_agg", formal)
	if err != nil {
		return AggregateCall{}, expr.Info{}, err
	}
	call := AggregateCall{
		Provider:     NewArrayAggregateProvider(input, usage, arrays),
		Arguments:    []expr.Expr{arg},
		Operation:    operation,
		Routine:      routine,
		IncludeNulls: true,
	}
	return call, info, nil
}

func resolveArrayAggregateSignature(
	b Binder,
	raw parser.AggregateExpr,
	name parser.ObjectName,
	operand Argument,
	types []string,
) (expr.Expr, sqltype.Usage, error) {
	if len(raw.Args) > 100 {
		return nil, sqltype.Usage{}, aggregateLimitError(raw.Pos)
	}
	visible, err := b.BuiltinVisible(name)
	if err != nil {
		return nil, sqltype.Usage{}, err
	}
	if !visible || raw.Star || len(raw.Args) != 1 {
		return nil, sqltype.Usage{}, ResolutionError(name, raw.Pos, types, false)
	}
	if !operand.Usage.Type.Concrete() {
		return nil, sqltype.Usage{}, ResolutionError(name, raw.Pos, types, true)
	}
	arg := operand.Expression
	usage := arg.ResultUsage()
	usage.Typmod = -1
	if arrayAggregateFormal(usage.Type) == sqltype.AnyArray {
		usage.Type = usage.Type.BaseType()
		arg, err = coerceConditional(b, operand, usage, raw.Name)
		if err != nil {
			return nil, sqltype.Usage{}, err
		}
	} else {
		array, ok := b.ArrayType(usage.Type)
		if !ok || !array.Concrete() {
			return nil, sqltype.Usage{}, sqlstate.New("42704", "could not find array type for data type "+b.DiagnosticTypeName(usage.Type))
		}
		usage.Type = array
	}
	return arg, usage, nil
}

func windowArrayAggregate(b AggregateBinder, raw parser.AggregateExpr, name parser.ObjectName) (WindowAggregateBinding, error) {
	operands, types, filter, err := windowAggregateOperands(b, raw, catalogTypeName)
	if err != nil {
		return WindowAggregateBinding{}, err
	}
	arg, usage, err := resolveArrayAggregateSignature(b, raw, name, firstOperand(operands), types)
	if err != nil {
		return WindowAggregateBinding{}, err
	}
	return WindowAggregateBinding{Arguments: [2]expr.Expr{arg}, Filter: filter, Usage: usage, build: buildArrayAggregateCall}, nil
}
