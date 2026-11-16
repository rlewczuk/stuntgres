package functions

import (
	"fmt"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

type RegexpCall struct {
	expr.Info
	Plan         sqltype.RegexpPlan
	Args         []expr.Expr
	WrittenSlots [7]uint8
	Labels       [7]string
	Citext       *CitextRegexpCapture
}
type Regexp struct{ RegexpCall }
type RegexpSet struct{ RegexpCall }

func (call RegexpCall) evaluateArguments(c expr.Context) ([7]sqltype.Value, error) {
	var values [7]sqltype.Value
	if _, err := evaluationContext(c); err != nil {
		return values, err
	}
	for _, slot := range call.WrittenSlots[:len(call.Args)] {
		value, err := call.Args[slot].Eval(c)
		if err != nil {
			c.FunctionRegexExecution().Reset()
			return values, err
		}
		values[slot] = value
	}
	return values, nil
}
func (e Regexp) Eval(c expr.Context) (sqltype.Value, error) {
	values, err := e.evaluateArguments(c)
	if err != nil {
		return sqltype.Value{}, err
	}
	body, err := e.EnterRoutine(c, values[:len(e.Args)])
	if err != nil {
		return sqltype.Value{}, err
	}
	defer body.Leave()
	value, err := e.Plan.Evaluate(c.FunctionContext(), values, c.FunctionRegexExecution())
	return value, e.citextError(c, err)
}
func (e RegexpSet) Eval(c expr.Context) (sqltype.Value, error) {
	if _, err := evaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	return sqltype.Value{}, fmt.Errorf("stuntgres: unlifted regular expression set call")
}
func (e RegexpSet) EvalSet(c expr.Context) ([]sqltype.Value, error) {
	values, err := e.evaluateArguments(c)
	if err != nil {
		return nil, err
	}
	body, err := e.EnterRoutine(c, values[:len(e.Args)])
	if err != nil {
		return nil, err
	}
	defer body.Leave()
	valuesOut, err := e.Plan.EvaluateSet(c.FunctionContext(), values, c.FunctionRegexExecution())
	return valuesOut, e.citextError(c, err)
}
func newRegexpCall(info expr.Info, name string, args []expr.Expr, writtenSlots [7]uint8, labels [7]string, collation sqltype.CollationRef, conflict bool) (RegexpCall, error) {
	usages := make([]sqltype.Usage, len(args))
	for i, arg := range args {
		usages[i] = arg.ResultUsage()
	}
	plan, err := sqltype.BindRegexpFunction(name, usages, info.Usage, collation, conflict)
	return RegexpCall{Info: info, Plan: plan, Args: args, WrittenSlots: writtenSlots, Labels: labels}, err
}
func (call RegexpCall) Reconstruct(info expr.Info, args []expr.Expr, collation sqltype.CollationRef, conflict bool) (RegexpCall, error) {
	if call.Citext != nil {
		return NewCitextRegexpCall(info, call.Plan.Name(), args, call.WrittenSlots, call.Labels, *call.Citext)
	}
	return newRegexpCall(info, call.Plan.Name(), args, call.WrittenSlots, call.Labels, collation, conflict)
}
func RegexpSignature(name string, n int, replaceFlags bool) (labels [7]string, types [7]sqltype.ID, result sqltype.ID, valid bool) {
	labels = [7]string{"string", "pattern"}
	types = [7]sqltype.ID{sqltype.Text, sqltype.Text}
	result = sqltype.Text
	valid = n >= 2 && n <= 7
	switch name {
	case "regexp_count":
		valid = valid && n <= 4
		labels[2], labels[3] = "start", "flags"
		types[2], types[3] = sqltype.Int4, sqltype.Text
		result = sqltype.Int4
	case "regexp_instr":
		labels = [7]string{"string", "pattern", "start", "N", "endoption", "flags", "subexpr"}
		types = [7]sqltype.ID{sqltype.Text, sqltype.Text, sqltype.Int4, sqltype.Int4, sqltype.Int4, sqltype.Text, sqltype.Int4}
		result = sqltype.Int4
	case "regexp_substr":
		valid = valid && n <= 6
		labels = [7]string{"string", "pattern", "start", "N", "flags", "subexpr"}
		types = [7]sqltype.ID{sqltype.Text, sqltype.Text, sqltype.Int4, sqltype.Int4, sqltype.Text, sqltype.Int4}
	case "regexp_like", "regexp_match", "regexp_matches", "regexp_split_to_array", "regexp_split_to_table":
		valid = valid && n <= 3
		labels[2] = "flags"
		types[2] = sqltype.Text
		if name == "regexp_like" {
			result = sqltype.Bool
		}
		if name == "regexp_match" || name == "regexp_matches" || name == "regexp_split_to_array" {
			result = 1009
		}
	case "regexp_replace":
		valid = valid && n >= 3 && n <= 6
		labels = [7]string{"string", "pattern", "replacement", "start", "N", "flags"}
		types = [7]sqltype.ID{sqltype.Text, sqltype.Text, sqltype.Text, sqltype.Int4, sqltype.Int4, sqltype.Text}
		if n == 4 && replaceFlags {
			labels[3] = "flags"
			types[3] = sqltype.Text
		}
	default:
		valid = false
	}
	return
}

func regexpReplaceSelection(raw parser.FunctionExpr, args []Argument) (flags bool, probe *Argument) {
	if raw.Name.Parts[len(raw.Name.Parts)-1].Text != "regexp_replace" || len(args) != 4 {
		return true, nil
	}
	for i, argument := range args {
		if len(raw.ArgNames) > i && raw.ArgNames[i].Text == "start" {
			return false, nil
		}
		if i == 3 && (len(raw.ArgNames) == 0 || raw.ArgNames[i].Text == "") && argument.Usage.Type != nil {
			return true, &args[i]
		}
	}
	return true, nil
}
func regexpReplaceFlags(source, integer sqltype.Usage) bool {
	_, err := sqltype.PlanCoercion(source, integer, sqltype.Implicit)
	return err != nil
}
func RegexpSlots(raw parser.FunctionExpr, roster [7]string, count int) (written [7]uint8, labels [7]string, valid bool) {
	var supplied [7]bool
	for i := 0; i < count; i++ {
		slot := i
		if len(raw.ArgNames) > 0 && raw.ArgNames[i].Text != "" {
			slot = -1
			for j, label := range roster[:count] {
				if label == raw.ArgNames[i].Text {
					slot = j
					break
				}
			}
		}
		if slot < 0 || supplied[slot] {
			return written, labels, false
		}
		supplied[slot] = true
		written[i] = uint8(slot)
		if len(raw.ArgNames) > 0 {
			labels[i] = raw.ArgNames[i].Text
		}
	}
	return written, labels, true
}
func regexpCompatible(source, target sqltype.Usage) bool {
	if source.Type == nil {
		return true
	}
	_, err := sqltype.PlanCoercion(source, target, sqltype.Implicit)
	return err == nil
}
func coerceRegexpArguments(b argumentCoercer, operands []Argument, written [7]uint8, targets [7]sqltype.Usage) ([]expr.Expr, error) {
	args := make([]expr.Expr, len(operands))
	for i, operand := range operands {
		slot := written[i]
		target := targets[slot]
		intent := ExactFormalArgument
		if target.Type.ID() == sqltype.Text {
			intent = CollatedTextFormalArgument
			if operand.Usage.Collation.ID != 0 {
				target.Collation = operand.Usage.Collation
			}
		}
		argument, err := b.CoerceArgument(operand, CoercionRequest{Intent: intent, Target: target})
		if err != nil {
			return nil, err
		}
		args[slot] = argument
	}
	return args, nil
}
func RegexpStageDependent(name string) bool {
	kind := sqltype.RegexpFunctionKind(name)
	return kind == sqltype.RegexpMatches || kind == sqltype.RegexpSplitTable
}

// Regexp and RegexpSet implement expr.Composite. Rebuild keeps the bound input
// collation and returns the same wrapper type.
var (
	_ expr.Composite = Regexp{}
	_ expr.Composite = RegexpSet{}
)

func (call RegexpCall) Children() []expr.Expr { return call.Args }
func (call RegexpCall) rebuild(info expr.Info, children []expr.Expr) (RegexpCall, error) {
	if err := checkChildren("Regexp", children, len(call.Args)); err != nil {
		return call, err
	}
	return call.Reconstruct(info, children, call.Plan.Collation(), call.Plan.Conflict())
}
func (e Regexp) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	call, err := e.rebuild(info, children)
	if err != nil {
		return nil, err
	}
	return Regexp{call}, nil
}
func (e RegexpSet) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	call, err := e.rebuild(info, children)
	if err != nil {
		return nil, err
	}
	return RegexpSet{call}, nil
}

