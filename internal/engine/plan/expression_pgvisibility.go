package plan

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

type InstalledPgvisibilityExpr struct {
	functions.Pgvisibility
	Procedure *catalog.Procedure
	Ref       ids.ObjectRef
}

func (n InstalledPgvisibilityExpr) ObjectReference() ids.ObjectRef { return n.Ref }

func (n InstalledPgvisibilityExpr) ReferenceOperands() expr.ReferenceOperands {
	return expr.ReferenceOperands{Args: n.Args, Count: len(n.Args), Variadic: true}
}

func (n InstalledPgvisibilityExpr) Rereference(operands expr.ReferenceOperands, reference ids.ObjectRef, err error) (expr.Expr, error) {
	n.Args = operands.Args
	n.Ref = reference
	return n, err
}

func (n InstalledPgvisibilityExpr) Eval(ctx expr.Context) (sqltype.Value, error) {
	runtime, ok := ctx.(interface {
		EvalPgvisibility(InstalledPgvisibilityExpr) (sqltype.Value, error)
	})
	if !ok {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing installed pg_visibility runtime")
	}
	return runtime.EvalPgvisibility(n)
}
func (n InstalledPgvisibilityExpr) OpenSource(ctx expr.Context) (expr.SourceCursor, error) {
	runtime, ok := ctx.(interface {
		OpenPgvisibility(InstalledPgvisibilityExpr) (expr.SourceCursor, error)
	})
	if !ok {
		return expr.SourceCursor{}, fmt.Errorf("stuntgres: missing installed pg_visibility source runtime")
	}
	return runtime.OpenPgvisibility(n)
}
func (n InstalledPgvisibilityExpr) ScalarSourceOutName() string {
	if !n.Kind.Check() {
		return ""
	}
	outputs := n.Procedure.OutputDeclaration()
	return outputs.Name(outputs.Inputs())
}
func (n InstalledPgvisibilityExpr) AdvanceSource(ctx context.Context, evaluation expr.Context, cursor *expr.SourceCursor) (sqltype.Value, bool, error) {
	if ctx.Err() != nil || !cursor.Initialized() || cursor.Exhausted || cursor.State == nil {
		return cursor.Next(ctx)
	}
	runtime, ok := evaluation.(interface {
		AdvancePgvisibility(InstalledPgvisibilityExpr, context.Context, *expr.SourceCursor) (sqltype.Value, bool, error)
	})
	if !ok {
		cursor.Close()
		return sqltype.Value{}, false, fmt.Errorf("stuntgres: missing visibility source authority")
	}
	return runtime.AdvancePgvisibility(n, ctx, cursor)
}
func (n InstalledPgvisibilityExpr) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if info.RoutineReference != n.Procedure {
		return nil, fmt.Errorf("stuntgres: pg_visibility lost installed identity")
	}
	call, err := n.Pgvisibility.Rebuild(info, children)
	if err != nil {
		return nil, err
	}
	n.Pgvisibility = call.(functions.Pgvisibility)
	return n, nil
}
func (n InstalledPgvisibilityExpr) SameSourceOccurrence(other expr.Expr) bool {
	o, ok := other.(InstalledPgvisibilityExpr)
	if !ok || n.Ref != o.Ref || n.Procedure != o.Procedure || n.Kind != o.Kind || n.Slots != o.Slots {
		return false
	}
	if n.Kind.Check() || n.Kind == functions.VisibilityTruncateMap {
		return n.ResultUsage() == o.ResultUsage()
	}
	return sqltype.SameRecordUsage(n.ResultUsage(), o.ResultUsage())
}
