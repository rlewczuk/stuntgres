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

// InstalledPgrowlocksExpr retains the selected installation through structural
// rewrites. Admission validates it against the current catalog and ACL.
type InstalledPgrowlocksExpr struct {
	functions.Pgrowlocks
	Procedure *catalog.Procedure
	Ref       ids.ObjectRef
}

func (n InstalledPgrowlocksExpr) ObjectReference() ids.ObjectRef { return n.Ref }

func (n InstalledPgrowlocksExpr) ReferenceOperands() expr.ReferenceOperands {
	return expr.ReferenceOperands{Count: 1, Inline: [8]expr.Expr{n.Arg}}
}

func (n InstalledPgrowlocksExpr) Rereference(operands expr.ReferenceOperands, reference ids.ObjectRef, err error) (expr.Expr, error) {
	n.Arg = operands.Inline[0]
	n.Ref = reference
	return n, err
}

func (n InstalledPgrowlocksExpr) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if info.RoutineReference != n.Procedure {
		return nil, fmt.Errorf("stuntgres: pgrowlocks lost installed identity")
	}
	next, err := n.Pgrowlocks.Rebuild(info, children)
	if err != nil {
		return nil, err
	}
	n.Pgrowlocks = next.(functions.Pgrowlocks)
	return n, nil
}

func (n InstalledPgrowlocksExpr) OpenSource(ctx expr.Context) (expr.SourceCursor, error) {
	if err := ctx.FunctionPrologue(); err != nil {
		return expr.SourceCursor{}, err
	}
	runtime, ok := ctx.FunctionHost().(interface {
		ValidatePgrowlocks(InstalledPgrowlocksExpr) error
	})
	if !ok {
		return expr.SourceCursor{}, errors.New("stuntgres: pgrowlocks lacks statement scope")
	}
	if err := runtime.ValidatePgrowlocks(n); err != nil {
		return expr.SourceCursor{}, err
	}
	return n.Pgrowlocks.OpenSource(ctx)
}

func (n InstalledPgrowlocksExpr) SameSourceOccurrence(other expr.Expr) bool {
	o, ok := other.(InstalledPgrowlocksExpr)
	return ok && n.Ref == o.Ref && n.Procedure == o.Procedure && sqltype.SameRecordUsage(n.ResultUsage(), o.ResultUsage())
}

func (n InstalledPgrowlocksExpr) SameGroup(other expr.Expr, same func(expr.Expr, expr.Expr) bool, definition bool) bool {
	o, ok := other.(InstalledPgrowlocksExpr)
	return ok && n.Ref == o.Ref && n.Procedure == o.Procedure && same(n.Arg, o.Arg)
}
