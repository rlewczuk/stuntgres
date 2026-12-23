package analyze

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
)

var _ plan.SameIndexExpression = SameIndexExpression

// SameIndexExpression reports whether query computes the same as definition,
// a key or predicate of an index, whose columns have frame 1; those of query
// have frame. Comparisons that compute the same are equal, whichever routine or
// syntax names them.
func SameIndexExpression(query, definition expr.Expr, frame uint32) bool {
	comparison := QueryTargetComparison{Frames: [][2]uint32{{frame, 1}}}
	return (*Binder)(nil).sameGroupExpressionIn(query, definition, &comparison, nil)
}