func (RegexpSet) LooksLikeFunction() bool { return false }

func (call RegexpCall) IntrinsicVolatility() expr.Volatility { return expr.Immutable }

func (e RegexpSet) PlanningFold() expr.Fold { return expr.FoldNever }

func (e Regexp) ValidateStoredProvider() error    { return e.validateCitext() }
func (e RegexpSet) ValidateStoredProvider() error { return e.validateCitext() }

// retag recomputes the input collation from the retagged arguments. It runs
// even when nothing changed, as the stored call is always revalidated.
func (call RegexpCall) retag(info expr.Info, children []expr.Expr, env expr.Retag) (RegexpCall, error) {
	input, err := env.Collated(expr.Info{Usage: children[0].ResultUsage(), Pos: info.Pos}, children...)
	if err != nil {
		return call, err
	}
	if call.Citext != nil {
		capture := *call.Citext
		capture.Text.Type = env.Type(capture.Text.Type)
		capture.Text.Collation, err = env.Collation(capture.Text.Collation)
		if err != nil {
			return call, err
		}
		call.Citext = &capture
	}
	return call.Reconstruct(info, children, input.Usage.Collation, input.CollationConflict)
}
func (e Regexp) Retag(info expr.Info, children []expr.Expr, changed bool, env expr.Retag) (expr.Expr, bool, error) {
	call, err := e.retag(info, children, env)
	return retagged(Regexp{call}, changed, err)
}
func (e RegexpSet) Retag(info expr.Info, children []expr.Expr, changed bool, env expr.Retag) (expr.Expr, bool, error) {
	call, err := e.retag(info, children, env)
	return retagged(RegexpSet{call}, changed, err)
}

