package functions

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// HstoreRows retains a selected declaration, never execution authority or state.
type HstoreRows struct {
	expr.Info
	Arg             expr.Expr
	Formal          *sqltype.Descriptor
	Plan            sqltype.HstoreRowsPlan
	Ref             ids.ObjectRef
	Member          uint8
	Namespace, Name string
}

func (n HstoreRows) ObjectReference() ids.ObjectRef { return n.Ref }

func (n HstoreRows) ReferenceOperands() expr.ReferenceOperands {
	return expr.ReferenceOperands{Count: 1, Inline: [8]expr.Expr{n.Arg}}
}

func (n HstoreRows) Rereference(operands expr.ReferenceOperands, reference ids.ObjectRef, err error) (expr.Expr, error) {
	n.Arg = operands.Inline[0]
	n.Ref = reference
	return n, err
}

func (e HstoreRows) Validate() error {
	if e.Arg == nil ||
		e.Formal == nil ||
		!e.Formal.IsHstore() ||
		e.Arg.ResultUsage().Type != e.Formal ||
		e.RoutineReference == nil ||
		e.Ref.Address.ClassID != ids.ProcedureClassID ||
		e.Ref.Address.ObjectID == 0 ||
		e.Ref.Address.SubID != 0 ||
		e.Namespace == "" ||
		e.Name == "" ||
		e.Plan.ResultUsage() != e.Usage {
		return fmt.Errorf("stuntgres: invalid installed hstore rows call")
	}
	// Installed roles are append-only; kinds follow the three selected roles.
	if e.Plan.Kind() > sqltype.HstoreRowPairs || e.Member != 54+uint8(e.Plan.Kind()) {
		return fmt.Errorf("stuntgres: invalid installed hstore rows member")
	}
	_, err := sqltype.BindHstoreRows(e.Plan.Kind(), e.Arg.ResultUsage(), e.Usage)
	return err
}
func (e HstoreRows) Children() []expr.Expr { return []expr.Expr{e.Arg} }
func (e HstoreRows) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := checkChildren("HstoreRows", children, 1); err != nil {
		return nil, err
	}
	e.Info, e.Arg = info, children[0]
	plan, err := sqltype.BindHstoreRows(e.Plan.Kind(), e.Arg.ResultUsage(), info.Usage)
	if err != nil {
		return nil, err
	}
	e.Plan = plan
	return e, e.Validate()
}
func (e HstoreRows) Retag(info expr.Info, children []expr.Expr, changed bool, env expr.Retag) (expr.Expr, bool, error) {
	formal := env.Type(e.Formal)
	changed = changed || formal != e.Formal
	e.Formal = formal
	next, err := e.Rebuild(info, children)
	return next, changed, err
}
func (e HstoreRows) Eval(c expr.Context) (sqltype.Value, error) {
	if _, err := evaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	return sqltype.Value{}, fmt.Errorf("stuntgres: unlifted hstore rows set call")
}
func (e HstoreRows) SourceAllowed() (bool, bool) { return true, true }
func (e HstoreRows) SameSourceOccurrence(other expr.Expr) bool {
	o, ok := other.(HstoreRows)
	return ok && e.Ref == o.Ref && e.Member == o.Member && e.Plan.Kind() == o.Plan.Kind() && sqltype.SameRecordUsage(e.Usage, o.Usage)
}
func (e HstoreRows) OpenSource(c expr.Context) (expr.SourceCursor, error) {
	if _, err := evaluationContext(c); err != nil {
		return expr.SourceCursor{}, err
	}
	value, err := e.Arg.Eval(c)
	if err != nil {
		return expr.SourceCursor{}, err
	}
	if value.IsNull() {
		return expr.NewSourceCursor(expr.SourceCursor{Type: e.Usage.Type, Exhausted: true, Advance: nextHstoreRowsSource}), nil
	}
	// REL_18_6 performs first-call setup and its first row/DONE in the same
	// actual function invocation. Open owns only caller argument evaluation.
	state := &hstoreRowsSource{plan: e.Plan}
	return expr.NewSourceCursor(
		expr.SourceCursor{Type: e.Usage.Type, Value: value, State: state, Advance: nextHstoreRowsSource, Release: closeHstoreRowsSource},
	), nil
}

type hstoreRowsSource struct {
	plan        sqltype.HstoreRowsPlan
	cursor      sqltype.HstoreRowsCursor
	initialized bool
}

func nextHstoreRowsSource(ctx context.Context, source *expr.SourceCursor) (sqltype.Value, bool, error) {
	state := source.State.(*hstoreRowsSource)
	if !state.initialized {
		cursor, err := state.plan.Open(ctx, source.Value)
		if err != nil {
			return sqltype.Value{}, false, err
		}
		state.cursor, state.plan, state.initialized = cursor, sqltype.HstoreRowsPlan{}, true
		source.Value = sqltype.Value{}
	}
	return state.cursor.Next(ctx)
}
func closeHstoreRowsSource(state any) {
	owned := state.(*hstoreRowsSource)
	owned.cursor.Close()
	owned.plan = sqltype.HstoreRowsPlan{}
}
func (e HstoreRows) AdvanceSource(ctx context.Context, evaluation expr.Context, cursor *expr.SourceCursor) (sqltype.Value, bool, error) {
	if ctx.Err() != nil || !cursor.Initialized() || cursor.Exhausted || cursor.State == nil || e.RoutineReference == nil {
		return cursor.Next(ctx)
	}
	if evaluation == nil {
		cursor.Close()
		return sqltype.Value{}, false, fmt.Errorf("stuntgres: missing hstore value-per-call authority")
	}
	body, err := evaluation.FunctionEnterRoutine(
		e.RoutineReference,
		e.RoutineRecipeReference,
		expr.RoutineBodyInputs{Count: 1, First: e.Formal, Occurrence: e.Occurrence, Source: e.Source},
	)
	if err != nil {
		cursor.Close()
		return sqltype.Value{}, false, err
	}
	defer body.Leave()
	return cursor.Next(ctx)
}
func (e HstoreRows) ValidateStoredProvider() error        { return e.Validate() }
func (e HstoreRows) IntrinsicVolatility() expr.Volatility { return expr.Immutable }
func (e HstoreRows) ClosureTransparent()                  {}
func (e HstoreRows) Written(kind expr.WrittenKind) (expr.WrittenOperands, bool, error) {
	if kind != expr.WrittenFunction {
		return expr.WrittenOperands{}, false, nil
	}
	return expr.WrittenOperands{Args: e.Children(), Count: 1}, true, nil
}
func (e HstoreRows) SameGroup(other expr.Expr, same func(expr.Expr, expr.Expr) bool, definition bool) bool {
	o, ok := other.(HstoreRows)
	return ok &&
		e.Formal == o.Formal &&
		e.Ref == o.Ref &&
		e.Member == o.Member &&
		e.Plan.Kind() == o.Plan.Kind() &&
		e.RoutineReference == o.RoutineReference &&
		same(e.Arg, o.Arg)
}
func (e HstoreRows) Render() (expr.Rendering, error) {
	if err := e.Validate(); err != nil {
		return expr.Rendering{}, err
	}
	return expr.Rendering{
		Tree:      "HstoreRows " + e.Namespace + "." + e.Name,
		Inputs:    e.Children(),
		Form:      expr.FormCall,
		Name:      e.Name,
		Namespace: e.Namespace,
		Quote:     expr.QuoteIdentifier,
		Args:      []expr.RenderArg{{Expr: e.Arg, Transport: expr.TransportCast, TransportType: e.Formal.Usage()}},
		Replay:    expr.Replay{QuoteNamespace: true},
	}, nil
}
