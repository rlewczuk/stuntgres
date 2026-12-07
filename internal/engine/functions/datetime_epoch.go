package functions

import (
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func bindDatetimeEpoch(b Binder, raw parser.FunctionExpr, visible bool) (expr.Expr, error) {
	operand, err := b.AnalyzeArgument(raw.Args[0], AnalysisRequest{Intent: ComparisonArgument})
	if err != nil {
		return nil, err
	}
	if err := b.AnalyzeFilter(raw.Filter); err != nil {
		return nil, err
	}
	formal := b.Type(sqltype.Float8).Usage()
	if !visible || raw.Variadic || operand.Usage.Type != nil && !b.CanCoerce(operand.Usage, formal, sqltype.Implicit) {
		return nil, b.SignatureError(raw.Name, raw.Pos, []string{diagnosticNameOrUnknown(operand.Usage.Type)})
	}
	if err := CallDecorationError(raw); err != nil {
		return nil, err
	}
	arg, err := b.CoerceArgument(operand, CoercionRequest{Intent: ExactFormalArgument, Target: formal})
	if err != nil {
		return nil, err
	}
	properties := expr.MergeProperties(expr.IntrinsicProperties(expr.ExactImmutable), arg.Properties())
	info, err := b.BuiltinRoutineInfo(b.Info(b.Type(sqltype.Timestamptz).Usage(), raw.Pos, properties), DatetimeRoutineProvider, "to_timestamp", sqltype.Float8)
	if err != nil {
		return nil, err
	}
	return datetimeEpoch{Info: info, arg: arg}, nil
}

type datetimeEpoch struct {
	expr.Info
	arg expr.Expr
}

func (e datetimeEpoch) Eval(c expr.Context) (sqltype.Value, error) {
	ctx, err := evaluationContext(c)
	if err != nil {
		return sqltype.Value{}, err
	}
	if c.FunctionLiteralNull(e.arg) {
		return sqltype.Null(e.Usage.Type), nil
	}
	value, err := e.arg.Eval(c)
	if err != nil {
		return sqltype.Value{}, err
	}
	if err := ctx.Err(); err != nil {
		return sqltype.Value{}, err
	}
	if value.IsNull() {
		return sqltype.Null(e.Usage.Type), nil
	}
	seconds, err := value.Float()
	if err != nil {
		return sqltype.Value{}, err
	}
	return sqltype.TimestampFromUnixSeconds(e.Usage.Type, seconds)
}

func (e datetimeEpoch) IntrinsicVolatility() expr.Volatility { return expr.Immutable }
func (e datetimeEpoch) StrictNull() expr.Strict              { return expr.StrictAfter }
func (e datetimeEpoch) ClosureTransparent()                  {}

func (e datetimeEpoch) Children() []expr.Expr { return []expr.Expr{e.arg} }
func (e datetimeEpoch) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := checkChildren("DatetimeEpoch", children, 1); err != nil {
		return nil, err
	}
	e.Info, e.arg = info, children[0]
	return rebuilt(e, e.ValidateStoredProvider())
}

func (e datetimeEpoch) Substitute(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	return e.Rebuild(info, children)
}

// The result and child carry the full typed recipe, so generic stored retagging
// can rebuild it from the mapped metadata and child without a derived plan.
func (e datetimeEpoch) ValidateStoredProvider() error {
	if e.Usage.Type == nil || e.Usage.Type.ID() != sqltype.Timestamptz || e.Usage.Typmod != -1 {
		return fmt.Errorf("stuntgres: invalid epoch to_timestamp result")
	}
	if e.arg == nil {
		return fmt.Errorf("stuntgres: missing epoch to_timestamp argument")
	}
	arg := e.arg.ResultUsage()
	if arg.Type == nil || arg.Type.ID() != sqltype.Float8 || arg.Typmod != -1 {
		return fmt.Errorf("stuntgres: invalid epoch to_timestamp argument")
	}
	return nil
}

func (e datetimeEpoch) Render() (expr.Rendering, error) {
	args := e.Children()
	return callRendering("Datetime to_timestamp", args, "to_timestamp", args), nil
}

func (e datetimeEpoch) SameGroup(other expr.Expr, same func(expr.Expr, expr.Expr) bool, _ bool) bool {
	o, ok := other.(datetimeEpoch)
	return ok && e.Usage == o.Usage && same(e.arg, o.arg)
}

func (e datetimeEpoch) Written(kind expr.WrittenKind) (expr.WrittenOperands, bool, error) {
	if kind != expr.WrittenFunction {
		return expr.WrittenOperands{}, false, nil
	}
	return expr.WrittenOperands{Inline: [2]expr.Expr{e.arg}, Count: 1}, true, nil
}
