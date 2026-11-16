package functions

import (
	"context"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/sqltype"
)

type DatetimeFormatting struct {
	expr.Info
	Plan sqltype.DatetimeFormatPlan
	Args [2]expr.Expr
}

func (e DatetimeFormatting) Eval(c expr.Context) (sqltype.Value, error) {
	ctx, err := evaluationContext(c)
	if err != nil {
		return sqltype.Value{}, err
	}
	for _, arg := range e.Args {
		if c.FunctionLiteralNull(arg) {
			return sqltype.Null(e.Usage.Type), nil
		}
	}
	var values [2]sqltype.Value
	for i, arg := range e.Args {
		value, err := arg.Eval(c)
		if err != nil {
			return sqltype.Value{}, err
		}
		values[i] = value
	}
	return e.Plan.Evaluate(ctx, values[0], values[1], c.FunctionInput(), c.FunctionOutput())
}

func datetimeFormattingAnalysis(name string, index int) analysisIntent {
	if name != "to_char" || index > 0 {
		return StringTextArgument
	}
	return StringOtherArgument
}

type datetimeFormattingSelection struct {
	Source      sqltype.ID
	Numeric     bool
	Resolution  resolution
	Unsupported string
}

func resolveDatetimeFormatting(name string, visible, variadic bool, operands []Argument) datetimeFormattingSelection {
	numeric := func(id sqltype.ID) bool {
		return id == sqltype.Int2 || id == sqltype.Int4 || id == sqltype.Int8 || id == sqltype.Numeric || id == sqltype.Float4 || id == sqltype.Float8
	}
	if visible && !variadic && name == "to_timestamp" && len(operands) == 1 {
		d := operands[0].Usage.Type
		if d == nil || numeric(d.BaseType().ID()) {
			return datetimeFormattingSelection{Unsupported: "epoch to_timestamp is unsupported"}
		}
	}
	if !visible || len(operands) != 2 || variadic {
		return datetimeFormattingSelection{Resolution: Missing}
	}
	for i, o := range operands {
		if name == "to_char" && i == 0 {
			continue
		}
		if d := o.Usage.Type; d != nil && !sqltype.StringTextInput(d) {
			return datetimeFormattingSelection{Resolution: Missing}
		}
	}
	source := sqltype.Text
	if name == "to_char" {
		d := operands[0].Usage.Type
		if d == nil {
			return datetimeFormattingSelection{Resolution: Ambiguous}
		}
		id := d.BaseType().ID()
		if numeric(id) {
			if id == sqltype.Int2 {
				id = sqltype.Float8
			}
			return datetimeFormattingSelection{Source: id, Numeric: true}
		}
		switch id {
		case sqltype.Timestamp, sqltype.Timestamptz, sqltype.Interval:
			source = id
		case sqltype.Date:
			source = sqltype.Timestamptz
		case sqltype.Time:
			return datetimeFormattingSelection{Unsupported: "time to interval conversion is unsupported"}
		default:
			return datetimeFormattingSelection{Resolution: Missing}
		}
	}
	return datetimeFormattingSelection{Source: source}
}

func datetimeFormattingIntrinsicRule() expr.IntrinsicPropertyRule { return expr.ExactStable }

func datetimeFormattingResult(name string) sqltype.ID {
	switch name {
	case "to_date":
		return sqltype.Date
	case "to_timestamp":
		return sqltype.Timestamptz
	}
	return sqltype.Text
}

func (e DatetimeFormatting) Reconstruct(info expr.Info, args [2]expr.Expr) (DatetimeFormatting, error) {
	plan, err := e.Plan.Retag(info.Usage, args[0].ResultUsage())
	if err != nil {
		return e, err
	}
	e.Info, e.Args, e.Plan = info, args, plan
	return e, nil
}

// DatetimeFormatting implements expr.Composite.
var _ expr.Composite = DatetimeFormatting{}

func (e DatetimeFormatting) Children() []expr.Expr { return e.Args[:len(e.Args)] }
func (DatetimeFormatting) LooksLikeFunction() bool { return false }
func (e DatetimeFormatting) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := checkChildren("DatetimeFormatting", children, len(e.Args)); err != nil {
		return nil, err
	}
	args := e.Args
	copy(args[:], children)
	return rebuilt(e.Reconstruct(info, args))
}

func (e DatetimeFormatting) IntrinsicVolatility() expr.Volatility { return expr.Stable }

func (e DatetimeFormatting) StrictNull() expr.Strict { return expr.StrictAfter }

func (e DatetimeFormatting) ValidateStoredProvider() error { return nil }

var _ expr.Renderable = DatetimeFormatting{}

// Render implements expr.Renderable.
func (e DatetimeFormatting) Render() (expr.Rendering, error) {
	return callRendering("Datetime "+e.Plan.Name(), e.Args[:], e.Plan.Name(), e.Args[:]), nil
}

// SameGroup implements expr.GroupIdentity.
func (e DatetimeFormatting) SameGroup(other expr.Expr, same func(a, b expr.Expr) bool, definition bool) bool {
	o, ok := other.(DatetimeFormatting)
	return ok && e.Plan.Name() == o.Plan.Name() && same(e.Args[0], o.Args[0]) && same(e.Args[1], o.Args[1])
}

// SpecializeTemplate implements expr.ConstantTemplate: a literal template
// argument selects its parsed format once.
func (e DatetimeFormatting) SpecializeTemplate(ctx context.Context, literal func(expr.Expr) (sqltype.Value, bool)) (expr.Expr, bool, error) {
	template, ok := literal(e.Args[1])
	if !ok {
		return e, false, nil
	}
	plan, changed, err := e.Plan.WithConstantTemplate(ctx, template)
	if err != nil || !changed {
		return e, false, err
	}
	e.Plan = plan
	return e, true, nil
}

// Substitute implements expr.Substitutable.
func (e DatetimeFormatting) Substitute(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := checkChildren("DatetimeFormatting", children, len(e.Args)); err != nil {
		return nil, err
	}
	e.Info = info
	copy(e.Args[:], children)
	return e, nil
}

// ClosureTransparent implements expr.ClosureTransparent.
func (e DatetimeFormatting) ClosureTransparent() {}

func (e DatetimeFormatting) Written(kind expr.WrittenKind) (expr.WrittenOperands, bool, error) {
	if kind != expr.WrittenFunction && kind != expr.WrittenOperator {
		return expr.WrittenOperands{}, false, nil
	}
	return expr.WrittenOperands{Inline: e.Args, Count: len(e.Args)}, true, nil
}
