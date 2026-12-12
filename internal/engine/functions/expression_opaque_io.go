package functions

import (
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// OpaqueTypeIO retains an authenticated error-only support I/O declaration.
// The analyzer selects only the original intarray, pg_trgm, hstore, or ltree type helper;
// a public spelling or an arbitrary C declaration never selects the kernel.
type OpaqueTypeIO struct {
	expr.Info
	Arg             expr.Expr
	Formal, Datum   *sqltype.Descriptor
	Ref             ids.ObjectRef
	Member          uint8
	Direction       sqltype.TypeIODirection
	Namespace, Name string
}

func (e OpaqueTypeIO) Validate() error {
	if e.Arg == nil ||
		e.Formal == nil ||
		(!e.Datum.IsIntbigGkey() && !e.Datum.IsGtrgm() && !e.Datum.IsGhstore() && !e.Datum.IsLtreeGiST()) ||
		e.Arg.ResultUsage().Type != e.Formal ||
		e.RoutineReference == nil ||
		e.Ref.Address.ClassID != ids.ProcedureClassID ||
		e.Ref.Address.ObjectID == 0 ||
		e.Ref.Address.SubID != 0 ||
		e.Namespace == "" ||
		e.Name == "" {
		return fmt.Errorf("stuntgres: invalid installed opaque I/O call")
	}
	if e.Direction == sqltype.TypeIOInput && e.Formal.ID() == sqltype.CString && e.Usage.Type == e.Datum ||
		e.Direction == sqltype.TypeIOOutput && e.Formal == e.Datum && e.Usage.Type != nil && e.Usage.Type.ID() == sqltype.CString {
		return nil
	}
	return fmt.Errorf("stuntgres: invalid installed opaque I/O signature")
}
func (e OpaqueTypeIO) Children() []expr.Expr { return []expr.Expr{e.Arg} }
func (e OpaqueTypeIO) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := checkChildren("OpaqueTypeIO", children, 1); err != nil {
		return nil, err
	}
	e.Info, e.Arg = info, children[0]
	e.Formal = e.Arg.ResultUsage().Type
	datum := e.Formal
	if e.Direction == sqltype.TypeIOInput {
		datum = e.Usage.Type
	}
	if e.Datum.IsGtrgm() != datum.IsGtrgm() || e.Datum.IsIntbigGkey() != datum.IsIntbigGkey() || e.Datum.IsGhstore() != datum.IsGhstore() || e.Datum.IsLtreeGiST() != datum.IsLtreeGiST() {
		return nil, fmt.Errorf("stuntgres: foreign installed opaque I/O type family")
	}
	e.Datum = datum
	return e, e.Validate()
}
func (e OpaqueTypeIO) Retag(info expr.Info, children []expr.Expr, changed bool, env expr.Retag) (expr.Expr, bool, error) {
	formal, datum := env.Type(e.Formal), env.Type(e.Datum)
	changed = changed || formal != e.Formal || datum != e.Datum
	next, err := e.Rebuild(info, children)
	return next, changed, err
}
func (e OpaqueTypeIO) Eval(c expr.Context) (sqltype.Value, error) {
	ctx, err := evaluationContext(c)
	if err != nil {
		return sqltype.Value{}, err
	}
	if c.FunctionLiteralNull(e.Arg) {
		return sqltype.Null(e.Usage.Type), nil
	}
	value, err := e.Arg.Eval(c)
	if err != nil {
		return sqltype.Value{}, err
	}
	if value.IsNull() {
		return sqltype.Null(e.Usage.Type), nil
	}
	var arguments [1]sqltype.Value
	arguments[0] = value
	body, err := e.Info.EnterRoutine(c, arguments[:])
	if err != nil {
		return sqltype.Value{}, err
	}
	defer body.Leave()
	// The selected SQL owner has entered exactly this I/O leaf. Preserve the
	// actual environments for any other codec work, without a second FHET.
	if e.Direction == sqltype.TypeIOInput {
		text, err := e.Formal.OutputWithEnvironment(ctx, value, c.FunctionOutput())
		if err != nil {
			return sqltype.Value{}, err
		}
		return e.Datum.InputEnteredTypeIO(ctx, text, -1, c.FunctionInput())
	}
	text, err := e.Datum.OutputEnteredTypeIO(ctx, value, c.FunctionOutput())
	if err != nil {
		return sqltype.Value{}, err
	}
	return sqltype.String(e.Usage.Type, text), nil
}
func (e OpaqueTypeIO) SourceAllowed() (bool, bool) { return true, false }
func (e OpaqueTypeIO) OpenSource(c expr.Context) (expr.SourceCursor, error) {
	return expr.EvaluatedSource(e.Eval(c))
}
func (e OpaqueTypeIO) ValidateStoredProvider() error        { return e.Validate() }
func (e OpaqueTypeIO) IntrinsicVolatility() expr.Volatility { return expr.Immutable }
func (e OpaqueTypeIO) StrictNull() expr.Strict              { return expr.StrictAfter }
func (e OpaqueTypeIO) PreflightFold() expr.Preflight        { return expr.PreflightNullOrEvaluate }
func (e OpaqueTypeIO) ClosureTransparent()                  {}
func (e OpaqueTypeIO) Written(kind expr.WrittenKind) (expr.WrittenOperands, bool, error) {
	if kind != expr.WrittenFunction && kind != expr.WrittenOperator {
		return expr.WrittenOperands{}, false, nil
	}
	return expr.WrittenOperands{Args: e.Children(), Count: 1}, true, nil
}
func (e OpaqueTypeIO) SameGroup(other expr.Expr, same func(expr.Expr, expr.Expr) bool, definition bool) bool {
	o, ok := other.(OpaqueTypeIO)
	return ok &&
		e.Formal == o.Formal &&
		e.Datum == o.Datum &&
		e.Member == o.Member &&
		e.Direction == o.Direction &&
		e.Ref == o.Ref &&
		e.RoutineReference == o.RoutineReference &&
		same(e.Arg, o.Arg)
}
func (e OpaqueTypeIO) Render() (expr.Rendering, error) {
	if err := e.Validate(); err != nil {
		return expr.Rendering{}, err
	}
	kind := "IntbigIO"
	if e.Datum.IsGtrgm() {
		kind = "GtrgmIO"
	} else if e.Datum.IsGhstore() {
		kind = "GhstoreIO"
	} else if e.Datum.IsLtreeGiST() {
		kind = "LtreeGiSTIO"
	}
	return expr.Rendering{
		Tree:      kind + " " + e.Namespace + "." + e.Name,
		Inputs:    e.Children(),
		Form:      expr.FormCall,
		Name:      e.Name,
		Namespace: e.Namespace,
		Quote:     expr.QuoteIdentifier,
		Args:      []expr.RenderArg{{Expr: e.Arg, Transport: expr.TransportCast, TransportType: e.Formal.Usage()}},
		Replay:    expr.Replay{QuoteNamespace: true},
	}, nil
}
