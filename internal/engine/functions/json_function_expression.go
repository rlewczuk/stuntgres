package functions

import (
	"fmt"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/sqltype"
)

type JSONKeys struct {
	expr.Info
	Plan sqltype.JSONKeysPlan
	Args []expr.Expr
}

func (e JSONKeys) Eval(c expr.Context) (sqltype.Value, error) {
	if _, err := evaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	return sqltype.Value{}, fmt.Errorf("stuntgres: unlifted JSON keys set call")
}
func (e JSONKeys) Reconstruct(info expr.Info, args []expr.Expr) (JSONKeys, error) {
	plan, err := sqltype.BindJSONKeys(e.Plan.Name(), args[0].ResultUsage(), info.Usage)
	return JSONKeys{info, plan, args}, err
}

// JSONKeys implements expr.Composite.
var _ expr.Composite = JSONKeys{}

func (e JSONKeys) Children() []expr.Expr { return e.Args }
func (JSONKeys) LooksLikeFunction() bool { return false }
func (e JSONKeys) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := checkChildren("JSONKeys", children, len(e.Args)); err != nil {
		return nil, err
	}
	return rebuilt(e.Reconstruct(info, children))
}

type jsonFunctionDefinition struct {
	Input, Result  sqltype.ID
	Keys           bool
	Each           bool
	Elements       bool
	ArgumentIntent coercionIntent
}

func jsonFunctionCall(name string, visible bool, count, names int) (jsonFunctionDefinition, resolution) {
	if !visible || count != 1 || names != 0 {
		return jsonFunctionDefinition{}, Missing
	}
	definition := jsonFunctionDefinition{Input: sqltype.JSON, Result: sqltype.Text, ArgumentIntent: LikeArgument}
	switch name {
	case "json_typeof":
	case "jsonb_typeof", "jsonb_pretty":
		definition.Input = sqltype.JSONB
	case "json_array_length":
		definition.Result = sqltype.Int4
	case "jsonb_array_length":
		definition.Input, definition.Result = sqltype.JSONB, sqltype.Int4
	case "json_object_keys":
		definition.Keys = true
	case "jsonb_object_keys":
		definition.Input, definition.Keys = sqltype.JSONB, true
	case "json_each", "json_each_text":
		definition.Each = true
	case "jsonb_each", "jsonb_each_text":
		definition.Input, definition.Each = sqltype.JSONB, true
	case "json_array_elements", "json_array_elements_text":
		definition.Elements = true
		if name == "json_array_elements" {
			definition.Result = sqltype.JSON
		}
	case "jsonb_array_elements", "jsonb_array_elements_text":
		definition.Input, definition.Result, definition.Elements = sqltype.JSONB, sqltype.JSONB, true
		if name == "jsonb_array_elements_text" {
			definition.Result = sqltype.Text
		}
	default:
		return jsonFunctionDefinition{}, Missing
	}
	return definition, Resolved
}
func resolveJSONArgument(argument, input sqltype.Usage) resolution {
	if argument.Type != nil {
		if _, err := sqltype.PlanCoercion(argument, input, sqltype.Implicit); err != nil {
			return Missing
		}
	}
	return Resolved
}

func newJSONKeys(info expr.Info, name string, arg expr.Expr) (JSONKeys, error) {
	plan, err := sqltype.BindJSONKeys(name, arg.ResultUsage(), info.Usage)
	if err != nil {
		return JSONKeys{}, err
	}
	return JSONKeys{info, plan, []expr.Expr{arg}}, nil
}

type JSONEach struct {
	expr.Info
	Plan sqltype.JSONEachPlan
	Args []expr.Expr
}

func (e JSONEach) Eval(c expr.Context) (sqltype.Value, error) {
	if _, err := evaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	return sqltype.Value{}, fmt.Errorf("stuntgres: unlifted JSON each set call")
}
func (e JSONEach) Reconstruct(info expr.Info, args []expr.Expr) (JSONEach, error) {
	if len(args) != 1 {
		return JSONEach{}, fmt.Errorf("invalid JSON each arguments")
	}
	plan, err := sqltype.BindJSONEach(e.Plan.Name(), args[0].ResultUsage(), info.Usage)
	return JSONEach{info, plan, args}, err
}

// JSONEach implements expr.Composite.
var _ expr.Composite = JSONEach{}

func (e JSONEach) Children() []expr.Expr { return e.Args }
func (JSONEach) LooksLikeFunction() bool { return false }
func (e JSONEach) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := checkChildren("JSONEach", children, len(e.Args)); err != nil {
		return nil, err
	}
	return rebuilt(e.Reconstruct(info, children))
}

func newJSONEach(info expr.Info, name string, arg expr.Expr) (JSONEach, error) {
	plan, err := sqltype.BindJSONEach(name, arg.ResultUsage(), info.Usage)
	if err != nil {
		return JSONEach{}, err
	}
	return JSONEach{info, plan, []expr.Expr{arg}}, nil
}

