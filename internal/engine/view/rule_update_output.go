package view

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"

	"stuntgres/internal/sqlstate"
)

// Match PostgreSQL's lexical PARAM_MULTIEXPR check at actual NEW substitution.
// A scalar SubLink is a graph boundary, not a reason to inspect its query here.
func ValidateRuleNewUpdateOutput(recipe expr.Expr) error {
	found := false
	plan.WalkExpression(recipe, func(node expr.Expr) {
		switch n := node.(type) {
		case plan.UpdateOutputExpr:
			found = true
		case plan.SubqueryExpr:
			found = found || n.UpdateWidth != 0
		}
	})
	if found {
		return sqlstate.New("0A000", "NEW variables in ON UPDATE rules cannot reference columns that are part of a multiple assignment in the subject UPDATE command")
	}
	return nil
}
