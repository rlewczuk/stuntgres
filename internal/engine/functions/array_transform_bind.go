package functions

import (
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// arrayTransformNames are the array transform functions.
var arrayTransformNames = [...]string{"array_append", "array_prepend", "array_cat", "array_fill", "array_reverse", "array_sort", "trim_array", "array_to_string"}

// bindArrayTransform binds the array transform functions. Named arguments
// are admitted only for array_sort's three formals.
func bindArrayTransform(b Binder, raw parser.FunctionExpr) (expr.Expr, error) {
	operands, err := analyzeArrayArguments(b, raw)
	if err != nil {
		return nil, err
	}
	visible, err := b.BuiltinVisible(raw.Name)
	if err != nil {
		return nil, err
	}
	signature := func() (expr.Expr, error) { return nil, arraySignatureError(b, raw, operands) }
	if raw.Within {
		// Ordered-set lookup includes the ORDER BY inputs in the signature.
		// No selected transform has an ordered-set overload.
		for _, key := range raw.Order {
			o, err := b.AnalyzeArgument(key.Expr, AnalysisRequest{Intent: ComparisonArgument})
			if err != nil {
				return nil, err
			}
			operands = append(operands, o)
		}
		return signature()
	}
	kind := arrayTransformFunction(raw.Name.Parts[len(raw.Name.Parts)-1].Text)
	if !visible || !kind.Arity(len(operands)) {
		return signature()
	}
	slots, labels, valid := arrayTransformSlots(raw, kind, len(operands))
	if !valid {
		return signature()
	}
	return FinishArrayTransform(b, raw, kind, operands, slots, labels, false, signature)
}

// FinishArrayTransform selects and coerces a transform's formals. The ||
// operator reaches it in operator mode with already analyzed operands.
func FinishArrayTransform(
	b Binder,
	raw parser.FunctionExpr,
	kind arrayTransformKind,
	operands []Argument,
	slots [3]uint8,
	labels [3]string,
	operator bool,
	signature func() (expr.Expr, error),
) (expr.Expr, error) {
	var formal [3]Argument
	for i, o := range operands {
		formal[slots[i]] = o
	}
	var targets [3]sqltype.Usage
	var result sqltype.Usage
	compatible := kind == ArrayAppend || kind == ArrayPrepend || kind == ArrayConcatenate
	if compatible {
		arrays := [2]bool{kind != ArrayPrepend, kind != ArrayAppend}
		var ok bool
		_, ok = compatibleArrayTargets(b, formal[:len(operands)], arrays[:], targets[:len(operands)], true)
		if !ok {
			return signature()
		}
	} else {
		u := formal[0].Usage
		if kind == ArrayFill {
			if u.Type != nil {
				array, ok := b.ArrayType(u.Type)
				if !ok {
					return nil, expr.ErrorAt("42704", "could not find array type for data type "+ArrayTypeName(b, u.Type), parser.Position{})
				}
				if !array.Concrete() {
					return signature()
				}
				result = array.Usage()
				targets[0] = u
			}
			integer, ok := b.ArrayType(b.Type(sqltype.Int4))
			if !ok {
				return nil, fmt.Errorf("stuntgres: missing integer array association")
			}
			targets[1], targets[2] = integer.Usage(), integer.Usage()
		} else {
			var ok bool
			targets[0], ok = arrayInputTarget(u, true)
			if !ok {
				return signature()
			}
			switch kind {
			case ArraySort:
				targets[1], targets[2] = b.Type(sqltype.Bool).Usage(), b.Type(sqltype.Bool).Usage()
			case arrayTrim:
				targets[1] = b.Type(sqltype.Int4).Usage()
			case ArrayToString:
				targets[1], targets[2] = b.Type(sqltype.Text).Usage(), b.Type(sqltype.Text).Usage()
			}
		}
	}
	// Probe every known edge before importing any unknown literal or parameter.
	if !knownCallEdges(b, formal[:len(operands)], targets[:len(operands)]) {
		return signature()
	}
	if kind != ArrayFill {
		var ok bool
		result, ok = arrayTransformResult(b, kind, targets[:len(operands)])
		if !ok {
			return signature()
		}
	}
	name := kind.Name()
	if !operator {
		if raw.Star {
			return nil, expr.ErrorAt("42809", name+"(*) specified, but "+qualifiedName(raw.Name)+" is not an aggregate function", raw.Pos)
		}
		if err := CallDecorationError(raw); err != nil {
			return nil, err
		}
	}
	if targets[0].Type == nil {
		return nil, expr.ErrorAt("42804", "could not determine polymorphic type because input has type unknown", parser.Position{})
	}
	args := make([]expr.Expr, len(operands))
	properties := expr.Properties{}
	for i, o := range operands {
		target := targets[slots[i]]
		arg := o.Expression
		if !target.CatalogNullUsage() {
			var err error
			arg, err = b.CoerceArgument(o, CoercionRequest{Intent: ConditionalArgument, Target: target, Label: name})
			if err != nil {
				return nil, err
			}
		}
		args[i] = arg
		properties = expr.MergeProperties(properties, arg.Properties())
	}
	if kind == ArrayToString {
		properties.Volatility = max(properties.Volatility, expr.Stable)
		if targets[0].Type.ContainsCatalogIdentifier() {
			b.NoteCatalogText()
		}
	}
	info := b.Info(result, raw.Pos, properties)
	if result.Collation.ID != 0 {
		var err error
		info, err = b.CollatedInfo(info, args...)
		if err != nil {
			return nil, err
		}
	}
	// Capture the selected released formal family, not the concrete coerced
	// array/element types or the written order of named sort arguments.
	var inputs [3]sqltype.ID
	switch kind {
	case ArrayAppend:
		inputs[0], inputs[1] = sqltype.AnyCompatibleArray, sqltype.AnyCompatible
	case ArrayPrepend:
		inputs[0], inputs[1] = sqltype.AnyCompatible, sqltype.AnyCompatibleArray
	case ArrayConcatenate:
		inputs[0], inputs[1] = sqltype.AnyCompatibleArray, sqltype.AnyCompatibleArray
	case ArrayFill:
		inputs[0], inputs[1], inputs[2] = sqltype.AnyElement, sqltype.Int4Array, sqltype.Int4Array
	case arrayReverse:
		inputs[0] = sqltype.AnyArray
	case ArraySort:
		inputs[0], inputs[1], inputs[2] = sqltype.AnyArray, sqltype.Bool, sqltype.Bool
	case arrayTrim:
		inputs[0], inputs[1] = sqltype.AnyArray, sqltype.Int4
	case ArrayToString:
		inputs[0], inputs[1], inputs[2] = sqltype.AnyArray, sqltype.Text, sqltype.Text
	}
	var err error
	if operator {
		info, err = b.BuiltinOperatorRoutineInfo(info, "||", inputs[0], inputs[1])
	} else {
		info, err = b.BuiltinRoutineInfo(info, ArrayRoutineProvider, name, inputs[:len(args)]...)
	}
	if err != nil {
		return nil, err
	}
	e := ArrayTransform{
		Info: info, Kind: kind, Args: args, Slots: slots, Labels: labels, Namespace: arrayNamespace(raw.Name), Operator: operator,
	}
	if kind == ArraySort && !targets[0].CatalogNullUsage() {
		if err := b.CaptureComparisonInput(targets[0].Type); err != nil {
			return nil, err
		}
		first := e.Formal(0)
		input := b.Info(first.ResultUsage(), raw.Pos, properties)
		var err error
		input, err = b.CollatedInfo(input, first)
		if err != nil {
			return nil, err
		}
		e.Sort, err = sqltype.BindArraySort(targets[0].Type, input.Usage.Collation, input.CollationConflict)
		if err != nil {
			return nil, err
		}
		if e.Sort.SessionDependent() {
			e.Property.Volatility = max(e.Property.Volatility, expr.Stable)
		}
	}
	return e, e.Validate()
}

func arrayTransformSlots(raw parser.FunctionExpr, kind arrayTransformKind, count int) ([3]uint8, [3]string, bool) {
	slots, labels := [3]uint8{0, 1, 2}, [3]string{}
	if len(raw.ArgNames) == 0 {
		return slots, labels, true
	}
	if kind != ArraySort || count < 2 || count > 3 {
		return slots, labels, false
	}
	roster := [3]string{"array", "descending", "nulls_first"}
	mapped, ok := namedSlots(raw, roster[:count], count)
	if !ok {
		return slots, labels, false
	}
	for i := range count {
		slots[i], labels[i] = uint8(mapped[i]), raw.ArgNames[i].Text
	}
	return slots, labels, true
}

func namedArrayTransform(b callTypeContext, raw parser.FunctionExpr, args []Argument, declared []sqltype.Usage) ([]sqltype.Usage, []sqltype.Usage, bool) {
	kind := arrayTransformFunction(raw.Name.Parts[len(raw.Name.Parts)-1].Text)
	slots, _, valid := arrayTransformSlots(raw, kind, len(args))
	if !valid || kind != ArraySort || len(declared) != len(args) {
		return nil, nil, false
	}
	var formal [3]Argument
	var targets [3]sqltype.Usage
	copy(targets[:], declared)
	for i, arg := range args {
		formal[slots[i]] = arg
	}
	if !probeArrayTransform(b, raw, formal[:len(args)], declared, targets[:len(args)]) {
		return nil, nil, false
	}
	storage := make([]sqltype.Usage, 2*len(args))
	inputs, written := storage[:len(args):len(args)], storage[len(args):]
	for i := range args {
		inputs[i], written[i] = declared[slots[i]], targets[slots[i]]
	}
	return inputs, written, true
}

func arrayTransformResult(b callTypeContext, kind arrayTransformKind, targets []sqltype.Usage) (sqltype.Usage, bool) {
	switch kind {
	case ArrayPrepend:
		return targets[1], true
	case ArrayFill:
		if targets[0].Type == nil {
			return sqltype.Usage{}, true
		}
		array, ok := b.ArrayType(targets[0].Type)
		if !ok || !array.Concrete() {
			return sqltype.Usage{}, false
		}
		return array.Usage(), true
	case ArrayToString:
		return b.Type(sqltype.Text).Usage(), true
	default:
		return targets[0], true
	}
}

func arrayTransformCallResult(b callTypeContext, raw parser.FunctionExpr, targets []sqltype.Usage) (sqltype.Usage, bool) {
	return arrayTransformResult(b, arrayTransformFunction(raw.Name.Parts[len(raw.Name.Parts)-1].Text), targets)
}
