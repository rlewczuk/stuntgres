package plan

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// InstalledSegIntervalExpr retains the exact installed routine through every
// reconstruction; the selected-operator wrapper separately owns operator syntax.
type InstalledSegIntervalExpr struct {
	functions.SegInterval
	Procedure *catalog.Procedure
	Ref       ids.ObjectRef
}

func (n InstalledSegIntervalExpr) ObjectReference() ids.ObjectRef { return n.Ref }

func (n InstalledSegIntervalExpr) ReferenceOperands() expr.ReferenceOperands {
	return expr.ReferenceOperands{Count: 2, Inline: [8]expr.Expr{n.Args[0], n.Args[1]}}
}

func (n InstalledSegIntervalExpr) Rereference(operands expr.ReferenceOperands, reference ids.ObjectRef, err error) (expr.Expr, error) {
	n.Args = [2]expr.Expr{operands.Inline[0], operands.Inline[1]}
	n.Ref = reference
	if err == nil {
		n.SegInterval, err = functions.NewSegInterval(n.Info, n.Plan.Operation(), n.Args)
	}
	return n, err
}

func (e InstalledSegIntervalExpr) Eval(c expr.Context) (sqltype.Value, error) {
	runtime, err := nodeRuntimeOf(c)
	if err != nil {
		return sqltype.Value{}, err
	}
	return runtime.EvalInstalledSegInterval(e)
}
func (e InstalledSegIntervalExpr) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	n, err := e.SegInterval.Rebuild(info, children)
	if err != nil {
		return nil, err
	}
	e.SegInterval = n.(functions.SegInterval)
	return e, nil
}
func (e InstalledSegIntervalExpr) SameGroup(other expr.Expr, same func(a, b expr.Expr) bool, definition bool) bool {
	o, ok := other.(InstalledSegIntervalExpr)
	return ok && e.Procedure == o.Procedure && e.Ref == o.Ref && e.SegInterval.SameGroup(o.SegInterval, same, definition)
}
