package functions

import (
	"fmt"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/sqltype"
)

// UUIDSend is a strict immutable unary scalar returning the 16-byte
// PostgreSQL network-order representation of a UUID.
type UUIDSend struct {
	expr.Info
	Arg expr.Expr
}

func NewUUIDSend(info expr.Info, arg expr.Expr) (UUIDSend, error) {
	e := UUIDSend{Info: info, Arg: arg}
	return e, e.Validate()
}

func (e UUIDSend) Validate() error {
	if any(e.Arg) == nil || !e.Usage.Valid() || e.Usage.Type.ID() != sqltype.Bytea || e.Usage != e.Usage.Type.Usage() {
		return fmt.Errorf("stuntgres: invalid stored UUID send provider")
	}
	u := e.Arg.ResultUsage()
	if !u.Valid() || u.Type.ID() != sqltype.UUID || u != u.Type.Usage() {
		return fmt.Errorf("stuntgres: invalid stored UUID send argument")
	}
	return nil
}

func (e UUIDSend) Reconstruct(info expr.Info, arg expr.Expr) (UUIDSend, error) {
	return NewUUIDSend(info, arg)
}

// UUIDSend implements expr.Composite.
var _ expr.Composite = UUIDSend{}

func (e UUIDSend) Children() []expr.Expr { return []expr.Expr{e.Arg} }
func (e UUIDSend) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := checkChildren("UUIDSend", children, 1); err != nil {
		return nil, err
	}
	return rebuilt(e.Reconstruct(info, children[0]))
}

func (e UUIDSend) Eval(c expr.Context) (sqltype.Value, error) {
	ctx, err := evaluationContext(c)
	if err != nil {
		return sqltype.Value{}, err
	}
	if c.FunctionLiteralNull(e.Arg) {
		return sqltype.Null(e.Usage.Type), nil
	}
	v, err := e.Arg.Eval(c)
	if err != nil {
		return sqltype.Value{}, err
	}
	if v.IsNull() {
		return sqltype.Null(e.Usage.Type), nil
	}
	if err := ctx.Err(); err != nil {
		return sqltype.Value{}, err
	}
	u, err := v.UUID()
	if err != nil {
		return sqltype.Value{}, err
	}
	return sqltype.Binary(e.Usage.Type, string(u[:]))
}

func (e UUIDSend) StrictNull() expr.Strict              { return expr.StrictAfter }
func (e UUIDSend) IntrinsicVolatility() expr.Volatility { return expr.Immutable }

var _ expr.Renderable = UUIDSend{}

// Render implements expr.Renderable.
func (e UUIDSend) Render() (expr.Rendering, error) {
	args := []expr.Expr{e.Arg}
	spec := callRendering("UUIDSend", args, "uuid_send", args)
	spec.Replay.Validate = e.Validate
	return spec, nil
}

// SameGroup implements expr.GroupIdentity.
func (e UUIDSend) SameGroup(other expr.Expr, same func(a, b expr.Expr) bool, definition bool) bool {
	o, ok := other.(UUIDSend)
	return ok && same(e.Arg, o.Arg)
}

// Substitute implements expr.Substitutable.
func (e UUIDSend) Substitute(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := checkChildren("UUIDSend", children, 1); err != nil {
		return nil, err
	}
	e.Info, e.Arg = info, children[0]
	return e, nil
}

// ClosureTransparent implements expr.ClosureTransparent.
func (e UUIDSend) ClosureTransparent() {}

func (e UUIDSend) Written(kind expr.WrittenKind) (expr.WrittenOperands, bool, error) {
	if kind != expr.WrittenFunction {
		return expr.WrittenOperands{}, false, nil
	}
	return expr.WrittenOperands{Inline: [2]expr.Expr{e.Arg}, Count: 1}, true, nil
}
