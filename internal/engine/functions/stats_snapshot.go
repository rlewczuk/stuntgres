package functions

import (
	"errors"
	"fmt"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

var statsSnapshotNames = [...]string{"pg_stat_get_snapshot_timestamp", "pg_stat_clear_snapshot", "pg_stat_force_next_flush"}

// StatsSnapshot is pg_stat_get_snapshot_timestamp, or pg_stat_clear_snapshot
// with Clear, or pg_stat_force_next_flush with Force.
type StatsSnapshot struct {
	expr.Info
	Clear, Force bool
}
type StatsSnapshotRuntime interface {
	StatsSnapshotValue(bool, *sqltype.Descriptor) (sqltype.Value, error)
	// StatsForceNextFlush makes the session's next idle report bypass the
	// flush throttle, as PostgreSQL's pgStatForceNextFlush does.
	StatsForceNextFlush() error
}

func bindStatsSnapshot(b Binder, raw parser.FunctionExpr) (expr.Expr, error) {
	var names []string
	if len(raw.Args) > 0 && len(raw.Args) <= 100 {
		names = make([]string, len(raw.Args))
	}
	for i, child := range raw.Args {
		arg, err := b.AnalyzeArgument(child, AnalysisRequest{Intent: ComparisonArgument})
		if err != nil {
			return nil, err
		}
		if i < len(names) {
			name := "unknown"
			if arg.Usage.Type != nil {
				name = b.DiagnosticTypeName(arg.Usage.Type)
			}
			names[i] = NamedArgumentType(raw, i, name)
		}
	}
	if len(raw.Args) > 100 {
		return nil, expr.ErrorAt("54023", "cannot pass more than 100 arguments to a function", raw.Pos)
	}
	if err := ValidateCallSyntax(b, raw); err != nil {
		return nil, err
	}
	visible, err := b.BuiltinVisible(raw.Name)
	if err != nil {
		return nil, err
	}
	name := raw.Name.Parts[len(raw.Name.Parts)-1].Text
	if !visible ||
		name != statsSnapshotNames[0] && name != statsSnapshotNames[1] && name != statsSnapshotNames[2] ||
		len(raw.Args) != 0 ||
		len(raw.ArgNames) != 0 ||
		raw.Variadic ||
		raw.ResolutionOnly {
		return nil, b.SignatureError(raw.Name, raw.Pos, names)
	}
	if raw.Star {
		return nil, expr.ErrorAt("42809", name+"(*) specified, but "+name+" is not an aggregate function", raw.Pos)
	}
	if err := CallDecorationError(raw); err != nil {
		return nil, err
	}
	clear, force := name == statsSnapshotNames[1], name == statsSnapshotNames[2]
	id, volatility := sqltype.Timestamptz, expr.Stable
	if clear || force {
		id, volatility = sqltype.Void, expr.Volatile
	}
	info, err := b.BuiltinRoutineInfo(b.Info(b.Type(id).Usage(), raw.Pos, expr.Properties{Volatility: volatility}), CatalogRoutineProvider, name)
	if err != nil {
		return nil, err
	}
	return StatsSnapshot{info, clear, force}, nil
}
func (n StatsSnapshot) Validate() error {
	id := sqltype.Timestamptz
	if n.Clear && n.Force {
		return fmt.Errorf("stuntgres: invalid statistics snapshot signature")
	}
	if n.Clear || n.Force {
		id = sqltype.Void
	}
	if n.Usage.Type == nil || n.Usage.Type.ID() != id {
		return fmt.Errorf("stuntgres: invalid statistics snapshot signature")
	}
	return nil
}
func (n StatsSnapshot) Eval(ctx expr.Context) (sqltype.Value, error) {
	if _, err := evaluationContext(ctx); err != nil {
		return sqltype.Value{}, err
	}
	if err := n.Validate(); err != nil {
		return sqltype.Value{}, err
	}
	if err := ctx.FunctionPrologue(); err != nil {
		return sqltype.Value{}, err
	}
	runtime, ok := ctx.FunctionHost().(StatsSnapshotRuntime)
	if !ok {
		return sqltype.Value{}, errors.New("stuntgres: statistics snapshot lacks statement authority")
	}
	if n.Force {
		if err := runtime.StatsForceNextFlush(); err != nil {
			return sqltype.Value{}, err
		}
		return sqltype.VoidValue(n.Usage.Type), nil
	}
	return runtime.StatsSnapshotValue(n.Clear, n.Usage.Type)
}
func (n StatsSnapshot) OpenSource(ctx expr.Context) (expr.SourceCursor, error) {
	return expr.EvaluatedSource(n.Eval(ctx))
}
func (n StatsSnapshot) IntrinsicVolatility() expr.Volatility {
	if n.Clear || n.Force {
		return expr.Volatile
	}
	return expr.Stable
}
func (StatsSnapshot) PlanningFold() expr.Fold                 { return expr.FoldNever }
func (StatsSnapshot) PreflightFold() expr.Preflight           { return expr.PreflightKeep }
func (StatsSnapshot) ClosedDefault(func(expr.Expr) bool) bool { return false }
func (StatsSnapshot) SourceAllowed() (bool, bool)             { return true, false }
func (StatsSnapshot) Children() []expr.Expr                   { return nil }
func (StatsSnapshot) GroupLeaf()                              {}
func (n StatsSnapshot) SameGroup(other expr.Expr, _ func(expr.Expr, expr.Expr) bool, _ bool) bool {
	o, ok := other.(StatsSnapshot)
	return ok && n.Clear == o.Clear && n.Force == o.Force
}
func (n StatsSnapshot) Substitute(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if len(children) != 0 {
		return nil, fmt.Errorf("stuntgres: invalid statistics snapshot children")
	}
	n.Info = info
	return n, nil
}
func (n StatsSnapshot) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	next, err := n.Substitute(info, children)
	if err != nil {
		return nil, err
	}
	v := next.(StatsSnapshot)
	return v, v.Validate()
}
func (n StatsSnapshot) Render() (expr.Rendering, error) {
	if err := n.Validate(); err != nil {
		return expr.Rendering{}, err
	}
	i := 0
	if n.Clear {
		i = 1
	} else if n.Force {
		i = 2
	}
	return expr.Rendering{Tree: "StatsSnapshot", Form: expr.FormCall, Name: statsSnapshotNames[i]}, nil
}
func (StatsSnapshot) Written(kind expr.WrittenKind) (expr.WrittenOperands, bool, error) {
	return expr.WrittenOperands{}, kind == expr.WrittenFunction, nil
}
func (n StatsSnapshot) ValidateStoredProvider() error { return n.Validate() }
