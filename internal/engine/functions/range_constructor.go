package functions

import (
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

type rangeConstructorSpec struct {
	name    string
	rangeID sqltype.ID
	subID   sqltype.ID
}

var builtinRangeConstructors = map[string]rangeConstructorSpec{
	"int4range": {name: "int4range", rangeID: sqltype.Int4Range, subID: sqltype.Int4},
	"int8range": {name: "int8range", rangeID: sqltype.Int8Range, subID: sqltype.Int8},
	"numrange":  {name: "numrange", rangeID: sqltype.NumRange, subID: sqltype.Numeric},
	"tsrange":   {name: "tsrange", rangeID: sqltype.TimestampRange, subID: sqltype.Timestamp},
	"tstzrange": {name: "tstzrange", rangeID: sqltype.TimestamptzRange, subID: sqltype.Timestamptz},
	"daterange": {name: "daterange", rangeID: sqltype.DateRange, subID: sqltype.Date},
}

// RangeConstructor evaluates the 2- and 3-argument built-in range constructors
// (int4range, int8range, numrange, tsrange, tstzrange, daterange).
// Built-in range constructors are non-strict: NULL lower/upper endpoints become
// unbounded range endpoints, and a NULL 3rd flags argument raises SQLSTATE 22000.
type RangeConstructor struct {
	expr.Info
	Name string
	Args []expr.Expr
}

var (
	_ expr.Composite         = RangeConstructor{}
	_ expr.Renderable        = RangeConstructor{}
	_ expr.StatementJumbler  = RangeConstructor{}
	_ expr.GroupIdentity     = RangeConstructor{}
	_ expr.Substitutable     = RangeConstructor{}
	_ expr.ResultNullability = RangeConstructor{}
	_ expr.Source            = RangeConstructor{}
)

func bindRangeConstructor(b Binder, raw parser.FunctionExpr) (expr.Expr, error) {
	if len(raw.Name.Parts) == 0 {
		return nil, b.CallSignatureError(raw)
	}
	spec, ok := builtinRangeConstructors[raw.Name.Parts[len(raw.Name.Parts)-1].Text]
	if !ok {
		return nil, b.CallSignatureError(raw)
	}
	var operands [3]Argument
	valid := (len(raw.Args) == 2 || len(raw.Args) == 3) && !raw.Variadic && len(raw.ArgNames) == 0
	subUsage := b.Type(spec.subID).Usage()
	textUsage := b.Type(sqltype.Text).Usage()
	for i, child := range raw.Args {
		arg, err := b.AnalyzeArgument(child, AnalysisRequest{Intent: ComparisonArgument})
		if err != nil {
			return nil, err
		}
		if i < len(operands) {
			operands[i] = arg
		}
		if !valid || arg.Usage.Type == nil {
			continue
		}
		target := subUsage
		if i == 2 {
			target = textUsage
		}
		if _, err := sqltype.PlanCoercion(arg.Usage, target, sqltype.Implicit); err != nil {
			valid = false
		}
	}
	if err := ValidateCallSyntax(b, raw); err != nil {
		return nil, err
	}
	visible, err := b.BuiltinVisible(raw.Name)
	if err != nil {
		return nil, err
	}
	if !valid || !visible {
		return nil, b.CallSignatureError(raw)
	}
	if err := CallDecorationError(raw); err != nil {
		return nil, err
	}
	args := make([]expr.Expr, len(raw.Args))
	properties := expr.Properties{Volatility: expr.Immutable}
	for i := range raw.Args {
		target := subUsage
		if i == 2 {
			target = textUsage
		}
		coerced, err := b.CoerceArgument(operands[i], CoercionRequest{Intent: ConditionalArgument, Target: target, Label: spec.name})
		if err != nil {
			return nil, err
		}
		args[i] = coerced
		properties = expr.MergeProperties(properties, coerced.Properties())
	}
	formals := []sqltype.ID{spec.subID, spec.subID}
	if len(args) == 3 {
		formals = append(formals, sqltype.Text)
	}
	info, err := b.BuiltinRoutineInfo(
		b.Info(b.Type(spec.rangeID).Usage(), raw.Pos, properties),
		RangeRoutineProvider,
		spec.name,
		formals...,
	)
	if err != nil {
		return nil, err
	}
	return NewRangeConstructor(info, spec.name, args)
}

func NewRangeConstructor(info expr.Info, name string, args []expr.Expr) (RangeConstructor, error) {
	spec, ok := builtinRangeConstructors[name]
	if !ok || (len(args) != 2 && len(args) != 3) || missingArgument(args) || info.Usage.Type == nil || info.Usage.Type.ID() != spec.rangeID {
		return RangeConstructor{}, fmt.Errorf("stuntgres: invalid range constructor signature")
	}
	if args[0].ResultUsage().Type == nil || args[0].ResultUsage().Type.ID() != spec.subID ||
		args[1].ResultUsage().Type == nil || args[1].ResultUsage().Type.ID() != spec.subID {
		return RangeConstructor{}, fmt.Errorf("stuntgres: invalid range constructor bound operand")
	}
	if len(args) == 3 && (args[2].ResultUsage().Type == nil || args[2].ResultUsage().Type.ID() != sqltype.Text) {
		return RangeConstructor{}, fmt.Errorf("stuntgres: invalid range constructor flags operand")
	}
	return RangeConstructor{Info: info, Name: name, Args: args}, nil
}

func (e RangeConstructor) Eval(c expr.Context) (sqltype.Value, error) {
	ctx, err := evaluationContext(c)
	if err != nil {
		return sqltype.Value{}, err
	}
	var values [3]sqltype.Value
	for i, arg := range e.Args {
		v, err := arg.Eval(c)
		if err != nil {
			return sqltype.Value{}, err
		}
		values[i] = v
	}
	flags := "[)"
	if len(e.Args) == 3 {
		if values[2].IsNull() {
			return sqltype.Value{}, sqlstate.New("22000", "range constructor flags argument must not be null")
		}
		flags, err = values[2].Text()
		if err != nil {
			return sqltype.Value{}, err
		}
	}
	return sqltype.BuiltinRangeFromValuesWithEnvironment(ctx, e.Usage.Type, values[0], values[1], flags, c.FunctionInput())
}

func (e RangeConstructor) Children() []expr.Expr { return e.Args }

func (e RangeConstructor) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := checkChildren("RangeConstructor", children, len(e.Args)); err != nil {
		return nil, err
	}
	return rebuilt(NewRangeConstructor(info, e.Name, children))
}

