package functions

import (
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// arraySearchNames are the anycompatible array search functions.
var arraySearchNames = [...]string{"array_position", "array_positions", "array_remove", "array_replace"}

// bindArraySearch binds the anycompatible array search functions. Visibility
// is resolved before argument analysis.
func bindArraySearch(b Binder, raw parser.FunctionExpr) (expr.Expr, error) {
	visible, err := b.BuiltinVisible(raw.Name)
	if err != nil {
		return nil, err
	}
	name := raw.Name.Parts[len(raw.Name.Parts)-1].Text
	operands, err := analyzeArraySearch(b, raw.Args)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(raw.Args))
	for i, o := range operands {
		names[i] = "unknown"
		if d := o.Usage.Type; d != nil {
			names[i] = ArrayTypeName(b, d)
		}
		names[i] = NamedArgumentType(raw, i, names[i])
	}
	if err := b.AnalyzeFilter(raw.Filter); err != nil {
		return nil, err
	}
	signature := func() (expr.Expr, error) { return nil, b.SignatureError(raw.Name, raw.Pos, names) }
	arity, valid := arraySearchArity(name, visible, len(raw.ArgNames) != 0, len(operands))
	if !valid {
		return signature()
	}
	var compatible [3]sqltype.Usage
	arrays := [3]bool{true, false, false}
	array, valid := compatibleArrayTargets(b, operands[:arity], arrays[:arity], compatible[:arity], false)
	if !valid {
		return signature()
	}
	common := compatible[1]
	var integer sqltype.Usage
	if name == "array_position" && len(operands) == 3 {
		integer = b.Type(sqltype.Int4).Usage()
	}
	targets, valid := selectArraySearch(name, operands, array, common, integer)
	if !valid {
		return signature()
	}
	switch {
	case raw.Star:
		return nil, expr.ErrorAt("42809", name+"(*) specified, but "+name+" is not an aggregate function", raw.Pos)
	case raw.Distinct:
		return nil, expr.ErrorAt("42809", "DISTINCT specified, but "+name+" is not an aggregate function", raw.Pos)
	case len(raw.Order) != 0:
		return nil, expr.ErrorAt("42809", "ORDER BY specified, but "+name+" is not an aggregate function", raw.Pos)
	case raw.Filter != nil:
		return nil, expr.ErrorAt("42809", "FILTER specified, but "+name+" is not an aggregate function", raw.Pos)
	case raw.Window != nil:
		return nil, expr.ErrorAt("42809", "OVER specified, but "+name+" is not a window function nor an aggregate function", raw.Pos)
	}
	args, err := finishArraySearch(b, name, operands, targets)
	if err != nil {
		return nil, err
	}
	result, valid := arraySearchResult(b, name, array)
	if !valid {
		return nil, fmt.Errorf("stuntgres: missing integer array association")
	}
	return ArraySearchNode(b, name, raw.Name, raw.Pos, result, args)
}

// ArraySearchNode builds an array search or membership node over coerced
// arguments, capturing the selected routine identity.
func ArraySearchNode(b Binder, name string, rawName parser.ObjectName, pos parser.Position, result sqltype.Usage, args []expr.Expr) (expr.Expr, error) {
	input, err := b.ComparisonInfo(args[0], args[1])
	if err != nil {
		return nil, err
	}
	if name == "array_replace" {
		input, err = b.CollatedInfo(input, args[2])
		if err != nil {
			return nil, err
		}
	}
	plan, err := sqltype.BindArraySearch(
		name,
		args[0].ResultUsage().Type.BaseType(),
		result.Type,
		b.Type(sqltype.Int4),
		input.Usage.Collation,
		input.CollationConflict,
	)
	if err != nil {
		return nil, err
	}
	properties := expr.Properties{}
	for _, arg := range args {
		properties = expr.MergeProperties(properties, arg.Properties())
	}
	if plan.SessionDependent() {
		properties.Volatility = max(properties.Volatility, expr.Stable)
	}
	info := b.Info(result, pos, properties)
	if result.Collation.ID != 0 {
		info, err = b.CollatedInfo(info, args...)
		if err != nil {
			return nil, err
		}
	}
	routineName, provider := name, ArrayRoutineProvider
	formal := [3]sqltype.ID{sqltype.AnyCompatibleArray, sqltype.AnyCompatible}
	if name == "array_position" && len(args) == 3 {
		formal[2] = sqltype.Int4
	} else if name == "array_replace" {
		formal[2] = sqltype.AnyCompatible
	} else if plan.Membership() {
		provider = OperatorRoutineProvider
		formal[0], formal[1] = sqltype.AnyArray, sqltype.AnyArray
		switch name {
		case "&&":
			routineName = "arrayoverlap"
		case "@>":
			routineName = "arraycontains"
		case "<@":
			routineName = "arraycontained"
		}
	}
	info, err = b.BuiltinRoutineInfo(info, provider, routineName, formal[:len(args)]...)
	if err != nil {
		return nil, err
	}
	return newArraySearch(info, plan, args, arrayNamespace(rawName)), nil
}

func arraySearchResult(b callTypeContext, name string, array sqltype.Usage) (sqltype.Usage, bool) {
	if name == "array_position" {
		return b.Type(sqltype.Int4).Usage(), true
	}
	if name == "array_positions" {
		positions, ok := b.ArrayType(b.Type(sqltype.Int4))
		if !ok {
			return sqltype.Usage{}, false
		}
		return positions.Usage(), true
	}
	return array, true
}

func arraySearchCallResult(b callTypeContext, raw parser.FunctionExpr, targets []sqltype.Usage) (sqltype.Usage, bool) {
	return arraySearchResult(b, raw.Name.Parts[len(raw.Name.Parts)-1].Text, targets[0])
}
