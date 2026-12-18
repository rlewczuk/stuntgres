package plan

import (
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

type InstalledAutoprewarmExpr struct {
	functions.Autoprewarm
	RoutineCapture
}

func (InstalledAutoprewarmExpr) ReferenceOperands() expr.ReferenceOperands {
	return expr.ReferenceOperands{}
}

func (n InstalledAutoprewarmExpr) validCarrier() bool {
	return n.Procedure != nil && n.RoutineReference == n.Procedure && n.Ref.Address == n.Procedure.Address() &&
		n.Ref.Domain() != nil && n.Ref.Epoch != 0
}

func (n InstalledAutoprewarmExpr) Rereference(operands expr.ReferenceOperands, reference ids.ObjectRef, err error) (expr.Expr, error) {
	if err != nil {
		return nil, err
	}
	// A reference-only pass can precede procedure retagging. In that
	// intermediate state a second pass may only keep the mapped reference.
	if n.Procedure == nil || n.RoutineReference != n.Procedure ||
		(reference != n.Ref && !n.validCarrier()) ||
		operands.Count != 0 || len(operands.Args) != 0 || operands.Inline != ([8]expr.Expr{}) ||
		operands.Variadic || operands.ReferenceFirst || reference.Domain() == nil || reference.Epoch == 0 ||
		reference.Address.ClassID != ids.ProcedureClassID || reference.Address.SubID != 0 || reference.Address.ObjectID == 0 {
		return nil, fmt.Errorf("stuntgres: invalid installed autoprewarm reference")
	}
	if err := n.ValidateShape(); err != nil {
		return nil, err
	}
	n.Ref = reference
	return n, nil
}

func (n InstalledAutoprewarmExpr) Eval(ctx expr.Context) (sqltype.Value, error) {
	runtime, ok := installedRuntimeOf(ctx)
	if !ok {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing installed autoprewarm runtime")
	}
	return runtime.Autoprewarm().EvalAutoprewarm(n)
}

func (n InstalledAutoprewarmExpr) OpenSource(ctx expr.Context) (expr.SourceCursor, error) {
	return expr.EvaluatedSource(n.Eval(ctx))
}

func (n InstalledAutoprewarmExpr) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if !n.validCarrier() || info.RoutineReference != n.Procedure {
		return nil, fmt.Errorf("stuntgres: autoprewarm lost installed identity")
	}
	call, err := n.Autoprewarm.Rebuild(info, children)
	if err != nil {
		return nil, err
	}
	n.Autoprewarm = call.(functions.Autoprewarm)
	return n, nil
}

func (n InstalledAutoprewarmExpr) SameSourceOccurrence(other expr.Expr) bool {
	o, ok := other.(InstalledAutoprewarmExpr)
	return ok && n.Source == o.Source && n.Occurrence == o.Occurrence && n.sameCall(o)
}

func (n InstalledAutoprewarmExpr) SameGroup(other expr.Expr, _ func(expr.Expr, expr.Expr) bool, _ bool) bool {
	o, ok := other.(InstalledAutoprewarmExpr)
	return ok && n.sameCall(o)
}

func (n InstalledAutoprewarmExpr) sameCall(o InstalledAutoprewarmExpr) bool {
	return n.Kind == o.Kind && n.Ref == o.Ref && n.Procedure == o.Procedure && n.ResultUsage() == o.ResultUsage()
}

func (n InstalledAutoprewarmExpr) JumbleFields(s expr.StatementFields) {
	s.JumbleText("plan.InstalledAutoprewarmExpr")
	s.JumbleUint64(uint64(n.Kind))
}

func (InstalledAutoprewarmExpr) InstalledKind() InstalledKind { return InstalledKindAutoprewarm }
