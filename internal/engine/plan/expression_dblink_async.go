package plan

import (
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

type InstalledDblinkAsyncExpr struct {
	functions.DblinkAsync
	RoutineCapture
}

func (n InstalledDblinkAsyncExpr) ReferenceOperands() expr.ReferenceOperands {
	var operands expr.ReferenceOperands
	for i, arg := range n.Children() {
		operands.Inline[i] = arg
		operands.Count++
	}
	return operands
}

func (n InstalledDblinkAsyncExpr) Rereference(operands expr.ReferenceOperands, reference ids.ObjectRef, err error) (expr.Expr, error) {
	for i := range operands.Count {
		n.Args[i] = operands.Inline[i]
	}
	n.Ref = reference
	return n, err
}

func (n InstalledDblinkAsyncExpr) Eval(ctx expr.Context) (sqltype.Value, error) {
	runtime, ok := installedRuntimeOf(ctx)
	if !ok {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing installed dblink async runtime")
	}
	return runtime.Dblink().EvalDblinkAsync(n)
}

func (n InstalledDblinkAsyncExpr) OpenSource(ctx expr.Context) (expr.SourceCursor, error) {
	return expr.EvaluatedSource(n.Eval(ctx))
}

func (n InstalledDblinkAsyncExpr) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if info.RoutineReference != n.Procedure {
		return nil, fmt.Errorf("stuntgres: dblink async lost installed identity")
	}
	call, err := n.DblinkAsync.Rebuild(info, children)
	if err != nil {
		return nil, err
	}
	n.DblinkAsync = call.(functions.DblinkAsync)
	return n, nil
}

func (n InstalledDblinkAsyncExpr) SameSourceOccurrence(other expr.Expr) bool {
	o, ok := other.(InstalledDblinkAsyncExpr)
	return ok && n.Ref == o.Ref && n.Procedure == o.Procedure && n.Operation == o.Operation && n.Count == o.Count && n.ResultUsage() == o.ResultUsage()
}

func (InstalledDblinkAsyncExpr) ScalarSourceOutName() string { return "" }

func (n InstalledDblinkAsyncExpr) JumbleFields(s expr.StatementFields) {
	s.JumbleText("plan.InstalledDblinkAsyncExpr")
	n.DblinkAsync.JumbleFields(s)
}

type InstalledDblinkGetResultExpr struct {
	functions.DblinkGetResult
	RoutineCapture
}

func (n InstalledDblinkGetResultExpr) ReferenceOperands() expr.ReferenceOperands {
	var operands expr.ReferenceOperands
	for i, arg := range n.Children() {
		operands.Inline[i] = arg
		operands.Count++
	}
	return operands
}

func (n InstalledDblinkGetResultExpr) Rereference(operands expr.ReferenceOperands, reference ids.ObjectRef, err error) (expr.Expr, error) {
	if err != nil {
		return nil, err
	}
	if operands.Variadic || operands.Count != n.Count || operands.Count < 1 || operands.Count > len(n.Args) {
		return nil, fmt.Errorf("stuntgres: invalid dblink_get_result reference operands")
	}
	copy(n.Args[:], operands.Inline[:operands.Count])
	n.Ref = reference
	return n, nil
}

func (n InstalledDblinkGetResultExpr) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if n.Procedure == nil || info.RoutineReference != n.Procedure {
		return nil, fmt.Errorf("stuntgres: dblink_get_result lost installed identity")
	}
	call, err := n.DblinkGetResult.Rebuild(info, children)
	if err != nil {
		return nil, err
	}
	n.DblinkGetResult = call.(functions.DblinkGetResult)
	return n, nil
}

func (n InstalledDblinkGetResultExpr) OpenSource(ctx expr.Context) (expr.SourceCursor, error) {
	runtime, ok := installedRuntimeOf(ctx)
	if !ok {
		return expr.SourceCursor{}, fmt.Errorf("stuntgres: missing installed dblink_get_result runtime")
	}
	return runtime.Dblink().OpenDblinkGetResult(n)
}

func (n InstalledDblinkGetResultExpr) sameCall(o InstalledDblinkGetResultExpr) bool {
	return n.Ref == o.Ref && n.Procedure == o.Procedure && n.Signature() == o.Signature() && sqltype.SameRecordUsage(n.Usage, o.Usage)
}

func (n InstalledDblinkGetResultExpr) SameSourceOccurrence(other expr.Expr) bool {
	o, ok := other.(InstalledDblinkGetResultExpr)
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

func (n InstalledDblinkGetResultExpr) SameGroup(other expr.Expr, same func(expr.Expr, expr.Expr) bool, _ bool) bool {
	o, ok := other.(InstalledDblinkGetResultExpr)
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

func (n InstalledDblinkGetResultExpr) JumbleFields(s expr.StatementFields) {
	s.JumbleText("plan.InstalledDblinkGetResultExpr")
	s.JumbleText(n.Signature())
}

func (InstalledDblinkAsyncExpr) InstalledKind() InstalledKind { return InstalledKindDblinkAsync }

func (InstalledDblinkGetResultExpr) InstalledKind() InstalledKind {
	return InstalledKindDblinkGetResult
}
