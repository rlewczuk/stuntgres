package plan

import (
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// InstalledDblinkNotifyExpr retains declaration identity, never live authority.
type InstalledDblinkNotifyExpr struct {
	functions.DblinkNotify
	RoutineCapture
}

func (n InstalledDblinkNotifyExpr) ReferenceOperands() expr.ReferenceOperands {
	if n.Named {
		return expr.ReferenceOperands{Count: 1, Inline: [8]expr.Expr{n.Arg}}
	}
	return expr.ReferenceOperands{}
}

func (n InstalledDblinkNotifyExpr) Rereference(operands expr.ReferenceOperands, reference ids.ObjectRef, err error) (expr.Expr, error) {
	if n.Named {
		n.Arg = operands.Inline[0]
	}
	n.Ref = reference
	return n, err
}

func (n InstalledDblinkNotifyExpr) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if n.Procedure == nil || info.RoutineReference != n.Procedure {
		return nil, fmt.Errorf("stuntgres: dblink_get_notify lost installed identity")
	}
	call, err := n.DblinkNotify.Rebuild(info, children)
	if err != nil {
		return nil, err
	}
	n.DblinkNotify = call.(functions.DblinkNotify)
	return n, nil
}

func (n InstalledDblinkNotifyExpr) OpenSource(ctx expr.Context) (expr.SourceCursor, error) {
	runtime, ok := ctx.(interface {
		OpenDblinkNotify(InstalledDblinkNotifyExpr) (expr.SourceCursor, error)
	})
	if !ok {
		return expr.SourceCursor{}, fmt.Errorf("stuntgres: missing installed dblink_get_notify runtime")
	}
	return runtime.OpenDblinkNotify(n)
}

func (n InstalledDblinkNotifyExpr) SameSourceOccurrence(other expr.Expr) bool {
	o, ok := other.(InstalledDblinkNotifyExpr)
	return ok && n.Ref == o.Ref && n.Procedure == o.Procedure && n.Named == o.Named &&
		n.Pos == o.Pos && n.Source == o.Source && n.Occurrence == o.Occurrence &&
		sqltype.SameRecordUsage(n.Usage, o.Usage)
}

func (n InstalledDblinkNotifyExpr) SameGroup(other expr.Expr, same func(expr.Expr, expr.Expr) bool, _ bool) bool {
	o, ok := other.(InstalledDblinkNotifyExpr)
	return ok && n.Ref == o.Ref && n.Procedure == o.Procedure && n.Named == o.Named &&
		sqltype.SameRecordUsage(n.Usage, o.Usage) && (!n.Named || same(n.Arg, o.Arg))
}

func (InstalledDblinkNotifyExpr) JumbleFields(s expr.StatementFields) {
	s.JumbleText("plan.InstalledDblinkNotifyExpr")
}

func (InstalledDblinkNotifyExpr) InstalledKind() InstalledKind { return InstalledKindDblinkNotify }