var _ expr.Renderable = Regexp{}

// Render implements expr.Renderable.
func (e Regexp) Render() (expr.Rendering, error) {
	if e.Citext != nil {
		return e.citextRendering()
	}
	return e.RegexpCall.rendering("Regexp "), nil
}

var _ expr.Renderable = RegexpSet{}

// Render implements expr.Renderable.
func (e RegexpSet) Render() (expr.Rendering, error) {
	spec := e.RegexpCall.rendering("RegexpSet ")
	if e.Citext != nil {
		spec, err := e.citextRendering()
		spec.Replay.Validate = unsupportedReplay
		return spec, err
	}
	spec.Replay.Validate = unsupportedReplay
	return spec, nil
}

// rendering lists the written arguments with their labels.
func (call RegexpCall) rendering(tree string) expr.Rendering {
	args := make([]expr.RenderArg, len(call.Args))
	for i, slot := range call.WrittenSlots[:len(call.Args)] {
		args[i] = expr.RenderArg{Expr: call.Args[slot], Label: call.Labels[i]}
	}
	return writtenCall(tree+call.Plan.Name(), call.Args, call.Plan.Name(), args, false)
}

// SameGroup implements expr.GroupIdentity.
func (e Regexp) SameGroup(other expr.Expr, same func(a, b expr.Expr) bool, definition bool) bool {
	o, ok := other.(Regexp)
	return ok && e.RegexpCall.sameGroup(o.RegexpCall, same)
}

