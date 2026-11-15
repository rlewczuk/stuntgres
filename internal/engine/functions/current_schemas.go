package functions

import (
	"errors"
	"fmt"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// currentSchemas contains only the BOOL recipe; path caches and pending-TEMP
// staging belong to the executing session inquiry runtime.
type currentSchemas struct {
	expr.Info
	Arg expr.Expr
}

func (currentSchemas) ResultNullability(expr.ResultSite) (bool, bool) { return true, true }
func (n currentSchemas) Eval(c expr.Context) (sqltype.Value, error) {
	value, err := n.Arg.Eval(c)
	if err != nil {
		return sqltype.Value{}, err
	}
	if value.IsNull() {
		return sqltype.Null(n.Usage.Type), nil
	}
	implicit, err := value.Boolean()
	if err != nil {
		return sqltype.Value{}, err
	}
	runtime, ok := c.FunctionHost().(SessionInquiryRuntime)
	if !ok {
		return sqltype.Value{}, errors.New("stuntgres: current_schemas lacks statement authority")
	}
	return runtime.CurrentSchemas(implicit, n.Usage.Type)
}
func bindCurrentSchemas(b Binder, raw parser.FunctionExpr) (expr.Expr, error) {
	visible, err := b.BuiltinVisible(raw.Name)
	if err != nil {
		return nil, err
	}
	if !visible || len(raw.Args) != 1 || raw.Variadic {
		return nil, b.CallSignatureError(raw)
	}
	arg, err := b.CoerceArgument(Argument{Raw: raw.Args[0]}, CoercionRequest{Intent: DirectFormalArgument, Target: b.Type(sqltype.Bool).Usage()})
	if err != nil {
		if d, ok := err.(*sqlstate.Error); ok && (d.Code == "42804" || d.Code == "42846") {
			return nil, b.CallSignatureError(raw)
		}
		return nil, err
	}
	p := arg.Properties()
	p.Volatility = max(p.Volatility, expr.Stable)
	info, err := b.BuiltinRoutineInfo(b.Info(b.Type(sqltype.NameArray).Usage(), raw.Pos, p), CatalogRoutineProvider, "current_schemas", sqltype.Bool)
	if err != nil {
		return nil, err
	}
	return currentSchemas{info, arg}, nil
}
func (n currentSchemas) Children() []expr.Expr { return []expr.Expr{n.Arg} }
func (n currentSchemas) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := checkChildren("current_schemas", children, 1); err != nil {
		return nil, err
	}
	n.Info, n.Arg = info, children[0]
	return n, nil
}

// Keep the historical analyzed-property fallback, including eliminated arms.
func (n currentSchemas) IntrinsicVolatility() expr.Volatility { return n.Property.Volatility }
func (currentSchemas) PlanningFold() expr.Fold                { return expr.FoldNever }
func (currentSchemas) PreflightFold() expr.Preflight          { return expr.PreflightChildren }
func (currentSchemas) LooksLikeFunction() bool                { return true }
func (n currentSchemas) SameGroup(other expr.Expr, same func(expr.Expr, expr.Expr) bool, definition bool) bool {
	o, ok := other.(currentSchemas)
	return ok && same(n.Arg, o.Arg)
}
func (n currentSchemas) Render() (expr.Rendering, error) {
	if n.Arg == nil || n.Arg.ResultUsage().Type == nil || n.Arg.ResultUsage().Type.ID() != sqltype.Bool || n.Usage.Type == nil || n.Usage.Type.ID() != sqltype.NameArray {
		return expr.Rendering{}, fmt.Errorf("stuntgres: invalid stored current_schemas signature")
	}
	return expr.Rendering{Tree: "CurrentSchemas", Inputs: n.Children(), Form: expr.FormCall, Name: "current_schemas", Args: []expr.RenderArg{{Expr: n.Arg}}}, nil
}
func (n currentSchemas) Written(kind expr.WrittenKind) (expr.WrittenOperands, bool, error) {
	if kind != expr.WrittenFunction {
		return expr.WrittenOperands{}, false, nil
	}
	return expr.WrittenOperands{Count: 1, Inline: [2]expr.Expr{n.Arg}}, true, nil
}
