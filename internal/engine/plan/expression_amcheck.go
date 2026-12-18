package plan

import (
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// InstalledAmcheckExpr retains the selected declaration across all expression
// transports. No relation data or elevated authority is retained by analysis.
type InstalledAmcheckExpr struct {
	functions.Amcheck
	RoutineCapture
}

func (n InstalledAmcheckExpr) ReferenceOperands() expr.ReferenceOperands {
	return expr.ReferenceOperands{Args: n.Args, Count: len(n.Args), Variadic: true}
}

func (n InstalledAmcheckExpr) Rereference(operands expr.ReferenceOperands, reference ids.ObjectRef, err error) (expr.Expr, error) {
	n.Args = operands.Args
	n.Ref = reference
	return n, err
}

func (n InstalledAmcheckExpr) Eval(ctx expr.Context) (sqltype.Value, error) {
	runtime, ok := installedRuntimeOf(ctx)
	if !ok {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing installed amcheck runtime")
	}
	return runtime.Amcheck().EvalAmcheck(n)
}

func (InstalledAmcheckExpr) SourceAllowed() (bool, bool) { return true, false }

func (n InstalledAmcheckExpr) OpenSource(ctx expr.Context) (expr.SourceCursor, error) {
	return expr.EvaluatedSource(n.Eval(ctx))
}
func (n InstalledAmcheckExpr) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	call, err := n.Amcheck.Rebuild(info, children)
	if err != nil {
		return nil, err
	}
	n.Amcheck = call.(functions.Amcheck)
	return n, nil
}

func (InstalledAmcheckExpr) InstalledKind() InstalledKind { return InstalledKindAmcheck }
