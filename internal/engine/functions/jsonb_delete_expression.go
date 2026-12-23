package functions

import (
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/sqltype"
)

// JSONBDelete is a jsonb_delete call. It evaluates the plan of the jsonb `-`
// operator, so the function and the operator cannot differ. Args, Labels and
// Variadic retain the written call for persistent replay; the child slice is
// immutable.
type JSONBDelete struct {
	expr.Info
	Plan     sqltype.BinaryPlan
	Args     []expr.Expr
	Labels   []string
	Variadic bool
}

// Expanded reports keys written as separate arguments of the variadic
// declaration, which evaluation collects into its text[] formal.
func (e JSONBDelete) Expanded() bool { return !e.Variadic && len(e.Args) > 2 }

func (e JSONBDelete) Eval(c expr.Context) (sqltype.Value, error) {
	ctx, err := evaluationContext(c)
	if err != nil {
		return sqltype.Value{}, err
	}
	values := make([]sqltype.Value, len(e.Args))
	for i, arg := range e.Args {
		values[i], err = arg.Eval(c)
		if err != nil {
			return sqltype.Value{}, err
		}
	}
	if !e.Expanded() {
		return e.Plan.Evaluate(ctx, values...)
	}
	// A NULL key is an array element, not a NULL argument.
	keys, err := sqltype.ConstructArray(ctx, e.Plan.ArgumentUsage(1).Type, values[1:], false)
	if err != nil {
		return sqltype.Value{}, err
	}
	return e.Plan.Evaluate(ctx, values[0], keys)
}

func (e JSONBDelete) Reconstruct(info expr.Info, args []expr.Expr) (JSONBDelete, error) {
	if len(args) < 2 || len(args) > 100 || e.Variadic && len(args) != 2 {
		return e, fmt.Errorf("invalid JSONB deletion arity")
	}
	next := e
	next.Info, next.Args = info, args
	key := args[1].ResultUsage()
	if next.Expanded() {
		key = e.Plan.ArgumentUsage(1)
		for _, arg := range args[1:] {
			u := arg.ResultUsage()
			if !key.Type.IsArray() || u.Type != key.Type.Element() || u.Typmod != -1 {
				return e, fmt.Errorf("inconsistent JSONB deletion key usage")
			}
		}
	} else if !e.Variadic && key.Type != nil && key.Type.IsArray() {
		return e, fmt.Errorf("JSONB deletion key array without VARIADIC")
	}
	plan, err := sqltype.BindBinary("-", info.Usage, args[0].ResultUsage(), key)
	if err != nil {
		return e, err
	}
	next.Plan = plan
	return next, nil
}

var _ expr.Retaggable = JSONBDelete{}

// Retag implements expr.Retaggable. Expanded keys have no array child, so the
// plan's array formal is retagged here before the node is rebuilt.
func (e JSONBDelete) Retag(info expr.Info, children []expr.Expr, changed bool, env expr.Retag) (expr.Expr, bool, error) {
	if !changed {
		return e, false, nil
	}
	if e.Expanded() {
		keys := e.Plan.ArgumentUsage(1)
		keys.Type = env.Type(keys.Type)
		plan, err := sqltype.BindBinary("-", info.Usage, info.Usage, keys)
		if err != nil {
			return nil, false, err
		}
		e.Plan = plan
	}
	node, err := e.Reconstruct(info, children)
	return retagged(node, true, err)
}

// JSONBDelete implements expr.Composite.
var _ expr.Composite = JSONBDelete{}

func (e JSONBDelete) Children() []expr.Expr { return e.Args }
func (e JSONBDelete) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := checkChildren("JSONBDelete", children, len(e.Args)); err != nil {
		return nil, err
	}
	return rebuilt(e.Reconstruct(info, children))
}

func (e JSONBDelete) Validate() error {
	next, err := e.Reconstruct(e.Info, e.Args)
	if err != nil {
		return err
	}
	if next.Plan != e.Plan || len(e.Labels) != 0 && len(e.Labels) != len(e.Args) {
		return fmt.Errorf("invalid JSONB deletion node")
	}
	// A label names a formal of the text[] declaration.
	for i, label := range e.Labels {
		if !variadicPathLabel(i, label, e.Variadic) || label != "" && !e.Args[1].ResultUsage().Type.IsArray() {
			return fmt.Errorf("invalid JSONB deletion label")
		}
	}
	return nil
}

func (e JSONBDelete) IntrinsicVolatility() expr.Volatility { return expr.Immutable }

func (e JSONBDelete) ValidateStoredProvider() error { return nil }

var _ expr.Renderable = JSONBDelete{}

// Render implements expr.Renderable.
func (e JSONBDelete) Render() (expr.Rendering, error) {
	if err := e.Validate(); err != nil {
		return expr.Rendering{}, err
	}
	spec := writtenCall("JSONB deletion", e.Args, "jsonb_delete", renderArgs(e.Args), e.Variadic)
	if len(e.Labels) > 0 {
		for i := range spec.Args {
			spec.Args[i].Label = e.Labels[i]
		}
	}
	return spec, nil
}

// SameGroup implements expr.GroupIdentity.
func (e JSONBDelete) SameGroup(other expr.Expr, same func(a, b expr.Expr) bool, definition bool) bool {
	o, ok := other.(JSONBDelete)
	if !ok || e.Plan != o.Plan || e.Variadic != o.Variadic || len(e.Args) != len(o.Args) {
		return false
	}
	for i, arg := range e.Args {
		if !same(arg, o.Args[i]) {
			return false
		}
	}
	return true
}

// Substitute implements expr.Substitutable.
func (e JSONBDelete) Substitute(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := checkChildren("JSONBDelete", children, len(e.Args)); err != nil {
		return nil, err
	}
	e.Info, e.Args = info, children
	return e, nil
}

// ClosureTransparent implements expr.ClosureTransparent.
func (e JSONBDelete) ClosureTransparent() {}

func (e JSONBDelete) Written(kind expr.WrittenKind) (expr.WrittenOperands, bool, error) {
	if kind != expr.WrittenFunction {
		return expr.WrittenOperands{}, false, nil
	}
	args := e.Children()
	return expr.WrittenOperands{Args: args, Count: len(args)}, true, nil
}
