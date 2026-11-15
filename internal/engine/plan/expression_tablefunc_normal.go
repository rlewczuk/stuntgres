package plan

import (
	"errors"
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
)

// InstalledTablefuncNormalExpr keeps executable authority separate from labels.
type InstalledTablefuncNormalExpr struct {
	functions.TablefuncNormal
	Procedure *catalog.Procedure
	Ref       ids.ObjectRef
}

func (n InstalledTablefuncNormalExpr) ObjectReference() ids.ObjectRef { return n.Ref }

func (n InstalledTablefuncNormalExpr) ReferenceOperands() expr.ReferenceOperands {
	operands := expr.ReferenceOperands{Count: len(n.Args)}
	for i, arg := range n.Args {
		operands.Inline[i] = arg
	}
	return operands
}

func (n InstalledTablefuncNormalExpr) Rereference(operands expr.ReferenceOperands, reference ids.ObjectRef, err error) (expr.Expr, error) {
	for i := range operands.Count {
		n.Args[i] = operands.Inline[i]
	}
	n.Ref = reference
	return n, err
}

func (n InstalledTablefuncNormalExpr) ScalarSourceOutName() string { return n.Procedure.Name() }
func (n InstalledTablefuncNormalExpr) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if info.RoutineReference != n.Procedure {
		return nil, fmt.Errorf("stuntgres: normal_rand lost installed identity")
	}
	next, err := n.TablefuncNormal.Rebuild(info, children)
	if err != nil {
		return nil, err
	}
	n.TablefuncNormal = next.(functions.TablefuncNormal)
	return n, nil
}
func (n InstalledTablefuncNormalExpr) OpenSource(ctx expr.Context) (expr.SourceCursor, error) {
	if err := ctx.FunctionPrologue(); err != nil {
		return expr.SourceCursor{}, err
	}
	runtime, ok := ctx.FunctionHost().(interface {
		ValidateTablefuncNormal(InstalledTablefuncNormalExpr) error
	})
	if !ok {
		return expr.SourceCursor{}, errors.New("stuntgres: normal_rand lacks statement scope")
	}
	if err := runtime.ValidateTablefuncNormal(n); err != nil {
		return expr.SourceCursor{}, err
	}
	return n.TablefuncNormal.OpenSource(ctx)
}
func (n InstalledTablefuncNormalExpr) SameSourceOccurrence(other expr.Expr) bool {
	o, ok := other.(InstalledTablefuncNormalExpr)
	if !ok || n.Ref != o.Ref || n.Procedure != o.Procedure || n.Occurrence != o.Occurrence || n.Source != o.Source {
		return false
	}
	for i := range n.Args {
		a, b := expr.InfoOf(n.Args[i]), expr.InfoOf(o.Args[i])
		if a.Source != b.Source || a.Pos != b.Pos || a.Occurrence != b.Occurrence || a.Usage != b.Usage {
			return false
		}
	}
	return true
}
func (n InstalledTablefuncNormalExpr) SameGroup(other expr.Expr, same func(expr.Expr, expr.Expr) bool, definition bool) bool {
	o, ok := other.(InstalledTablefuncNormalExpr)
	if !ok || n.Ref != o.Ref || n.Procedure != o.Procedure {
		return false
	}
	for i := range n.Args {
		if !same(n.Args[i], o.Args[i]) {
			return false
		}
	}
	return true
}
