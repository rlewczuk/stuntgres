package plan

import (
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

type InstalledDblinkCursorExpr struct {
	functions.DblinkCursor
	RoutineCapture
}

func (n InstalledDblinkCursorExpr) ReferenceOperands() expr.ReferenceOperands {
	var operands expr.ReferenceOperands
	for i, arg := range n.Children() {
		operands.Inline[i] = arg
		operands.Count++
	}
	return operands
}

func (n InstalledDblinkCursorExpr) Rereference(operands expr.ReferenceOperands, reference ids.ObjectRef, err error) (expr.Expr, error) {
	if err != nil {
		return nil, err
	}
	if operands.Variadic || operands.Count != n.Count || operands.Count < 1 || operands.Count > len(n.Args) {
		return nil, fmt.Errorf("stuntgres: invalid dblink cursor reference operands")
	}
	copy(n.Args[:], operands.Inline[:operands.Count])
	n.Ref = reference
	return n, nil
}

func (n InstalledDblinkCursorExpr) Eval(ctx expr.Context) (sqltype.Value, error) {
	runtime, ok := installedRuntimeOf(ctx)
	if !ok {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing installed dblink cursor runtime")
	}
	return runtime.Dblink().EvalDblinkCursor(n)
}

func (n InstalledDblinkCursorExpr) OpenSource(ctx expr.Context) (expr.SourceCursor, error) {
	return expr.EvaluatedSource(n.Eval(ctx))
}

func (n InstalledDblinkCursorExpr) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if n.Procedure == nil || info.RoutineReference != n.Procedure {
		return nil, fmt.Errorf("stuntgres: dblink cursor lost installed identity")
	}
	call, err := n.DblinkCursor.Rebuild(info, children)
	if err != nil {
		return nil, err
	}
	n.DblinkCursor = call.(functions.DblinkCursor)
	return n, nil
}

func (n InstalledDblinkCursorExpr) SameSourceOccurrence(other expr.Expr) bool {
	o, ok := other.(InstalledDblinkCursorExpr)
	return ok && n.Ref == o.Ref && n.Procedure == o.Procedure && n.Operation == o.Operation && n.Count == o.Count && n.HasFlag == o.HasFlag && n.ResultUsage() == o.ResultUsage()
}

func (InstalledDblinkCursorExpr) ScalarSourceOutName() string { return "" }

func (n InstalledDblinkCursorExpr) JumbleFields(s expr.StatementFields) {
	s.JumbleText("plan.InstalledDblinkCursorExpr")
	n.DblinkCursor.JumbleFields(s)
}

type InstalledDblinkFetchExpr struct {
	functions.DblinkFetch
	RoutineCapture
}

func (n InstalledDblinkFetchExpr) ReferenceOperands() expr.ReferenceOperands {
	var operands expr.ReferenceOperands
	for i, arg := range n.Children() {
		operands.Inline[i] = arg
		operands.Count++
	}
	return operands
}

func (n InstalledDblinkFetchExpr) Rereference(operands expr.ReferenceOperands, reference ids.ObjectRef, err error) (expr.Expr, error) {
	if err != nil {
		return nil, err
	}
	if operands.Variadic || operands.Count != n.Count || operands.Count < 2 || operands.Count > len(n.Args) {
		return nil, fmt.Errorf("stuntgres: invalid dblink_fetch reference operands")
	}
	copy(n.Args[:], operands.Inline[:operands.Count])
	n.Ref = reference
	return n, nil
}

func (n InstalledDblinkFetchExpr) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if n.Procedure == nil || info.RoutineReference != n.Procedure {
		return nil, fmt.Errorf("stuntgres: dblink_fetch lost installed identity")
	}
	call, err := n.DblinkFetch.Rebuild(info, children)
	if err != nil {
		return nil, err
	}
	n.DblinkFetch = call.(functions.DblinkFetch)
	return n, nil
}

func (n InstalledDblinkFetchExpr) OpenSource(ctx expr.Context) (expr.SourceCursor, error) {
	runtime, ok := installedRuntimeOf(ctx)
	if !ok {
		return expr.SourceCursor{}, fmt.Errorf("stuntgres: missing installed dblink_fetch runtime")
	}
	return runtime.Dblink().OpenDblinkFetch(n)
}

func (n InstalledDblinkFetchExpr) sameCall(o InstalledDblinkFetchExpr) bool {
	return n.Ref == o.Ref && n.Procedure == o.Procedure && n.Signature() == o.Signature() && sqltype.SameRecordUsage(n.Usage, o.Usage)
}

func (n InstalledDblinkFetchExpr) SameSourceOccurrence(other expr.Expr) bool {
	o, ok := other.(InstalledDblinkFetchExpr)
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

func (n InstalledDblinkFetchExpr) SameGroup(other expr.Expr, same func(expr.Expr, expr.Expr) bool, _ bool) bool {
	o, ok := other.(InstalledDblinkFetchExpr)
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

func (n InstalledDblinkFetchExpr) JumbleFields(s expr.StatementFields) {
	s.JumbleText("plan.InstalledDblinkFetchExpr")
	s.JumbleText(n.Signature())
}

func (InstalledDblinkCursorExpr) InstalledKind() InstalledKind { return InstalledKindDblinkCursor }

func (InstalledDblinkFetchExpr) InstalledKind() InstalledKind { return InstalledKindDblinkFetch }
