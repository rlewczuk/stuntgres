package plan

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

type InstalledPgFreespaceExpr struct {
	functions.PgFreespace
	RoutineCapture
}

func (n InstalledPgFreespaceExpr) ReferenceOperands() expr.ReferenceOperands {
	return expr.ReferenceOperands{Args: n.Args, Count: len(n.Args), Variadic: true}
}

func (n InstalledPgFreespaceExpr) Rereference(operands expr.ReferenceOperands, reference ids.ObjectRef, err error) (expr.Expr, error) {
	n.Args = operands.Args
	n.Ref = reference
	return n, err
}

func (n InstalledPgFreespaceExpr) Eval(ctx expr.Context) (sqltype.Value, error) {
	runtime, ok := installedRuntimeOf(ctx)
	if !ok {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing installed pg_freespace runtime")
	}
	return runtime.PgFreespace().EvalPgFreespace(n)
}
func (n InstalledPgFreespaceExpr) OpenSource(ctx expr.Context) (expr.SourceCursor, error) {
	runtime, ok := installedRuntimeOf(ctx)
	if !ok {
		return expr.SourceCursor{}, fmt.Errorf("stuntgres: missing installed pg_freespace source runtime")
	}
	return runtime.PgFreespace().OpenPgFreespace(n)
}
func (n InstalledPgFreespaceExpr) AdvanceSource(ctx context.Context, evaluation expr.Context, cursor *expr.SourceCursor) (sqltype.Value, bool, error) {
	if ctx.Err() != nil || !cursor.Initialized() || cursor.Exhausted || !n.Kind.Set() {
		return cursor.Next(ctx)
	}
	runtime, ok := installedRuntimeOf(evaluation)
	if !ok {
		cursor.Close()
		return sqltype.Value{}, false, fmt.Errorf("stuntgres: missing pg_freespace source authority")
	}
	return runtime.PgFreespace().AdvancePgFreespace(n, ctx, cursor)
}
func (n InstalledPgFreespaceExpr) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if info.RoutineReference != n.Procedure {
		return nil, fmt.Errorf("stuntgres: pg_freespace lost installed identity")
	}
	call, err := n.PgFreespace.Rebuild(info, children)
	if err != nil {
		return nil, err
	}
	n.PgFreespace = call.(functions.PgFreespace)
	return n, nil
}
func (n InstalledPgFreespaceExpr) SameSourceOccurrence(other expr.Expr) bool {
	o, ok := other.(InstalledPgFreespaceExpr)
	return ok &&
		n.Ref == o.Ref &&
		n.Procedure == o.Procedure &&
		n.Kind == o.Kind &&
		n.Slots == o.Slots &&
		(n.ResultUsage() == o.ResultUsage() || n.Kind.Set() && sqltype.SameRecordUsage(n.ResultUsage(), o.ResultUsage()))
}

func (InstalledPgFreespaceExpr) InstalledKind() InstalledKind { return InstalledKindPgFreespace }
