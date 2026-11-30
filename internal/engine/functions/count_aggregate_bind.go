package functions

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// argumentTypeName spells a bound argument for a signature diagnostic:
// string and NULL literals are unknown, as are untyped parameters.
func argumentTypeName(raw parser.Expr, arg expr.Expr) string {
	if literal, ok := raw.(parser.LiteralExpr); ok && (literal.Value.Kind == parser.StringValue || literal.Value.Kind == parser.NullValue) {
		return "unknown"
	}
	return diagnosticNameOrUnknown(arg.ResultUsage().Type)
}

// resolveCountSignature resolves the ordinary COUNT callable without
// registering aggregate state; window COUNT shares it.
func resolveCountSignature(b Binder, raw parser.AggregateExpr, name parser.ObjectName, args []expr.Expr) error {
	fact := analyzeCountSignature(raw.Name == "count", raw.Star, len(args))
	if fact == countTooMany {
		return aggregateLimitError(raw.Pos)
	}
	visible, err := b.BuiltinVisible(name)
	if err != nil {
		return err
	}
	if !visible || fact == countMismatch {
		types := make([]string, len(args))
		for i, arg := range args {
			syntax, _ := OriginalArgument(b, raw.Args[i])
			types[i] = argumentTypeName(syntax, arg)
		}
		return ResolutionError(name, raw.Pos, types, false)
	}
	if fact == countRequiresStar {
		return expr.ErrorAt("42809", qualifiedName(name)+"(*) must be used to call a parameterless aggregate function", raw.Pos)
	}
	return nil
}

// BindCount binds count(*) and count(any). The engine also binds every
// aggregate name it does not otherwise claim here, for the 42883 diagnostic.
func BindCount(b AggregateBinder, raw parser.AggregateExpr, name parser.ObjectName) (expr.Expr, error) {
	binding, filter, err := resolveCountBinding(b, raw, name)
	if err != nil {
		return nil, err
	}
	call, info, err := buildCountCall(b, raw, binding)
	if err != nil {
		return nil, err
	}
	return b.FinishAggregate(raw, call, filter, info)
}

func buildCountCall(b AggregateBinder, raw parser.AggregateExpr, binding WindowAggregateBinding) (AggregateCall, expr.Info, error) {
	// The ANY formal leaves an untyped parameter argument pending unless
	// ORDER BY matching resolves it.
	call := AggregateCall{Provider: NewCountProvider(binding.Usage), Operation: AggregateCount, RetainUntypedArgument: true}
	if len(raw.Args) == 1 {
		call.Arguments = []expr.Expr{binding.Arguments[0]}
	}
	var formal [1]sqltype.ID
	count := 0
	if !raw.Star {
		formal[0], count = sqltype.ID(2276), 1
	}
	routine, err := b.BuiltinRoutineReference(AggregateRoutineProvider, "count", formal[:count]...)
	if err != nil {
		return AggregateCall{}, expr.Info{}, err
	}
	call.Routine = routine
	return call, b.Info(binding.Usage, raw.Pos, expr.Properties{}), nil
}

func resolveCountBinding(b AggregateBinder, raw parser.AggregateExpr, name parser.ObjectName) (WindowAggregateBinding, expr.Expr, error) {
	var small [2]expr.Expr
	var args []expr.Expr
	if len(raw.Args) <= len(small) {
		args = small[:len(raw.Args)]
	} else {
		args = make([]expr.Expr, len(raw.Args))
	}
	for i, child := range raw.Args {
		arg, err := b.AnalyzeArgument(child, AnalysisRequest{Intent: BareProjectionArgument})
		if err != nil {
			return WindowAggregateBinding{}, nil, err
		}
		args[i] = arg.Expression
	}
	filter, err := b.AnalyzeAggregateFilter(raw)
	if err != nil {
		return WindowAggregateBinding{}, nil, err
	}
	if err := resolveCountSignature(b, raw, name, args); err != nil {
		return WindowAggregateBinding{}, nil, err
	}
	binding := WindowAggregateBinding{Usage: b.Type(sqltype.Int8).Usage(), build: buildCountCall}
	if len(args) == 1 {
		binding.Arguments[0] = args[0]
	}
	return binding, filter, nil
}

func windowCount(b AggregateBinder, raw parser.AggregateExpr, name parser.ObjectName) (WindowAggregateBinding, error) {
	binding, _, err := resolveCountBinding(b, raw, name)
	return binding, err
}
