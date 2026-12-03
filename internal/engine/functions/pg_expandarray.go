package functions

import (
	"context"
	"errors"
	"fmt"
	"math"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// PGExpandArray owns its invocation shape; cursors borrow immutable array data.
type PGExpandArray struct {
	expr.Info
	Arg       expr.Expr
	ordinal   *sqltype.Descriptor
	bodyError *sqlstate.Error
}

func bindPGExpandArray(b Binder, raw parser.FunctionExpr) (expr.Expr, error) {
	operands, err := analyzeArrayArguments(b, raw)
	if err != nil {
		return nil, err
	}
	visible, err := b.BuiltinVisible(raw.Name)
	if err != nil {
		return nil, err
	}
	if !visible || len(operands) != 1 || len(raw.ArgNames) != 0 || raw.Variadic || raw.ResolutionOnly {
		return nil, arraySignatureError(b, raw, operands)
	}
	target, ok := arrayInputTarget(operands[0].Usage, true)
	if !ok || !knownCallEdges(b, operands, []sqltype.Usage{target}) {
		return nil, arraySignatureError(b, raw, operands)
	}
	if err := CallDecorationError(raw); err != nil {
		return nil, err
	}
	if target.Type == nil || !target.Type.IsArray() {
		return nil, expr.ErrorAt("42804", "could not determine polymorphic type because input has type unknown", parser.Position{})
	}
	arg, err := b.CoerceArgument(operands[0], CoercionRequest{Intent: ConditionalArgument, Target: target, Label: "_pg_expandarray"})
	if err != nil {
		return nil, err
	}
	if err := b.AdmitSetReturning(raw.Pos); err != nil {
		return nil, err
	}
	leaf, _ := arraySearchLeafUsage(arg.ResultUsage())
	shape, err := sqltype.RecordShape([]sqltype.CompositeMember{
		{Attribute: 1, Name: "x", Usage: leaf},
		{Attribute: 2, Name: "n", Usage: b.Type(sqltype.Int4).Usage()},
	})
	if err != nil {
		return nil, err
	}
	var bodyError *sqlstate.Error
	if err := validateExpandArrayBody(b, leaf, shape); err != nil && !errors.As(err, &bodyError) {
		return nil, err
	}
	info, err := b.BuiltinRoutineInfo(b.Info(shape.Usage(), raw.Pos, arg.Properties()), ArrayRoutineProvider, "_pg_expandarray", 2277)
	if err != nil {
		return nil, err
	}
	n := PGExpandArray{Info: info, Arg: arg, ordinal: b.Type(sqltype.Int4), bodyError: bodyError}
	return n, n.Validate()
}

func validateExpandArrayBody(b Binder, leaf sqltype.Usage, shape *sqltype.Descriptor) error {
	// SELECT * expands the unnest element before WITH ORDINALITY appends bigint.
	var scalar [2]sqltype.Usage
	scalar[0] = leaf
	columns := scalar[:1]
	if element := leaf.Type.BaseType(); element.IsComposite() {
		columns = make([]sqltype.Usage, element.CompositeLen(), element.CompositeLen()+1)
		for i := range columns {
			columns[i] = element.CompositeMember(i).Usage
		}
	}
	columns = append(columns, b.Type(sqltype.Int8).Usage())
	_, err := proc.PlanResult(columns, shape.Usage(), func(id sqltype.ID) string {
		if id == leaf.Type.ID() {
			return b.DiagnosticTypeName(leaf.Type)
		}
		for _, column := range columns {
			if id == column.Type.ID() {
				return b.DiagnosticTypeName(column.Type)
			}
		}
		return ""
	})
	var diagnostic *sqlstate.Error
	if errors.As(err, &diagnostic) {
		copy := *diagnostic
		copy.Context = `SQL function "_pg_expandarray" statement 1`
		return &copy
	}
	return err
}

func (n PGExpandArray) Validate() error {
	d := n.Usage.Type
	if n.Arg == nil || n.Arg.ResultUsage().Type == nil || !n.Arg.ResultUsage().Type.IsArray() ||
		d == nil || d.ID() != sqltype.Record || !d.IsComposite() || d.CompositeLen() != 2 {
		return fmt.Errorf("stuntgres: invalid expandarray signature")
	}
	leaf, _ := arraySearchLeafUsage(n.Arg.ResultUsage())
	x, ordinal := d.CompositeMember(0), d.CompositeMember(1)
	if x.Attribute != 1 || x.Name != "x" || x.Usage != leaf || ordinal.Attribute != 2 || ordinal.Name != "n" ||
		n.ordinal == nil || n.ordinal.ID() != sqltype.Int4 || ordinal.Usage != n.ordinal.Usage() ||
		leaf.Type.BaseType().IsComposite() != (n.bodyError != nil) {
		return fmt.Errorf("stuntgres: invalid expandarray output generation")
	}
	return nil
}

func (PGExpandArray) StoredExcluded() {}
func (PGExpandArray) Eval(expr.Context) (sqltype.Value, error) {
	return sqltype.Value{}, fmt.Errorf("stuntgres: expandarray set used as scalar")
}
func (PGExpandArray) SourceAllowed() (bool, bool) { return true, true }
func (n PGExpandArray) SameSourceOccurrence(other expr.Expr) bool {
	o, ok := other.(PGExpandArray)
	return ok && sqltype.SameRecordUsage(n.ResultUsage(), o.ResultUsage())
}
func (n PGExpandArray) OpenSource(c expr.Context) (expr.SourceCursor, error) {
	ctx, err := evaluationContext(c)
	if err != nil {
		return expr.SourceCursor{}, err
	}
	value, err := n.Arg.Eval(c)
	if err != nil {
		return expr.SourceCursor{}, err
	}
	if value.Type() != n.Arg.ResultUsage().Type {
		return expr.SourceCursor{}, fmt.Errorf("stuntgres: invalid expandarray input generation")
	}
	if !value.IsNull() && n.bodyError != nil {
		diagnostic := *n.bodyError
		return expr.SourceCursor{}, &diagnostic
	}
	return openExpandArraySource(ctx, n.Usage.Type, value)
}
func openExpandArraySource(ctx context.Context, typ *sqltype.Descriptor, value sqltype.Value) (expr.SourceCursor, error) {
	if err := ctx.Err(); err != nil {
		return expr.SourceCursor{}, err
	}
	if value.Type() == nil || !value.Type().IsArray() || value.Type().Element() != typ.CompositeMember(0).Usage.Type {
		return expr.SourceCursor{}, fmt.Errorf("stuntgres: invalid expandarray input generation")
	}
	return expr.NewSourceCursor(expr.SourceCursor{Type: typ, Value: value, Advance: nextExpandArraySource}), nil
}
func nextExpandArraySource(_ context.Context, s *expr.SourceCursor) (sqltype.Value, bool, error) {
	if s.Position == s.Value.ArrayLen() {
		return sqltype.Value{}, false, nil
	}
	if s.Position >= math.MaxInt32 {
		return sqltype.Value{}, false, sqlstate.New("22003", "integer out of range")
	}
	value := s.Value.ArrayElement(s.Position)
	if value.Type() != s.Type.CompositeMember(0).Usage.Type {
		return sqltype.Value{}, false, fmt.Errorf("stuntgres: invalid expandarray element generation")
	}
	ordinal, err := sqltype.Integer(s.Type.CompositeMember(1).Usage.Type, int64(s.Position)+1)
	if err != nil {
		return sqltype.Value{}, false, err
	}
	s.Position++
	row, err := sqltype.OwnedCompositeValue(s.Type, []sqltype.Value{value, ordinal})
	return row, err == nil, err
}
func (n PGExpandArray) Children() []expr.Expr { return []expr.Expr{n.Arg} }
func (n PGExpandArray) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := checkChildren("expandarray", children, 1); err != nil {
		return nil, err
	}
	n.Info, n.Arg = info, children[0]
	return n, n.Validate()
}
func (n PGExpandArray) Retag(info expr.Info, children []expr.Expr, changed bool, env expr.Retag) (expr.Expr, bool, error) {
	n.ordinal = env.Type(n.ordinal)
	node, err := n.Rebuild(info, children)
	return node, changed, err
}
func (PGExpandArray) IntrinsicVolatility() expr.Volatility { return expr.Immutable }
func (PGExpandArray) PlanningFold() expr.Fold              { return expr.FoldNever }

