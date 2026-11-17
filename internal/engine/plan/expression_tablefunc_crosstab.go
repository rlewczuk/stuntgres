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

type InstalledTablefuncCrosstabExpr struct {
	functions.TablefuncCrosstab
	Procedure *catalog.Procedure
	Ref       ids.ObjectRef
}

func (n InstalledTablefuncCrosstabExpr) ObjectReference() ids.ObjectRef { return n.Ref }

func (n InstalledTablefuncCrosstabExpr) ReferenceOperands() expr.ReferenceOperands {
	return expr.ReferenceOperands{Args: n.Args, Count: len(n.Args), Variadic: true}
}

func (n InstalledTablefuncCrosstabExpr) Rereference(operands expr.ReferenceOperands, reference ids.ObjectRef, err error) (expr.Expr, error) {
	n.Args = operands.Args
	n.Ref = reference
	return n, err
}

func (n InstalledTablefuncCrosstabExpr) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if n.Procedure == nil || info.RoutineReference != n.Procedure || n.Categories != (n.Procedure.Signature == "25,25") {
		return nil, fmt.Errorf("stuntgres: crosstab lost installed identity or mode")
	}
	next, err := n.TablefuncCrosstab.Rebuild(info, children)
	if err != nil {
		return nil, err
	}
	n.TablefuncCrosstab = next.(functions.TablefuncCrosstab)
	return n, nil
}
func (n InstalledTablefuncCrosstabExpr) OpenSource(ctx expr.Context) (expr.SourceCursor, error) {
	if err := ctx.FunctionPrologue(); err != nil {
		return expr.SourceCursor{}, err
	}
	runtime, ok := ctx.FunctionHost().(interface {
		ValidateTablefuncCrosstab(InstalledTablefuncCrosstabExpr) error
	})
	if !ok {
		return expr.SourceCursor{}, errors.New("stuntgres: crosstab lacks statement scope")
	}
	if err := runtime.ValidateTablefuncCrosstab(n); err != nil {
		return expr.SourceCursor{}, err
	}
	return n.TablefuncCrosstab.OpenSource(ctx)
}
func (n InstalledTablefuncCrosstabExpr) SameSourceOccurrence(other expr.Expr) bool {
	o, ok := other.(InstalledTablefuncCrosstabExpr)
	return ok && n.Categories == o.Categories && n.Ref == o.Ref && n.Procedure == o.Procedure && sqltype.SameRecordUsage(n.ResultUsage(), o.ResultUsage())
}
func (n InstalledTablefuncCrosstabExpr) SameGroup(other expr.Expr, same func(expr.Expr, expr.Expr) bool, definition bool) bool {
	o, ok := other.(InstalledTablefuncCrosstabExpr)
	if !ok ||
		n.Categories != o.Categories ||
		n.Ref != o.Ref ||
		n.Procedure != o.Procedure ||
		!sqltype.SameRecordUsage(n.ResultUsage(), o.ResultUsage()) ||
		len(n.Args) != len(o.Args) {
		return false
	}
	for i, arg := range n.Args {
		if !same(arg, o.Args[i]) {
			return false
		}
	}
	return true
}
