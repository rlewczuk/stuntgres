package plan

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

type InstalledDblinkQueryExpr struct {
	functions.DblinkQuery
	Procedure *catalog.Procedure
	Ref       ids.ObjectRef
}

func (n InstalledDblinkQueryExpr) ObjectReference() ids.ObjectRef { return n.Ref }

func (n InstalledDblinkQueryExpr) ReferenceOperands() expr.ReferenceOperands {
	var operands expr.ReferenceOperands
	for i, arg := range n.Children() {
		operands.Inline[i] = arg
		operands.Count++
	}
	return operands
}

func (n InstalledDblinkQueryExpr) Rereference(operands expr.ReferenceOperands, reference ids.ObjectRef, err error) (expr.Expr, error) {
	if err != nil {
		return nil, err
	}
	if operands.Variadic || operands.Count != n.Count || operands.Count < 1 || operands.Count > len(n.Args) {
		return nil, fmt.Errorf("stuntgres: invalid dblink query reference operands")
	}
	copy(n.Args[:], operands.Inline[:operands.Count])
	n.Ref = reference
	return n, nil
}

func (n InstalledDblinkQueryExpr) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if n.Procedure == nil || info.RoutineReference != n.Procedure {
		return nil, fmt.Errorf("stuntgres: dblink query lost installed identity")
	}
	call, err := n.DblinkQuery.Rebuild(info, children)
	if err != nil {
		return nil, err
	}
	n.DblinkQuery = call.(functions.DblinkQuery)
	return n, nil
}

func (n InstalledDblinkQueryExpr) OpenSource(ctx expr.Context) (expr.SourceCursor, error) {
	runtime, ok := ctx.(interface {
		OpenDblinkQuery(InstalledDblinkQueryExpr) (expr.SourceCursor, error)
	})
	if !ok {
		return expr.SourceCursor{}, fmt.Errorf("stuntgres: missing installed dblink query runtime")
	}
	return runtime.OpenDblinkQuery(n)
}

func (n InstalledDblinkQueryExpr) sameCall(o InstalledDblinkQueryExpr) bool {
	return n.Ref == o.Ref && n.Procedure == o.Procedure && n.Signature() == o.Signature() && sqltype.SameRecordUsage(n.Usage, o.Usage)
}

func (n InstalledDblinkQueryExpr) SameSourceOccurrence(other expr.Expr) bool {
	o, ok := other.(InstalledDblinkQueryExpr)
	if !ok || !n.sameCall(o) || n.Source != o.Source || n.Occurrence != o.Occurrence {
		return false
	}
	for i, arg := range n.Children() {
		a, b := expr.InfoOf(arg), expr.InfoOf(o.Args[i])
		if a.Source != b.Source || a.Pos != b.Pos || a.Occurrence != b.Occurrence || a.Usage != b.Usage {
			return false
		}
	}
	return true
}

func (n InstalledDblinkQueryExpr) SameGroup(other expr.Expr, same func(expr.Expr, expr.Expr) bool, _ bool) bool {
	o, ok := other.(InstalledDblinkQueryExpr)
	if !ok || !n.sameCall(o) {
		return false
	}
	for i, arg := range n.Children() {
		if !same(arg, o.Args[i]) {
			return false
		}
	}
	return true
}

func (n InstalledDblinkQueryExpr) JumbleFields(s expr.StatementFields) {
	s.JumbleText("plan.InstalledDblinkQueryExpr")
	s.JumbleText(n.Signature())
}