func (e RangeConstructor) Substitute(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := checkChildren("RangeConstructor", children, len(e.Args)); err != nil {
		return nil, err
	}
	e.Info, e.Args = info, children
	return e, nil
}

func (e RangeConstructor) ValidateStoredProvider() error {
	if _, err := NewRangeConstructor(e.Info, e.Name, e.Args); err != nil {
		return fmt.Errorf("stuntgres: invalid stored range constructor provider")
	}
	return nil
}

func (e RangeConstructor) IntrinsicVolatility() expr.Volatility { return expr.Immutable }

func (RangeConstructor) ResultNullability(expr.ResultSite) (nullable, known bool) {
	return false, true
}

func (e RangeConstructor) Render() (expr.Rendering, error) {
	spec := callRendering("RangeConstructor "+e.Name, e.Args, e.Name, e.Args)
	spec.Namespace = "pg_catalog"
	spec.Replay.QuoteNamespace = true
	spec.Replay.Validate = e.ValidateStoredProvider
	return spec, nil
}

func (e RangeConstructor) SameGroup(other expr.Expr, same func(expr.Expr, expr.Expr) bool, definition bool) bool {
	o, ok := other.(RangeConstructor)
	if !ok || e.Name != o.Name || len(e.Args) != len(o.Args) {
		return false
	}
	for i := range e.Args {
		if !same(e.Args[i], o.Args[i]) {
			return false
		}
	}
	return true
}

func (e RangeConstructor) ClosureTransparent() {}

func (e RangeConstructor) Written(kind expr.WrittenKind) (expr.WrittenOperands, bool, error) {
	if kind != expr.WrittenFunction {
		return expr.WrittenOperands{}, false, nil
	}
	return expr.WrittenOperands{Args: e.Args, Count: len(e.Args)}, true, nil
}

func (e RangeConstructor) SourceAllowed() (bool, bool) { return true, false }

func (e RangeConstructor) OpenSource(c expr.Context) (expr.SourceCursor, error) {
	value, err := e.Eval(c)
	if err != nil {
		return expr.SourceCursor{}, err
	}
	return expr.ScalarSource(value), nil
}

func (e RangeConstructor) ScalarSourceOutName() string { return e.Name }
