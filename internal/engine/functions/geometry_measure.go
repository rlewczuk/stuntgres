package functions

import (
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/sqltype"
)

// geometryMeasure carries the selected typed plan and builtin routine identity.
type geometryMeasure struct {
	expr.Info
	Plan      sqltype.GeometryMeasurePlan
	Args      [2]expr.Expr
	Namespace string
}

func newGeometryMeasure(info expr.Info, op sqltype.GeometryMeasure, args [2]expr.Expr, namespace string) (geometryMeasure, error) {
	if op.Name() == "" || missingArgument(args[:op.Arity()]) || op.Arity() == 1 && args[1] != nil {
		return geometryMeasure{}, fmt.Errorf("stuntgres: invalid geometry measurement operands")
	}
	var usages [2]sqltype.Usage
	for i := range op.Arity() {
		usages[i] = args[i].ResultUsage()
	}
	p, err := sqltype.BindGeometryMeasure(op, info.Usage, usages)
	return geometryMeasure{info, p, args, namespace}, err
}
func (e geometryMeasure) Children() []expr.Expr { return e.Args[:e.Plan.Operation().Arity()] }
func (e geometryMeasure) Eval(c expr.Context) (sqltype.Value, error) {
	ctx, err := evaluationContext(c)
	if err != nil {
		return sqltype.Value{}, err
	}
	for _, arg := range e.Children() {
		if c.FunctionLiteralNull(arg) {
			return sqltype.Null(e.Usage.Type), nil
		}
	}
	var values [2]sqltype.Value
	for i, arg := range e.Children() {
		values[i], err = arg.Eval(c)
		if err != nil {
			return sqltype.Value{}, err
		}
	}
	return e.Plan.Evaluate(ctx, values)
}
func (e geometryMeasure) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := checkChildren("GeometryMeasure", children, len(e.Children())); err != nil {
		return nil, err
	}
	var args [2]expr.Expr
	copy(args[:], children)
	return rebuilt(newGeometryMeasure(info, e.Plan.Operation(), args, e.Namespace))
}
func (e geometryMeasure) Substitute(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := checkChildren("GeometryMeasure", children, len(e.Children())); err != nil {
		return nil, err
	}
	e.Info = info
	copy(e.Args[:], children)
	return e, nil
}
func (e geometryMeasure) Validate() error {
	n, err := newGeometryMeasure(e.Info, e.Plan.Operation(), e.Args, e.Namespace)
	if err != nil || n.Plan != e.Plan {
		return fmt.Errorf("stuntgres: invalid stored geometry measurement")
	}
	return nil
}
func (e geometryMeasure) ValidateStoredProvider() error        { return e.Validate() }
func (e geometryMeasure) IntrinsicVolatility() expr.Volatility { return expr.Immutable }
func (e geometryMeasure) LooksLikeFunction() bool              { return true }
func (e geometryMeasure) ClosureTransparent()                  {}
func (e geometryMeasure) Written(kind expr.WrittenKind) (expr.WrittenOperands, bool, error) {
	if kind != expr.WrittenFunction {
		return expr.WrittenOperands{}, false, nil
	}
	return expr.WrittenOperands{Inline: e.Args, Count: len(e.Children())}, true, nil
}
func (e geometryMeasure) SameGroup(other expr.Expr, same func(expr.Expr, expr.Expr) bool, definition bool) bool {
	o, ok := other.(geometryMeasure)
	if !ok || e.Plan != o.Plan || e.Namespace != o.Namespace {
		return false
	}
	for i, arg := range e.Children() {
		if !same(arg, o.Args[i]) {
			return false
		}
	}
	return true
}
func (e geometryMeasure) Render() (expr.Rendering, error) {
	spec := callRendering("GeometryMeasure "+e.Plan.Operation().Name()+" namespace "+e.Namespace, e.Children(), e.Plan.Operation().Name(), e.Children())
	transportArgs(spec.Args, expr.TransportLiteral)
	spec.Namespace = e.Namespace
	spec.Replay.QuoteNamespace = true
	spec.Replay.Validate = e.Validate
	return spec, nil
}

var _ expr.Composite = geometryMeasure{}
var _ expr.Renderable = geometryMeasure{}