type JSONElements struct {
	expr.Info
	Plan sqltype.JSONElementsPlan
	Args []expr.Expr
}

func (e JSONElements) Eval(c expr.Context) (sqltype.Value, error) {
	if _, err := evaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	return sqltype.Value{}, fmt.Errorf("stuntgres: unlifted JSON elements set call")
}

func (e JSONElements) Reconstruct(info expr.Info, args []expr.Expr) (JSONElements, error) {
	if len(args) != 1 {
		return JSONElements{}, fmt.Errorf("invalid JSON elements arguments")
	}
	plan, err := sqltype.BindJSONElements(e.Plan.Name(), args[0].ResultUsage(), info.Usage)
	return JSONElements{info, plan, args}, err
}

// JSONElements implements expr.Composite.
var _ expr.Composite = JSONElements{}

func (e JSONElements) Children() []expr.Expr { return e.Args }
func (JSONElements) LooksLikeFunction() bool { return false }
func (e JSONElements) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := checkChildren("JSONElements", children, len(e.Args)); err != nil {
		return nil, err
	}
	return rebuilt(e.Reconstruct(info, children))
}

func newJSONElements(info expr.Info, name string, arg expr.Expr) (JSONElements, error) {
	plan, err := sqltype.BindJSONElements(name, arg.ResultUsage(), info.Usage)
	if err != nil {
		return JSONElements{}, err
	}
	return JSONElements{info, plan, []expr.Expr{arg}}, nil
}

type JSONBElements struct {
	expr.Info
	Plan sqltype.JSONBElementsPlan
	Args []expr.Expr
}

func (e JSONBElements) Eval(c expr.Context) (sqltype.Value, error) {
	if _, err := evaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	return sqltype.Value{}, fmt.Errorf("stuntgres: unlifted JSONB elements set call")
}
func (e JSONBElements) Reconstruct(info expr.Info, args []expr.Expr) (JSONBElements, error) {
	if len(args) != 1 {
		return JSONBElements{}, fmt.Errorf("invalid JSONB elements arguments")
	}
	plan, err := sqltype.BindJSONBElements(e.Plan.Name(), args[0].ResultUsage(), info.Usage)
	return JSONBElements{info, plan, args}, err
}

// JSONBElements implements expr.Composite.
var _ expr.Composite = JSONBElements{}

func (e JSONBElements) Children() []expr.Expr { return e.Args }
func (JSONBElements) LooksLikeFunction() bool { return false }
func (e JSONBElements) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := checkChildren("JSONBElements", children, len(e.Args)); err != nil {
		return nil, err
	}
	return rebuilt(e.Reconstruct(info, children))
}
func NewJSONBElements(info expr.Info, name string, arg expr.Expr) (JSONBElements, error) {
	plan, err := sqltype.BindJSONBElements(name, arg.ResultUsage(), info.Usage)
	if err != nil {
		return JSONBElements{}, err
	}
	return JSONBElements{info, plan, []expr.Expr{arg}}, nil
}

func (e JSONKeys) IntrinsicVolatility() expr.Volatility      { return expr.Immutable }
func (e JSONEach) IntrinsicVolatility() expr.Volatility      { return expr.Immutable }
func (e JSONElements) IntrinsicVolatility() expr.Volatility  { return expr.Immutable }
func (e JSONBElements) IntrinsicVolatility() expr.Volatility { return expr.Immutable }

func (e JSONKeys) PlanningFold() expr.Fold      { return expr.FoldNever }
func (e JSONEach) PlanningFold() expr.Fold      { return expr.FoldNever }
func (e JSONElements) PlanningFold() expr.Fold  { return expr.FoldNever }
func (e JSONBElements) PlanningFold() expr.Fold { return expr.FoldNever }

var _ expr.Renderable = JSONKeys{}

// Render implements expr.Renderable.
func (e JSONKeys) Render() (expr.Rendering, error) {
	spec := callRendering("JSONKeys "+e.Plan.Name(), e.Args, e.Plan.Name(), e.Args[:1])
	spec.Quote = expr.QuoteWhenNeeded
	spec.Replay.Validate = unsupportedReplay
	return spec, nil
}

var _ expr.Renderable = JSONBElements{}

// Render implements expr.Renderable.
func (e JSONBElements) Render() (expr.Rendering, error) {
	spec := callRendering("JSONBElements "+e.Plan.Name(), e.Args, e.Plan.Name(), e.Args[:1])
	spec.Quote = expr.QuoteWhenNeeded
	spec.Replay.Validate = unsupportedReplay
	return spec, nil
}

var _ expr.Renderable = JSONEach{}

// Render implements expr.Renderable.
func (e JSONEach) Render() (expr.Rendering, error) {
	spec := callRendering("JSONEach "+e.Plan.Name(), e.Args, e.Plan.Name(), e.Args[:1])
	spec.Quote = expr.QuoteWhenNeeded
	spec.Replay.Validate = unsupportedReplay
	return spec, nil
}

