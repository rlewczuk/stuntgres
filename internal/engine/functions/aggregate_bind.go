package functions

import (
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// Shared pieces of aggregate bind code. Every family analyzes its arguments,
// then FILTER, then resolves its signature, keeping PostgreSQL's diagnostic
// order; window calls of an aggregate resolve the same signature.

func aggregateLimitError(pos parser.Position) error {
	return expr.ErrorAt("54023", "cannot pass more than 100 arguments to a function", pos)
}

// aggregateUnknownError is the 42725 for a lone untyped argument of an
// aggregate whose candidates span several type categories.
func aggregateUnknownError(name parser.ObjectName, pos parser.Position) error {
	return ResolutionError(name, pos, []string{"unknown"}, true)
}

func comparisonOperand(b Binder, raw parser.Expr) (Argument, error) {
	return b.AnalyzeArgument(raw, AnalysisRequest{Intent: ComparisonArgument})
}

// coerceConditional coerces an operand to the selected formal as CASE-style
// unification does, labeling diagnostics with the aggregate's name.
func coerceConditional(b Binder, operand Argument, target sqltype.Usage, label string) (expr.Expr, error) {
	return b.CoerceArgument(operand, CoercionRequest{Intent: ConditionalArgument, Target: target, Label: label})
}

func finalizeOperand(b Binder, operand Argument, typ *sqltype.Descriptor) (expr.Expr, error) {
	return b.CoerceArgument(operand, CoercionRequest{Intent: FinalizeArgument, Target: typ.Usage()})
}

// Type spellings used for an aggregate's signature diagnostics.
func plainTypeName(_ AggregateBinder, operand Argument) (string, error) {
	return diagnosticNameOrUnknown(operand.Usage.Type), nil
}

func catalogTypeName(b AggregateBinder, operand Argument) (string, error) {
	return b.DiagnosticTypeName(operand.Usage.Type), nil
}

func domainTypeName(b AggregateBinder, operand Argument) (string, error) {
	return b.DomainTypeName(operand.Usage.Type)
}

// windowAggregateOperands is the shared analysis of an aggregate called with
// OVER: comparison operands and, within the argument limit, their type names;
// then the bound FILTER predicate; then the argument limit.
func windowAggregateOperands(
	b AggregateBinder,
	raw parser.AggregateExpr,
	typeName func(AggregateBinder, Argument) (string, error),
) ([]Argument, []string, expr.Expr, error) {
	var small [2]Argument
	var names [2]string
	var operands []Argument
	var types []string
	if len(raw.Args) <= 2 {
		operands, types = small[:len(raw.Args)], names[:len(raw.Args)]
	} else if len(raw.Args) <= 100 {
		operands = make([]Argument, len(raw.Args))
		types = make([]string, len(raw.Args))
	}
	for i, child := range raw.Args {
		operand, err := comparisonOperand(b, child)
		if err != nil {
			return nil, nil, nil, err
		}
		if operands != nil {
			operands[i] = operand
			types[i], err = typeName(b, operand)
			if err != nil {
				return nil, nil, nil, err
			}
		}
	}
	filter, err := b.AnalyzeAggregateFilter(raw)
	if err != nil {
		return nil, nil, nil, err
	}
	if len(raw.Args) > 100 {
		return nil, nil, nil, aggregateLimitError(raw.Pos)
	}
	return operands, types, filter, nil
}

// WindowAggregateBinding is a resolved normal aggregate before OVER's
// contextual checks. The coerced operands and factory belong only to binding;
// the window plan retains the resulting ordinary aggregate provider and FILTER.
type WindowAggregateBinding struct {
	Arguments [2]expr.Expr
	Filter    expr.Expr
	Usage     sqltype.Usage
	Returning sqltype.Usage
	build     func(AggregateBinder, parser.AggregateExpr, WindowAggregateBinding) (AggregateCall, expr.Info, error)
}

// Build constructs the ordinary provider without registering a group slot.
func (s WindowAggregateBinding) Build(b AggregateBinder, raw parser.AggregateExpr) (AggregateCall, expr.Info, error) {
	return s.build(b, raw, s)
}

// ResultUsage is the caller-visible type, including a SQL/JSON RETURNING cast.
func (s WindowAggregateBinding) ResultUsage() sqltype.Usage {
	if s.Returning.Type != nil {
		return s.Returning
	}
	return s.Usage
}

// ResolveWindowAggregate analyzes a normal aggregate signature for OVER.
// An unregistered name gets shared operand analysis and the missing-function error.
func ResolveWindowAggregate(b AggregateBinder, raw parser.AggregateExpr, name parser.ObjectName) (WindowAggregateBinding, error) {
	if definition, ok := LookupAggregate(raw.Name); ok && definition.Window != nil {
		return definition.Window(b, raw, name)
	}
	_, types, _, err := windowAggregateOperands(b, raw, plainTypeName)
	if err != nil {
		return WindowAggregateBinding{}, err
	}
	return WindowAggregateBinding{}, ResolutionError(name, raw.Pos, types, false)
}

func firstOperand(operands []Argument) Argument {
	if len(operands) == 0 {
		return Argument{}
	}
	return operands[0]
}

// AggregateOrdering binds the sort comparison of an aggregate ORDER BY,
// WITHIN GROUP or DISTINCT input, rejecting types without native ordering.
func AggregateOrdering(usage sqltype.Usage, pos parser.Position, distinct bool) (sqltype.Comparison, error) {
	base := usage.Type.BaseType()
	if base.IsArray() || base.IsComposite() || base.ID() == sqltype.PgNodeTree ||
		base.ID() == sqltype.Bit || base.ID() == sqltype.VarBit ||
		base.IsRange() || base.IsMultirange() {
		kind := "ordering"
		if distinct {
			kind = "DISTINCT"
		}
		return sqltype.Comparison{}, expr.ErrorAt("0A000", "aggregate "+kind+" is unsupported for type "+base.DiagnosticName(), pos)
	}
	comparison, err := sqltype.BindOrdering(usage)
	if d, ok := err.(*sqlstate.Error); ok {
		copy := *d
		copy.Position = fmt.Sprint(pos.Character)
		if distinct {
			copy.Hint = ""
			copy.Detail = "Aggregates with DISTINCT must be able to sort their inputs."
		}
		return sqltype.Comparison{}, &copy
	}
	return comparison, err
}
