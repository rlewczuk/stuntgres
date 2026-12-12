package functions

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// statisticsDescription is the fixed routine description for one statistics
// family. clearTypes and clearLabels are parallel and index the clear
// routine's formal slots; restoreTypes and restoreLabels describe the shared
// variadic restore form.
type statisticsDescription struct {
	restoreName   string
	clearName     string
	clearTypes    []sqltype.ID
	clearLabels   []string
	restoreTypes  []sqltype.ID
	restoreLabels []string
}

// statisticsBinding is one analyzed statistics call: written-order operands,
// the clear slot/label map and the selected routine identity. A clear call has
// at most the attribute clear's four formals, so the fixed arrays cover both
// nodes; restore calls leave slots zero and copy labels only when VARIADIC.
type statisticsBinding struct {
	args     []expr.Expr
	clear    bool
	variadic bool
	slots    [4]uint8
	labels   [4]string
	info     expr.Info
}

// Both families restore through one VARIADIC any (2276) input named kwargs.
var statisticsRestoreTypes = []sqltype.ID{2276}
var statisticsRestoreLabels = []string{"kwargs"}

// bindStatistics is the shared binder for both statistics families. The
// description supplies only the family data (names and formals); analysis order,
// the 100-argument limit, label validation, visibility/ResolutionOnly, operand
// intent and coercion, diagnostics, decorations and routine identity stay
// identical for both families.
func bindStatistics(b Binder, raw parser.FunctionExpr, spec statisticsDescription) (statisticsBinding, error) {
	var binding statisticsBinding
	name := raw.Name.Parts[len(raw.Name.Parts)-1].Text
	clear := name == spec.clearName
	intent := ProjectionArgument
	if clear {
		intent = ComparisonArgument
	}
	operands := make([]Argument, min(100, len(raw.Args)))
	names := make([]string, len(operands))
	for i, child := range raw.Args {
		a, err := b.AnalyzeArgument(child, AnalysisRequest{Intent: intent})
		if err != nil {
			return binding, err
		}
		if i < len(operands) {
			operands[i] = a
			names[i] = "unknown"
			if a.Usage.Type != nil {
				names[i] = b.DiagnosticTypeName(a.Usage.Type)
			}
			names[i] = NamedArgumentType(raw, i, names[i])
		}
	}
	if len(raw.Args) > 100 {
		return binding, expr.ErrorAt("54023", "cannot pass more than 100 arguments to a function", raw.Pos)
	}
	if err := ValidateCallSyntax(b, raw); err != nil {
		return binding, err
	}
	visible, err := b.BuiltinVisible(raw.Name)
	if err != nil {
		return binding, err
	}
	var slots [7]int
	valid := len(raw.Args) > 0
	if clear {
		slots, valid = namedSlots(raw, spec.clearLabels, len(spec.clearTypes))
		valid = valid && len(raw.Args) == len(spec.clearTypes) && !raw.Variadic
	} else {
		if raw.Variadic {
			slots, valid = namedSlots(raw, spec.restoreLabels, 1)
		} else {
			for _, label := range raw.ArgNames {
				if label.Text != "" {
					valid = false
				}
			}
		}
	}
	if !visible || !valid || raw.ResolutionOnly {
		return binding, b.SignatureError(raw.Name, raw.Pos, names)
	}
	binding.clear, binding.variadic = clear, raw.Variadic
	binding.args = make([]expr.Expr, len(operands))
	properties := expr.Properties{Volatility: expr.Volatile}
	for i, a := range operands {
		arg := a.Expression
		if clear {
			target := b.Type(spec.clearTypes[slots[i]]).Usage()
			if a.Usage.Type != nil {
				if _, failure := sqltype.PlanCoercion(a.Usage, target, sqltype.Implicit); failure != nil {
					return binding, b.SignatureError(raw.Name, raw.Pos, names)
				}
			}
			arg, err = b.CoerceArgument(a, CoercionRequest{Intent: ExactFormalArgument, Target: target})
			binding.slots[i] = uint8(slots[i])
		} else if a.Usage.Type == nil && !b.RetainUntypedParameter(arg) {
			arg, err = b.CoerceArgument(a, CoercionRequest{Intent: FinalizeArgument, Target: b.Type(sqltype.Text).Usage()})
		}
		if err != nil {
			return binding, err
		}
		if (clear || raw.Variadic) && len(raw.ArgNames) != 0 {
			binding.labels[i] = raw.ArgNames[i].Text
		}
		binding.args[i] = arg
		properties = expr.MergeProperties(properties, arg.Properties())
	}
	if raw.Variadic && (binding.args[0].ResultUsage().Type == nil || !binding.args[0].ResultUsage().Type.BaseType().IsArray()) {
		return binding, expr.ErrorAt("42804", "VARIADIC argument must be an array", raw.Args[0].SourcePosition())
	}
	if raw.Star {
		return binding, expr.ErrorAt("42809", name+"(*) specified, but "+name+" is not an aggregate function", raw.Pos)
	}
	if err := CallDecorationError(raw); err != nil {
		return binding, err
	}
	result := b.Type(sqltype.Bool)
	formal := spec.restoreTypes
	provider := VariadicRoutineProvider
	if clear {
		result = b.Type(sqltype.Void)
		formal = spec.clearTypes
		provider = CatalogRoutineProvider
	}
	binding.info, err = b.BuiltinRoutineInfo(b.Info(result.Usage(), raw.Pos, properties), provider, name, formal...)
	return binding, err
}

// namedStatistics is the shared applicability hook. It keeps the released
// clear branch free of raw.Variadic and ResolutionOnly checks; those belong to
// bind/analyzer admission and adding them would change overload selection.
func namedStatistics(b callTypeContext, raw parser.FunctionExpr, args []Argument, declared []sqltype.Usage, spec statisticsDescription) ([]sqltype.Usage, []sqltype.Usage, bool) {
	name := raw.Name.Parts[len(raw.Name.Parts)-1].Text
	if name == spec.clearName && declaredTypes(declared, spec.clearTypes) {
		return fixedNamedInputs(b, raw, args, declared, spec.clearLabels, len(spec.clearTypes))
	}
	if name == spec.restoreName && raw.Variadic && declaredTypes(declared, spec.restoreTypes) {
		return fixedNamedInputs(b, raw, args, declared, spec.restoreLabels, 1)
	}
	return nil, nil, false
}
