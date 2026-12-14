package functions

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func bindExtrema(b AggregateBinder, raw parser.AggregateExpr, name parser.ObjectName) (expr.Expr, error) {
	var singleType [1]string
	types := singleType[:]
	if len(raw.Args) != 1 {
		types = make([]string, len(raw.Args))
	}
	var operand Argument
	// Child errors precede arity, namespace, and signature diagnostics.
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
	arg, err := resolveExtremaSignature(b, raw, name, operand, types)
	if err != nil {
		return nil, err
	}
	binding := WindowAggregateBinding{Arguments: [2]expr.Expr{arg}, Usage: unmodifiedInputUsage(arg)}
	call, info, err := buildExtremaCall(b, raw, binding)
	if err != nil {
		return nil, err
	}
	return b.FinishAggregate(raw, call, filter, info)
}

func buildExtremaCall(b AggregateBinder, raw parser.AggregateExpr, binding WindowAggregateBinding) (AggregateCall, expr.Info, error) {
	arg := binding.Arguments[0]
	usage := binding.Usage
	selected := usage.Type
	comparison, err := sqltype.BindComparison(selected, selected, usage.Collation, arg.CollationIndeterminate())
	if err != nil {
		return AggregateCall{}, expr.Info{}, err
	}
	operation := AggregateMin
	if raw.Name == "max" {
		operation = AggregateMax
	}
	provider := newExtremaProvider(usage, comparison, operation == AggregateMax)
	call := AggregateCall{Provider: provider, Arguments: []expr.Expr{arg}, Operation: operation}
	formal := selected.ID()
	if usage.Type != nil && usage.Type.IsArray() {
		formal = sqltype.AnyArray
	}
	call.Routine, err = b.BuiltinRoutineReference(AggregateRoutineProvider, raw.Name, formal)
	if err != nil {
		return AggregateCall{}, expr.Info{}, err
	}
	return call, inputCollatedInfo(b, usage, raw.Pos, arg), nil
}

func unmodifiedInputUsage(arg expr.Expr) sqltype.Usage {
	usage := arg.ResultUsage()
	usage.Typmod = -1
	return usage
}

// inputCollatedInfo is the info of an aggregate whose result is its input:
// stage-dependent, with the input's parameter dependence, volatility and
// collation state.
func inputCollatedInfo(b Binder, usage sqltype.Usage, pos parser.Position, arg expr.Expr) expr.Info {
	properties := arg.Properties()
	info := b.Info(usage, pos, expr.Properties{StageDependent: true, ParameterDependent: properties.ParameterDependent, Volatility: properties.Volatility})
	info.CollationConflict, info.CollationExplicit = arg.CollationIndeterminate(), arg.ExplicitCollation()
	return info
}

func resolveExtremaSignature(b Binder, raw parser.AggregateExpr, name parser.ObjectName, operand Argument, types []string) (expr.Expr, error) {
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
	selected := b.Type(sqltype.Text)
	if typ := operand.Usage.Type; typ != nil {
		base := typ.BaseType()
		if base.IsArray() {
			selected = base
		} else {
			switch base.ID() {
			case sqltype.Int2, sqltype.Int4, sqltype.Int8, sqltype.Oid, sqltype.Float4, sqltype.Float8, sqltype.Numeric,
				sqltype.Text, sqltype.BPChar, sqltype.Date, sqltype.Time, sqltype.Timetz, sqltype.Timestamp, sqltype.Timestamptz, sqltype.Interval, sqltype.Bytea, sqltype.Xid8:
				selected = base
			case sqltype.VarChar, sqltype.Name, sqltype.Char:
				selected = b.Type(sqltype.Text)
			case sqltype.Regclass:
				selected = b.Type(sqltype.Oid)
			case sqltype.PgNodeTree:
				return nil, expr.ErrorAt("0A000", raw.Name+" for "+base.DiagnosticName()+" is unsupported", raw.Pos)
			default:
				return nil, ResolutionError(name, raw.Pos, types, false)
			}
		}
	}
	return coerceConditional(b, operand, selected.Usage(), raw.Name)
}

func windowExtrema(b AggregateBinder, raw parser.AggregateExpr, name parser.ObjectName) (WindowAggregateBinding, error) {
	operands, types, filter, err := windowAggregateOperands(b, raw, domainTypeName)
	if err != nil {
		return WindowAggregateBinding{}, err
	}
	arg, err := resolveExtremaSignature(b, raw, name, firstOperand(operands), types)
	if err != nil {
		return WindowAggregateBinding{}, err
	}
	return WindowAggregateBinding{Arguments: [2]expr.Expr{arg}, Filter: filter, Usage: unmodifiedInputUsage(arg), build: buildExtremaCall}, nil
}
