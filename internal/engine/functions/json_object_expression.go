package functions

import "stuntgres/internal/engine/expr"
import "stuntgres/internal/sqltype"

type textObjectDefinition struct {
	Result, Argument sqltype.ID
	Intent           coercionIntent
}

func resolveTextObject(name string, visible bool, count int) (textObjectDefinition, resolution) {
	if !visible || count < 1 || count > 2 {
		return textObjectDefinition{}, Missing
	}
	definition := textObjectDefinition{Result: sqltype.JSON, Argument: 1009, Intent: LikeArgument}
	if name == "jsonb_object" {
		definition.Result = sqltype.JSONB
	}
	return definition, Resolved
}
func textObjectArgumentsViable(arguments []Argument, target sqltype.Usage) bool {
	for _, argument := range arguments {
		if argument.Usage.Type != nil {
			if _, err := sqltype.PlanCoercion(argument.Usage, target, sqltype.Implicit); err != nil {
				return false
			}
		}
	}
	return true
}
func coerceTextObjectArguments(b argumentCoercer, arguments []Argument, target sqltype.Usage, intent coercionIntent) ([]expr.Expr, error) {
	args := make([]expr.Expr, len(arguments))
	for i, argument := range arguments {
		node, err := b.CoerceArgument(argument, CoercionRequest{Intent: intent, Target: target})
		if err != nil {
			return nil, err
		}
		args[i] = node
	}
	return args, nil
}
