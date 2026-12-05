package stored

import (
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// The child mappings below are shared by the two scalar walkers, remapScalar and
// mapExpressionWithProcedure: each walker passes its own child callback.

// checkContextualOutput admits captured contextual analysis: immutable string or NULL literal
// syntax with no usage. It is not a persisted scalar value or a remappable object reference and
// owns no descriptor, so neither walker maps it; executable query validation still rejects it.
func checkContextualOutput(n plan.UnknownOutput) error {
	literal, ok := n.Raw.(parser.LiteralExpr)
	if !ok || n.ResultUsage() != (sqltype.Usage{}) || literal.Value.Kind != parser.StringValue && literal.Value.Kind != parser.NullValue {
		return fmt.Errorf("stuntgres: invalid contextual view output")
	}
	return nil
}

// mapEarthCheckChildren maps the DOMAIN VALUE of an earth CHECK and, for an on-surface check,
// its origin literal; both must keep their node types.
func mapEarthCheckChildren(n plan.EarthCheckExpr, child func(expr.Expr) (expr.Expr, bool, error)) (plan.EarthCheckExpr, error) {
	mapped, _, err := child(n.Value)
	if err != nil {
		return n, err
	}
	value, ok := mapped.(plan.DomainValueExpr)
	if !ok {
		return n, fmt.Errorf("stuntgres: foreign earth CHECK child")
	}
	n.Value = value
	if n.Kind != sqltype.EarthOnSurface {
		return n, nil
	}
	mapped, _, err = child(n.Origin)
	if err != nil {
		return n, err
	}
	origin, ok := mapped.(plan.LiteralExpr)
	if !ok {
		return n, fmt.Errorf("stuntgres: foreign earth CHECK origin")
	}
	n.Origin = origin
	return n, nil
}

// mapRowComparisonChildren maps each pair of a row comparison as a whole comparison node, then
// the composite expansions of both sides. The pair list is copied at its first change.
func mapRowComparisonChildren(
	n plan.RowComparisonExpr,
	child func(expr.Expr) (expr.Expr, bool, error),
) (plan.RowComparisonExpr, bool, error) {
	var pairs []plan.ComparisonExpr
	changed := false
	for i, pair := range n.Comparisons {
		next, replaced, err := child(pair)
		if err != nil {
			return n, false, err
		}
		if replaced {
			if pairs == nil {
				pairs = append([]plan.ComparisonExpr(nil), n.Comparisons...)
			}
			pairs[i] = next.(plan.ComparisonExpr)
			changed = true
		}
	}
	if pairs != nil {
		n.Comparisons = pairs
	}
	for side, expansions := range n.Expansions {
		var replaced bool
		var err error
		n.Expansions[side], replaced, err = plan.MapRowComparisonExpansions(expansions, child)
		if err != nil {
			return n, false, err
		}
		changed = changed || replaced
	}
	return n, changed, nil
}