var _ expr.Renderable = JSONElements{}

// Render implements expr.Renderable.
func (e JSONElements) Render() (expr.Rendering, error) {
	spec := callRendering("JSONElements "+e.Plan.Name(), e.Args, e.Plan.Name(), e.Args[:1])
	spec.Quote = expr.QuoteWhenNeeded
	spec.Replay.Validate = unsupportedReplay
	return spec, nil
}

// SameGroup implements expr.GroupIdentity.
func (e JSONKeys) SameGroup(other expr.Expr, same func(a, b expr.Expr) bool, definition bool) bool {
	o, ok := other.(JSONKeys)
	return ok && e.Plan == o.Plan && len(e.Args) == 1 && len(o.Args) == 1 && same(e.Args[0], o.Args[0])
}

// SameGroup implements expr.GroupIdentity.
func (e JSONBElements) SameGroup(other expr.Expr, same func(a, b expr.Expr) bool, definition bool) bool {
	o, ok := other.(JSONBElements)
	return ok && e.Plan == o.Plan && len(e.Args) == 1 && len(o.Args) == 1 && same(e.Args[0], o.Args[0])
}

// SameGroup implements expr.GroupIdentity.
func (e JSONEach) SameGroup(other expr.Expr, same func(a, b expr.Expr) bool, definition bool) bool {
	o, ok := other.(JSONEach)
	return ok &&
		e.Plan.Name() == o.Plan.Name() &&
		sqltype.SameRecordUsage(e.ResultUsage(), o.ResultUsage()) &&
		len(e.Args) == 1 &&
		len(o.Args) == 1 &&
		same(e.Args[0], o.Args[0])
}

// SameGroup implements expr.GroupIdentity.
func (e JSONElements) SameGroup(other expr.Expr, same func(a, b expr.Expr) bool, definition bool) bool {
	o, ok := other.(JSONElements)
	return ok && e.Plan == o.Plan && len(e.Args) == 1 && len(o.Args) == 1 && same(e.Args[0], o.Args[0])
}

// PreflightFold implements expr.Preflighting.
func (e JSONKeys) PreflightFold() expr.Preflight { return expr.PreflightChildren }

// PreflightFold implements expr.Preflighting.
func (e JSONBElements) PreflightFold() expr.Preflight { return expr.PreflightChildren }

// PreflightFold implements expr.Preflighting.
func (e JSONEach) PreflightFold() expr.Preflight { return expr.PreflightChildren }

// PreflightFold implements expr.Preflighting.
func (e JSONElements) PreflightFold() expr.Preflight { return expr.PreflightChildren }

// Substitute implements expr.Substitutable.
func (e JSONKeys) Substitute(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := checkChildren("JSONKeys", children, len(e.Args)); err != nil {
		return nil, err
	}
	e.Info, e.Args = info, children
	return e, nil
}

// Substitute implements expr.Substitutable.
func (e JSONEach) Substitute(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := checkChildren("JSONEach", children, len(e.Args)); err != nil {
		return nil, err
	}
	e.Info, e.Args = info, children
	return e, nil
}

// Substitute implements expr.Substitutable.
func (e JSONElements) Substitute(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := checkChildren("JSONElements", children, len(e.Args)); err != nil {
		return nil, err
	}
	e.Info, e.Args = info, children
	return e, nil
}

// Substitute implements expr.Substitutable.
func (e JSONBElements) Substitute(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := checkChildren("JSONBElements", children, len(e.Args)); err != nil {
		return nil, err
	}
	e.Info, e.Args = info, children
	return e, nil
}

func (e JSONKeys) Written(kind expr.WrittenKind) (expr.WrittenOperands, bool, error) {
	if kind != expr.WrittenFunction {
		return expr.WrittenOperands{}, false, nil
	}
	args := e.Children()
	return expr.WrittenOperands{Args: args, Count: len(args)}, true, nil
}

func (e JSONEach) Written(kind expr.WrittenKind) (expr.WrittenOperands, bool, error) {
	if kind != expr.WrittenFunction {
		return expr.WrittenOperands{}, false, nil
	}
	args := e.Children()
	return expr.WrittenOperands{Args: args, Count: len(args)}, true, nil
}

func (e JSONElements) Written(kind expr.WrittenKind) (expr.WrittenOperands, bool, error) {
	if kind != expr.WrittenFunction {
		return expr.WrittenOperands{}, false, nil
	}
	args := e.Children()
	return expr.WrittenOperands{Args: args, Count: len(args)}, true, nil
}

func (e JSONBElements) Written(kind expr.WrittenKind) (expr.WrittenOperands, bool, error) {
	if kind != expr.WrittenFunction {
		return expr.WrittenOperands{}, false, nil
	}
	args := e.Children()
	return expr.WrittenOperands{Args: args, Count: len(args)}, true, nil
}
