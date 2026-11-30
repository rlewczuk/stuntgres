package functions

import (
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// IntarrayQuery retains the selected declaration and exact formals in SQL
// argument order, not runtime authority.
type IntarrayQuery struct {
	expr.Info
	Args            [2]expr.Expr
	Formals         [2]*sqltype.Descriptor
	Operation       sqltype.IntarrayQueryOperation
	Ref             ids.ObjectRef
	Member          uint8
	Namespace, Name string
}

// The two executable declarations follow the complete sort family.
const intarrayQueryProcedureStart = 44

func (e IntarrayQuery) ObjectReference() ids.ObjectRef { return e.Ref }

func (e IntarrayQuery) ReferenceOperands() expr.ReferenceOperands {
	return expr.ReferenceOperands{Count: 2, Inline: [8]expr.Expr{e.Args[0], e.Args[1]}}
}

func (e IntarrayQuery) Rereference(operands expr.ReferenceOperands, reference ids.ObjectRef, err error) (expr.Expr, error) {
	e.Args = [2]expr.Expr{operands.Inline[0], operands.Inline[1]}
	e.Ref = reference
	return e, err
}

func (e IntarrayQuery) Validate() error {
	if e.Args[0] == nil ||
		e.Args[1] == nil ||
		e.Args[0].ResultUsage().Type != e.Formals[0] ||
		e.Args[1].ResultUsage().Type != e.Formals[1] ||
		e.RoutineReference == nil ||
		e.Ref.Address.ClassID != ids.ProcedureClassID ||
		e.Ref.Address.ObjectID == 0 ||
		e.Ref.Address.SubID != 0 ||
		e.Namespace == "" ||
		e.Name == "" ||
		int(e.Member) != intarrayQueryProcedureStart+int(e.Operation) {
		return fmt.Errorf("stuntgres: invalid installed intarray query call")
	}
	return e.Operation.Validate(e.Formals[0], e.Formals[1], e.Usage.Type)
}

func (e IntarrayQuery) Children() []expr.Expr { return []expr.Expr{e.Args[0], e.Args[1]} }

func (e IntarrayQuery) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := checkChildren("IntarrayQuery", children, 2); err != nil {
		return nil, err
	}
	e.Info, e.Args = info, [2]expr.Expr{children[0], children[1]}
	return e, e.Validate()
}

func (e IntarrayQuery) Retag(info expr.Info, children []expr.Expr, changed bool, env expr.Retag) (expr.Expr, bool, error) {
	for i, old := range e.Formals {
		e.Formals[i] = env.Type(old)
		changed = changed || old != e.Formals[i]
	}
	next, err := e.Rebuild(info, children)
	return next, changed, err
}

func (e IntarrayQuery) Eval(c expr.Context) (sqltype.Value, error) {
	ctx, err := evaluationContext(c)
	if err != nil {
		return sqltype.Value{}, err
	}
	left, err := e.Args[0].Eval(c)
	if err != nil {
		return sqltype.Value{}, err
	}
	right, err := e.Args[1].Eval(c)
	if err != nil {
		return sqltype.Value{}, err
	}
	if !left.IsNull() && !right.IsNull() {
		arguments := [2]sqltype.Value{left, right}
		body, err := e.EnterRoutine(c, arguments[:])
		if err != nil {
			return sqltype.Value{}, err
		}
		defer body.Leave()
	}
	return e.Operation.Eval(ctx, left, right, e.Formals[0], e.Formals[1], e.Usage.Type)
}

func (e IntarrayQuery) ValidateStoredProvider() error        { return e.Validate() }
func (e IntarrayQuery) IntrinsicVolatility() expr.Volatility { return expr.Immutable }
func (e IntarrayQuery) StrictNull() expr.Strict              { return expr.StrictAfter }
func (e IntarrayQuery) PreflightFold() expr.Preflight        { return expr.PreflightNullOrEvaluate }
func (e IntarrayQuery) ClosureTransparent()                  {}

func (e IntarrayQuery) Written(kind expr.WrittenKind) (expr.WrittenOperands, bool, error) {
	if kind != expr.WrittenFunction && kind != expr.WrittenOperator {
		return expr.WrittenOperands{}, false, nil
	}
	return expr.WrittenOperands{Inline: e.Args, Count: 2}, true, nil
}

func (e IntarrayQuery) SameGroup(other expr.Expr, same func(expr.Expr, expr.Expr) bool, definition bool) bool {
	o, ok := other.(IntarrayQuery)
	return ok &&
		e.Formals == o.Formals &&
		e.Operation == o.Operation &&
		e.Ref == o.Ref &&
		e.Member == o.Member &&
		e.RoutineReference == o.RoutineReference &&
		same(e.Args[0], o.Args[0]) &&
		same(e.Args[1], o.Args[1])
}

func (e IntarrayQuery) Render() (expr.Rendering, error) {
	if err := e.Validate(); err != nil {
		return expr.Rendering{}, err
	}
	return expr.Rendering{
		Tree:      "IntarrayQuery " + e.Namespace + "." + e.Name,
		Inputs:    e.Children(),
		Form:      expr.FormCall,
		Name:      e.Name,
		Namespace: e.Namespace,
		Quote:     expr.QuoteIdentifier,
		Args: []expr.RenderArg{
			{Expr: e.Args[0], Transport: expr.TransportCast, TransportType: e.Formals[0].Usage()},
			{Expr: e.Args[1], Transport: expr.TransportCast, TransportType: e.Formals[1].Usage()},
		},
		Replay: expr.Replay{QuoteNamespace: true},
	}, nil
}

func (e IntarrayQuery) SourceAllowed() (bool, bool) { return true, false }
func (e IntarrayQuery) OpenSource(c expr.Context) (expr.SourceCursor, error) {
	return expr.EvaluatedSource(e.Eval(c))
}
