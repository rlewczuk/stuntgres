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

// InstalledPgpArmorHeadersExpr retains the selected installation through structural
// rewrites. Admission validates it against the current catalog and ACL.
type InstalledPgpArmorHeadersExpr struct {
	functions.PgpArmorHeaders
	Procedure *catalog.Procedure
	Ref       ids.ObjectRef
}

func (n InstalledPgpArmorHeadersExpr) ObjectReference() ids.ObjectRef { return n.Ref }

func (n InstalledPgpArmorHeadersExpr) ReferenceOperands() expr.ReferenceOperands {
	return expr.ReferenceOperands{Count: 1, Inline: [8]expr.Expr{n.Arg}}
}

func (n InstalledPgpArmorHeadersExpr) Rereference(operands expr.ReferenceOperands, reference ids.ObjectRef, err error) (expr.Expr, error) {
	n.Arg = operands.Inline[0]
	n.Ref = reference
	return n, err
}

func (n InstalledPgpArmorHeadersExpr) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if info.RoutineReference != n.Procedure {
		return nil, fmt.Errorf("stuntgres: pgp_armor_headers lost installed identity")
	}
	next, err := n.PgpArmorHeaders.Rebuild(info, children)
	if err != nil {
		return nil, err
	}
	n.PgpArmorHeaders = next.(functions.PgpArmorHeaders)
	return n, nil
}

func (n InstalledPgpArmorHeadersExpr) OpenSource(ctx expr.Context) (expr.SourceCursor, error) {
	if err := ctx.FunctionPrologue(); err != nil {
		return expr.SourceCursor{}, err
	}
	runtime, ok := ctx.FunctionHost().(interface {
		ValidatePgpArmorHeaders(InstalledPgpArmorHeadersExpr) error
	})
	if !ok {
		return expr.SourceCursor{}, errors.New("stuntgres: pgp_armor_headers lacks statement scope")
	}
	if err := runtime.ValidatePgpArmorHeaders(n); err != nil {
		return expr.SourceCursor{}, err
	}
	return n.PgpArmorHeaders.OpenSource(ctx)
}

func (n InstalledPgpArmorHeadersExpr) SameSourceOccurrence(other expr.Expr) bool {
	o, ok := other.(InstalledPgpArmorHeadersExpr)
	return ok && n.Ref == o.Ref && n.Procedure == o.Procedure && sqltype.SameRecordUsage(n.ResultUsage(), o.ResultUsage())
}

func (n InstalledPgpArmorHeadersExpr) SameGroup(other expr.Expr, same func(expr.Expr, expr.Expr) bool, definition bool) bool {
	o, ok := other.(InstalledPgpArmorHeadersExpr)
	return ok && n.Ref == o.Ref && n.Procedure == o.Procedure && sqltype.SameRecordUsage(n.ResultUsage(), o.ResultUsage()) && same(n.Arg, o.Arg)
}
