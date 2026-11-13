package functions

import (
	"errors"
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/sqltype"
)

type FTSQueryRuntime interface {
	RewriteQuerySQL(sqltype.Value, string, *sqltype.Descriptor) (sqltype.Value, error)
}

type ftsQuery struct {
	expr.Info
	Plan sqltype.FTSQueryPlan
	Args [3]expr.Expr
}

func newFTSQuery(info expr.Info, operation sqltype.FTSQueryFunction, args [3]expr.Expr) (ftsQuery, error) {
	if operation.Name() == "" {
		return ftsQuery{}, fmt.Errorf("invalid query function")
	}
	var usages [3]sqltype.Usage
	for i, arg := range args {
		if i >= operation.Arity() {
			if arg != nil {
				return ftsQuery{}, fmt.Errorf("extra query function operand")
			}
			continue
		}
		if arg == nil {
			return ftsQuery{}, fmt.Errorf("missing query function operand")
		}
		usages[i] = arg.ResultUsage()
	}
	p, err := sqltype.BindFTSQuery(operation, info.Usage, usages)
	return ftsQuery{info, p, args}, err
}
func (e ftsQuery) Eval(c expr.Context) (sqltype.Value, error) {
	ctx, err := evaluationContext(c)
	if err != nil {
		return sqltype.Value{}, err
	}
	for _, arg := range e.Children() {
		if c.FunctionLiteralNull(arg) {
			return sqltype.Null(e.Usage.Type), nil
		}
	}
	var values [3]sqltype.Value
	for i, arg := range e.Children() {
		values[i], err = arg.Eval(c)
		if err != nil {
			return sqltype.Value{}, err
		}
	}
	if e.Plan.Operation() != sqltype.FTSRewriteSQL {
		return e.Plan.Evaluate(ctx, values)
	}
	if err := e.Plan.ValidateValues(values); err != nil {
		return sqltype.Value{}, err
	}
	if values[0].IsNull() || values[1].IsNull() {
		return sqltype.Null(e.Usage.Type), nil
	}
	empty, err := values[0].EmptyTSQuery()
	if err != nil {
		return sqltype.Value{}, err
	}
	if empty {
		return values[0], nil
	}
	text, err := values[1].Text()
	if err != nil {
		return sqltype.Value{}, err
	}
	runtime, ok := c.FunctionHost().(FTSQueryRuntime)
	if !ok {
		return sqltype.Value{}, errors.New("stuntgres: ts_rewrite lacks statement authority")
	}
	return runtime.RewriteQuerySQL(values[0], text, e.Usage.Type)
}
func (e ftsQuery) Children() []expr.Expr { return e.Args[:e.Plan.Operation().Arity()] }
func (e ftsQuery) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := checkChildren("FTSQuery", children, e.Plan.Operation().Arity()); err != nil {
		return nil, err
	}
	var args [3]expr.Expr
	copy(args[:], children)
	return rebuilt(newFTSQuery(info, e.Plan.Operation(), args))
}
func (e ftsQuery) Validate() error {
	next, err := newFTSQuery(e.Info, e.Plan.Operation(), e.Args)
	if err != nil || next.Plan != e.Plan {
		return fmt.Errorf("invalid stored query function provider")
	}
	return nil
}
func (e ftsQuery) ValidateStoredProvider() error { return e.Validate() }
func (e ftsQuery) IntrinsicVolatility() expr.Volatility {
	if e.Plan.Operation() == sqltype.FTSRewriteSQL {
		return expr.Volatile
	}
	return expr.Immutable
}
func (e ftsQuery) PreflightFold() expr.Preflight {
	if e.Plan.Operation() == sqltype.FTSRewriteSQL {
		return expr.PreflightChildren
	}
	return expr.PreflightNullOrEvaluate
}
func (e ftsQuery) LooksLikeFunction() bool { return true }
func (e ftsQuery) Render() (expr.Rendering, error) {
	if err := e.Validate(); err != nil {
		return expr.Rendering{}, err
	}
	spec := callRendering("FTS query "+e.Plan.Operation().Name(), e.Children(), e.Plan.Operation().Name(), e.Children())
	spec.Namespace = "pg_catalog"
	spec.Replay.QuoteNamespace = true
	spec.Replay.Validate = e.Validate
	return spec, nil
}
func (e ftsQuery) SameGroup(other expr.Expr, same func(expr.Expr, expr.Expr) bool, definition bool) bool {
	o, ok := other.(ftsQuery)
	if !ok || e.Plan != o.Plan {
		return false
	}
	for i, arg := range e.Children() {
		if !same(arg, o.Args[i]) {
			return false
		}
	}
	return true
}
func (e ftsQuery) Substitute(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := checkChildren("FTSQuery", children, e.Plan.Operation().Arity()); err != nil {
		return nil, err
	}
	e.Info = info
	copy(e.Args[:], children)
	return e, nil
}
func (ftsQuery) ClosureTransparent() {}
func (e ftsQuery) Capture(kind expr.CaptureKind) (expr.CaptureOperands, bool, error) {
	if kind != expr.CaptureFunction {
		return expr.CaptureOperands{}, false, nil
	}
	return expr.CaptureOperands{Count: e.Plan.Operation().Arity(), Indexed: true}, true, nil
}
func (e ftsQuery) CaptureOperand(written int) (expr.Expr, error) {
	if written < 0 || written >= e.Plan.Operation().Arity() || e.Args[written] == nil {
		return nil, fmt.Errorf("invalid query function capture operand")
	}
	return e.Args[written], nil
}

var _ expr.Composite = ftsQuery{}
var _ expr.Renderable = ftsQuery{}