// NULL input is an empty set, not a scalar NULL produced by strict folding.
func (PGExpandArray) StrictNull() expr.Strict                        { return expr.StrictNone }
func (PGExpandArray) ResultNullability(expr.ResultSite) (bool, bool) { return true, true }
func (n PGExpandArray) SameGroup(other expr.Expr, same func(expr.Expr, expr.Expr) bool, definition bool) bool {
	o, ok := other.(PGExpandArray)
	return ok && same(n.Arg, o.Arg)
}
func (n PGExpandArray) Render() (expr.Rendering, error) {
	return expr.Rendering{
		Tree: "PGExpandArray", Inputs: n.Children(), Form: expr.FormCall,
		Name: "_pg_expandarray", Namespace: "information_schema", Quote: expr.QuoteIdentifier,
		Args: []expr.RenderArg{{Expr: n.Arg}}, Replay: expr.Replay{RelationOnly: true, Validate: n.Validate},
	}, nil
}
func (n PGExpandArray) Written(kind expr.WrittenKind) (expr.WrittenOperands, bool, error) {
	if kind != expr.WrittenFunction {
		return expr.WrittenOperands{}, false, nil
	}
	return writtenShape(1, 1)
}
func (n PGExpandArray) WrittenOperand(written int) (expr.Expr, error) {
	return writtenAt(n.Children(), 1, written)
}
func (PGExpandArray) JumbleFields(s expr.StatementFields) { s.JumbleText("functions.PGExpandArray") }
