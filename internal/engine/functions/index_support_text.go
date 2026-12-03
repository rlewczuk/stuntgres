package functions

import (
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/sqltype"
)

// textIndexHash executes the scalar hashtext declaration. The input's
// collation and indeterminacy travel with the child across remapping.
type textIndexHash struct {
	expr.Info
	Args [1]expr.Expr
}

func newTextIndexHash(info expr.Info, arg expr.Expr) (textIndexHash, error) {
	node := textIndexHash{Info: info, Args: [1]expr.Expr{arg}}
	return node, node.ValidateStoredProvider()
}

func (e textIndexHash) Eval(c expr.Context) (sqltype.Value, error) {
	ctx, err := evaluationContext(c)
	if err != nil {
		return sqltype.Value{}, err
	}
	arg := e.Args[0]
	if c.FunctionLiteralNull(arg) {
		return sqltype.Null(e.Usage.Type), nil
	}
	value, err := arg.Eval(c)
	if err != nil {
		return sqltype.Value{}, err
	}
	values := [1]sqltype.Value{value}
	body, err := e.EnterRoutine(c, values[:])
	if err != nil {
		return sqltype.Value{}, err
	}
	defer body.Leave()
	return sqltype.HashTextInt4(ctx, e.Usage.Type, value, arg.ResultUsage().Collation, arg.CollationIndeterminate())
}

func (e textIndexHash) Children() []expr.Expr { return e.Args[:] }
func (e textIndexHash) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := checkChildren("TextIndexHash", children, len(e.Args)); err != nil {
		return nil, err
	}
	return rebuilt(newTextIndexHash(info, children[0]))
}

func (e textIndexHash) ValidateStoredProvider() error {
	if e.Usage.Type == nil || e.Usage.Type.ID() != sqltype.Int4 || e.Args[0] == nil {
		return fmt.Errorf("stuntgres: invalid hashtext declaration")
	}
	input := e.Args[0].ResultUsage()
	if input.Type == nil || input.Type.ID() != sqltype.Text || !input.Collation.Valid() {
		return fmt.Errorf("stuntgres: invalid hashtext operand usage")
	}
	return nil
}

func (e textIndexHash) IntrinsicVolatility() expr.Volatility { return expr.Immutable }
func (e textIndexHash) StrictNull() expr.Strict              { return expr.StrictAfter }
func (e textIndexHash) PreflightFold() expr.Preflight        { return expr.PreflightNullOrEvaluate }
func (e textIndexHash) ClosureTransparent()                  {}

func (e textIndexHash) Render() (expr.Rendering, error) {
	spec := callRendering("TextIndexHash", e.Args[:], "hashtext", e.Args[:])
	spec.Namespace = "pg_catalog"
	spec.Replay.QuoteNamespace = true
	spec.Replay.Validate = e.ValidateStoredProvider
	return spec, nil
}

func (e textIndexHash) SameGroup(other expr.Expr, same func(expr.Expr, expr.Expr) bool, _ bool) bool {
	o, ok := other.(textIndexHash)
	return ok && same(e.Args[0], o.Args[0])
}

func (e textIndexHash) Written(kind expr.WrittenKind) (expr.WrittenOperands, bool, error) {
	if kind != expr.WrittenFunction {
		return expr.WrittenOperands{}, false, nil
	}
	return expr.WrittenOperands{Inline: [2]expr.Expr{e.Args[0]}, Count: 1}, true, nil
}
