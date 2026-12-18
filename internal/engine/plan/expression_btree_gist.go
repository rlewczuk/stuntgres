package plan

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// InstalledBtreeGiSTExpr retains the scalar routine's identity separately
// from the operator spelling and identity, if the call was written infix.
type InstalledBtreeGiSTExpr struct {
	expr.Info
	Ref  ids.ObjectRef
	Args [2]expr.Expr
}

func (e InstalledBtreeGiSTExpr) arity() int {
	if e.Args[1] == nil {
		return 1
	}
	return 2
}

func (e InstalledBtreeGiSTExpr) Children() []expr.Expr          { return e.Args[:e.arity()] }
func (InstalledBtreeGiSTExpr) LooksLikeFunction() bool          { return false }
func (e InstalledBtreeGiSTExpr) ObjectReference() ids.ObjectRef { return e.Ref }

func (e InstalledBtreeGiSTExpr) IntrinsicVolatility() expr.Volatility {
	if p, ok := e.RoutineReference.(*catalog.Procedure); ok && p != nil {
		return p.Volatility
	}
	return expr.Volatile
}

func (e InstalledBtreeGiSTExpr) ReferenceOperands() expr.ReferenceOperands {
	return expr.ReferenceOperands{Count: e.arity(), Inline: [8]expr.Expr{e.Args[0], e.Args[1]}}
}

func (e InstalledBtreeGiSTExpr) Rereference(operands expr.ReferenceOperands, ref ids.ObjectRef, err error) (expr.Expr, error) {
	if err != nil {
		return nil, err
	}
	if operands.Count != e.arity() {
		return nil, fmt.Errorf("stuntgres: invalid btree_gist scalar reference operands")
	}
	e.Ref = ref
	return e.Rebuild(e.Info, operands.Inline[:operands.Count])
}

func (e InstalledBtreeGiSTExpr) Eval(c expr.Context) (sqltype.Value, error) {
	runtime, err := nodeRuntimeOf(c)
	if err != nil {
		return sqltype.Value{}, err
	}
	return runtime.Installed().BtreeGiST().EvalInstalledBtreeGiST(e)
}

func (e InstalledBtreeGiSTExpr) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if len(children) != e.arity() {
		return nil, fmt.Errorf("stuntgres: invalid btree_gist scalar reconstruction")
	}
	for i, child := range children {
		if child == nil {
			return nil, fmt.Errorf("stuntgres: missing btree_gist scalar operand")
		}
		e.Args[i] = child
	}
	e.Info = info
	return e, nil
}

func (e InstalledBtreeGiSTExpr) SameGroup(other expr.Expr, same func(expr.Expr, expr.Expr) bool, _ bool) bool {
	o, ok := other.(InstalledBtreeGiSTExpr)
	return ok && e.Ref == o.Ref && e.RoutineReference == o.RoutineReference && e.arity() == o.arity() &&
		same(e.Args[0], o.Args[0]) && (e.Args[1] == nil || same(e.Args[1], o.Args[1]))
}

func (InstalledBtreeGiSTExpr) ClosureTransparent() {}

func (e InstalledBtreeGiSTExpr) Written(kind expr.WrittenKind) (expr.WrittenOperands, bool, error) {
	if kind != expr.WrittenFunction {
		return expr.WrittenOperands{}, false, nil
	}
	return expr.WrittenOperands{Inline: e.Args, Count: e.arity(), SelectedImplicit: true}, true, nil
}

func (InstalledBtreeGiSTExpr) InstalledKind() InstalledKind { return InstalledKindBtreeGiST }
