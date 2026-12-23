package functions

import (
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// bindJSONBDelete binds jsonb_delete(jsonb, text), (jsonb, integer) and
// (jsonb, VARIADIC text[]). The key formals are those of the `-` operator.
func bindJSONBDelete(b Binder, raw parser.FunctionExpr) (expr.Expr, error) {
	visible, err := b.BuiltinVisible(raw.Name)
	if err != nil {
		return nil, err
	}
	operands := make([]Argument, len(raw.Args))
	for i, arg := range raw.Args {
		operands[i], err = b.AnalyzeArgument(arg, AnalysisRequest{Intent: ComparisonArgument})
		if err != nil {
			return nil, err
		}
	}
	if len(raw.Args) > 100 {
		return nil, expr.ErrorAt("54023", "cannot pass more than 100 arguments to a function", raw.Pos)
	}
	signature := func() (expr.Expr, error) {
		names := make([]string, len(operands))
		for i, o := range operands {
			names[i] = NamedArgumentType(raw, i, typeNameOrUnknown(o.Usage.Type))
		}
		return nil, b.SignatureError(raw.Name, raw.Pos, names)
	}
	if len(raw.ArgNames) != 0 && len(raw.ArgNames) != len(raw.Args) {
		return nil, fmt.Errorf("invalid JSONB deletion labels")
	}
	failure := analyzeLabels(raw.ArgNames, raw.Args)
	switch failure.Kind {
	case positionalAfterNamed:
		return nil, expr.ErrorAt("42601", "positional argument cannot follow named argument", failure.Pos)
	case duplicateLabel:
		return nil, expr.ErrorAt("42601", fmt.Sprintf("argument name %q used more than once", failure.Name), failure.Pos)
	}
	if !visible || len(operands) < 2 || raw.Variadic && len(operands) != 2 || !jsonExtractLabels(raw) {
		return signature()
	}
	document := b.Type(sqltype.JSONB).Usage()
	// Separate keys are text elements of the variadic array; a single key
	// selects its formal as the operator does. Only the text[] declaration has
	// input names, so a labelled key can select nothing else.
	expanded := !raw.Variadic && len(operands) > 2
	labelled := len(raw.ArgNames) > 1 && raw.ArgNames[1].Text != ""
	key := b.Type(sqltype.Text).Usage()
	switch {
	case labelled:
		key, err = textArrayUsage(b, "stuntgres: missing text array association")
		if err != nil {
			return nil, err
		}
	case !expanded:
		key, err = jsonbDeleteKeyUsage(b, operands[1])
		if err != nil {
			return nil, err
		}
		if !raw.Variadic && key.Type.IsArray() {
			return signature()
		}
	}
	targets := make([]sqltype.Usage, len(operands))
	for i, o := range operands {
		targets[i] = key
		if i == 0 {
			targets[i] = document
		}
		if o.Usage.Type != nil {
			if _, err := sqltype.PlanCoercion(o.Usage, targets[i], sqltype.Implicit); err != nil {
				return signature()
			}
		}
	}
	e := JSONBDelete{Args: make([]expr.Expr, len(operands)), Variadic: raw.Variadic}
	if len(raw.ArgNames) > 0 {
		e.Labels = make([]string, len(operands))
		for i, n := range raw.ArgNames {
			e.Labels[i] = n.Text
		}
	}
	properties := expr.Properties{Volatility: expr.Immutable}
	for i, o := range operands {
		e.Args[i], err = b.CoerceArgument(o, CoercionRequest{Intent: ExactFormalArgument, Target: targets[i]})
		if err != nil {
			return nil, err
		}
		properties = expr.MergeProperties(properties, e.Args[i].Properties())
	}
	if err := CallDecorationError(raw); err != nil {
		return nil, err
	}
	formal := key
	if expanded {
		formal, err = textArrayUsage(b, "stuntgres: missing text array association")
		if err != nil {
			return nil, err
		}
	}
	e.Info = b.Info(document, raw.Pos, properties)
	e.Plan, err = sqltype.BindBinary("-", document, document, formal)
	if err != nil {
		return nil, err
	}
	// The declaration keeps its TEXT[] formal, not the expanded TEXT children.
	e.Info, err = b.BuiltinRoutineInfo(e.Info, OperatorRoutineProvider, "jsonb_delete", sqltype.JSONB, formal.Type.ID())
	if err != nil {
		return nil, err
	}
	return e, nil
}

// namedJSONBDelete maps named notation onto the variadic declaration, the only
// one of the three with input names.
func namedJSONBDelete(b callTypeContext, raw parser.FunctionExpr, args []Argument, declared []sqltype.Usage) ([]sqltype.Usage, []sqltype.Usage, bool) {
	if !raw.Variadic || len(args) != 2 || !jsonExtractLabels(raw) || !declaredTypes(declared, []sqltype.ID{sqltype.JSONB, sqltype.TextArray}) {
		return nil, nil, false
	}
	return namedInputs(b, args, declared, []int{0, 1})
}
