package plan

import (
	"errors"
	"fmt"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

type InstalledVerifyHeapamExpr struct {
	functions.VerifyHeapam
	Procedure *catalog.Procedure
	Ref       ids.ObjectRef
}

func (n InstalledVerifyHeapamExpr) ObjectReference() ids.ObjectRef { return n.Ref }

func (n InstalledVerifyHeapamExpr) ReferenceOperands() expr.ReferenceOperands {
	operands := expr.ReferenceOperands{Count: len(n.Args)}
	for i, arg := range n.Args {
		operands.Inline[i] = arg
	}
	return operands
}

func (n InstalledVerifyHeapamExpr) Rereference(operands expr.ReferenceOperands, reference ids.ObjectRef, err error) (expr.Expr, error) {
	for i := range operands.Count {
		n.Args[i] = operands.Inline[i]
	}
	n.Ref = reference
	return n, err
}

func (n InstalledVerifyHeapamExpr) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if info.RoutineReference != n.Procedure {
		return nil, fmt.Errorf("stuntgres: verify_heapam lost installed identity")
	}
	next, err := n.VerifyHeapam.Rebuild(info, children)
	if err != nil {
		return nil, err
	}
	n.VerifyHeapam = next.(functions.VerifyHeapam)
	return n, nil
}
func (n InstalledVerifyHeapamExpr) OpenSource(ctx expr.Context) (expr.SourceCursor, error) {
	if err := ctx.FunctionPrologue(); err != nil {
		return expr.SourceCursor{}, err
	}
	runtime, ok := ctx.FunctionHost().(interface {
		ValidateVerifyHeapam(InstalledVerifyHeapamExpr) error
	})
	if !ok {
		return expr.SourceCursor{}, errors.New("stuntgres: verify_heapam lacks statement scope")
	}
	if err := runtime.ValidateVerifyHeapam(n); err != nil {
		return expr.SourceCursor{}, err
	}
	return n.VerifyHeapam.OpenSource(ctx)
}
func (n InstalledVerifyHeapamExpr) SameSourceOccurrence(other expr.Expr) bool {
	o, ok := other.(InstalledVerifyHeapamExpr)
	return ok && n.Ref == o.Ref && n.Procedure == o.Procedure && sqltype.SameRecordUsage(n.ResultUsage(), o.ResultUsage())
}
func (n InstalledVerifyHeapamExpr) SameGroup(other expr.Expr, same func(expr.Expr, expr.Expr) bool, definition bool) bool {
	o, ok := other.(InstalledVerifyHeapamExpr)
	if !ok || n.Ref != o.Ref || n.Procedure != o.Procedure {
		return false
	}
	for i, arg := range n.Args {
		if !same(arg, o.Args[i]) {
			return false
		}
	}
	return true
}
