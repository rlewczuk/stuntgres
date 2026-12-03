package functions

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func bindRangeAggregate(b AggregateBinder, raw parser.AggregateExpr, name parser.ObjectName) (expr.Expr, error) {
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
		types[i], err = b.DomainTypeName(bound.Usage.Type)
		if err != nil {
			return nil, err
		}
	}
	filter, err := b.AnalyzeAggregateFilter(raw)
	if err != nil {
		return nil, err
	}
	arg, err := resolveRangeAggregateSignature(b, raw, name, operand, types)
	if err != nil {
		return nil, err
	}
	call, info, err := buildRangeAggregateCall(b, raw, WindowAggregateBinding{Arguments: [2]expr.Expr{arg}})
	if err != nil {
		return nil, err
	}
	return b.FinishAggregate(raw, call, filter, info)
}

func buildRangeAggregateCall(b AggregateBinder, raw parser.AggregateExpr, binding WindowAggregateBinding) (AggregateCall, expr.Info, error) {
	arg := binding.Arguments[0]
	input := arg.ResultUsage().Type
	kind, identity := rangeAggregateKind(raw.Name)
	bound, err := sqltype.BindRangeAggregate(input, kind)
	if err != nil {
		return AggregateCall{}, expr.Info{}, err
	}
	usage := bound.ResultUsage()
	provider := NewRangeAggregateProvider(input.Usage(), usage, kind, bound)
	formal := sqltype.AnyRange
	if input.IsMultirange() {
		formal = sqltype.AnyMultirange
	}
	routine, err := b.BuiltinRoutineReference(AggregateRoutineProvider, raw.Name, formal)
	if err != nil {
		return AggregateCall{}, expr.Info{}, err
	}
	properties := arg.Properties()
	info := b.Info(usage, raw.Pos, expr.Properties{StageDependent: true, ParameterDependent: properties.ParameterDependent, Volatility: properties.Volatility})
	return AggregateCall{Provider: provider, Arguments: []expr.Expr{arg}, Operation: identity, Routine: routine}, info, nil
}

func rangeAggregateKind(name string) (sqltype.RangeAggregateOperation, AggregateOperation) {
	if name == "range_intersect_agg" {
		return sqltype.RangeAggregateIntersection, AggregateRangeIntersection
	}
	return sqltype.RangeAggregateUnion, AggregateRangeUnion
}

func resolveRangeAggregateSignature(b Binder, raw parser.AggregateExpr, name parser.ObjectName, operand Argument, types []string) (expr.Expr, error) {
	if len(raw.Args) > 100 {
		return nil, aggregateLimitError(raw.Pos)
	}
	visible, err := b.BuiltinVisible(name)
	if err != nil {
		return nil, err
	}
	if !visible || raw.Star || len(raw.Args) != 1 {
		return nil, ResolutionError(name, raw.Pos, types, false)
	}
	input := operand.Usage.Type
	if input == nil {
		return nil, aggregateUnknownError(name, raw.Pos)
	}
	input = rangeAggregateInput(input)
	if input == nil {
		return nil, ResolutionError(name, raw.Pos, types, false)
	}
	return coerceConditional(b, operand, input.Usage(), raw.Name)
}

func windowRangeAggregate(b AggregateBinder, raw parser.AggregateExpr, name parser.ObjectName) (WindowAggregateBinding, error) {
	operands, types, filter, err := windowAggregateOperands(b, raw, domainTypeName)
	if err != nil {
		return WindowAggregateBinding{}, err
	}
	arg, err := resolveRangeAggregateSignature(b, raw, name, firstOperand(operands), types)
	if err != nil {
		return WindowAggregateBinding{}, err
	}
	kind, _ := rangeAggregateKind(raw.Name)
	bound, err := sqltype.BindRangeAggregate(arg.ResultUsage().Type, kind)
	if err != nil {
		return WindowAggregateBinding{}, err
	}
	return WindowAggregateBinding{Arguments: [2]expr.Expr{arg}, Filter: filter, Usage: bound.ResultUsage(), build: buildRangeAggregateCall}, nil
}