// SameGroup implements expr.GroupIdentity.
func (e RegexpSet) SameGroup(other expr.Expr, same func(a, b expr.Expr) bool, definition bool) bool {
	o, ok := other.(RegexpSet)
	return ok && e.RegexpCall.sameGroup(o.RegexpCall, same)
}

func (c RegexpCall) sameGroup(other RegexpCall, same func(a, b expr.Expr) bool) bool {
	if c.Plan != other.Plan || len(c.Args) != len(other.Args) {
		return false
	}
	if c.Citext != nil || other.Citext != nil {
		if c.Citext == nil || other.Citext == nil || *c.Citext != *other.Citext || c.RoutineReference != other.RoutineReference {
			return false
		}
	}
	for i, arg := range c.Args {
		if !same(arg, other.Args[i]) {
			return false
		}
	}
	return true
}

// PreflightFold implements expr.Preflighting.
func (e RegexpSet) PreflightFold() expr.Preflight { return expr.PreflightChildren }

// PreflightFold implements expr.Preflighting.
func (e Regexp) PreflightFold() expr.Preflight {
	if e.Citext != nil {
		return expr.PreflightRegexNullOrEvaluate
	}
	return expr.PreflightEvaluate
}

// LooksLikeFunction implements expr.FunctionSyntax.
func (e Regexp) LooksLikeFunction() bool { return true }

// Substitute implements expr.Substitutable.
func (e Regexp) Substitute(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := checkChildren("Regexp", children, len(e.Args)); err != nil {
		return nil, err
	}
	e.Info, e.Args = info, children
	return e, nil
}

// Substitute implements expr.Substitutable.
func (e RegexpSet) Substitute(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := checkChildren("Regexp", children, len(e.Args)); err != nil {
		return nil, err
	}
	e.Info, e.Args = info, children
	return e, nil
}

// ClosureTransparent implements expr.ClosureTransparent.
func (e Regexp) ClosureTransparent() {}

func (e RegexpCall) Written(kind expr.WrittenKind) (expr.WrittenOperands, bool, error) {
	if kind != expr.WrittenFunction {
		return expr.WrittenOperands{}, false, nil
	}
	if err := e.validateCitext(); err != nil {
		return expr.WrittenOperands{}, true, err
	}
	capture, ok, err := writtenSlots(e.Args, e.WrittenSlots[:], len(e.Args), len(e.Args))
	capture.SelectedImplicit = e.Citext != nil
	return capture, ok, err
}

func (e RegexpCall) WrittenOperand(written int) (expr.Expr, error) {
	return writtenSlotAt(e.Args, e.WrittenSlots[:], len(e.Args), len(e.Args), written)
}

func namedRegexp(b callTypeContext, raw parser.FunctionExpr, args []Argument, declared []sqltype.Usage) ([]sqltype.Usage, []sqltype.Usage, bool) {
	if raw.Variadic || len(args) > 7 {
		return nil, nil, false
	}
	flags, probe := regexpReplaceSelection(raw, args)
	if probe != nil {
		flags = !b.CanCoerce(probe.Usage, b.Type(sqltype.Int4).Usage(), sqltype.Implicit)
	}
	labels, types, _, valid := RegexpSignature(raw.Name.Parts[len(raw.Name.Parts)-1].Text, len(args), flags)
	if !valid || !declaredTypes(declared, types[:len(args)]) {
		return nil, nil, false
	}
	written, _, valid := RegexpSlots(raw, labels, len(args))
	if !valid {
		return nil, nil, false
	}
	var slots [7]int
	for i := range args {
		slots[i] = int(written[i])
	}
	return namedInputs(b, args, declared, slots[:len(args)])
}
