package plan

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// InstalledCubeSpatialExpr retains the exact installed routine through every
// reconstruction; the selected-operator wrapper separately owns operator syntax.
type InstalledCubeSpatialExpr struct {
	functions.CubeSpatial
	Procedure *catalog.Procedure
	Ref       ids.ObjectRef
}

func (n InstalledCubeSpatialExpr) ObjectReference() ids.ObjectRef { return n.Ref }

func (n InstalledCubeSpatialExpr) ReferenceOperands() expr.ReferenceOperands {
	return expr.ReferenceOperands{Count: 2, Inline: [8]expr.Expr{n.Args[0], n.Args[1]}}
}

func (n InstalledCubeSpatialExpr) Rereference(operands expr.ReferenceOperands, reference ids.ObjectRef, err error) (expr.Expr, error) {
	n.Args = [2]expr.Expr{operands.Inline[0], operands.Inline[1]}
	n.Ref = reference
	if err == nil {
		n.CubeSpatial, err = functions.NewCubeSpatial(n.Info, n.Plan.Operation(), n.Args)
	}
	return n, err
}

func (e InstalledCubeSpatialExpr) Eval(c expr.Context) (sqltype.Value, error) {
	runtime, err := nodeRuntimeOf(c)
	if err != nil {
		return sqltype.Value{}, err
	}
	return runtime.EvalInstalledCubeSpatial(e)
}
func (e InstalledCubeSpatialExpr) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	n, err := e.CubeSpatial.Rebuild(info, children)
	if err != nil {
		return nil, err
	}
	e.CubeSpatial = n.(functions.CubeSpatial)
	return e, nil
}
func (e InstalledCubeSpatialExpr) SameGroup(other expr.Expr, same func(a, b expr.Expr) bool, definition bool) bool {
	o, ok := other.(InstalledCubeSpatialExpr)
	return ok && e.Procedure == o.Procedure && e.Ref == o.Ref && e.CubeSpatial.SameGroup(o.CubeSpatial, same, definition)
}
