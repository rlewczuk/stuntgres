package exec

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// preflightLikeExpr is the plan.LikeExpr case of preflightCoercionNode.
func preflightLikeExpr(c *Context, e plan.LikeExpr, decisiveDefaults bool) (expr.Expr, bool, error) {
	left, lc, err := PreflightCoercionsWithPolicy(c, e.Left, decisiveDefaults)
	if err != nil {
		return nil, false, err
	}
	right, rc, err := PreflightCoercionsWithPolicy(c, e.Right, decisiveDefaults)
	if err != nil {
		return nil, false, err
	}
	e.Left, e.Right = left, right
	if RandomLiteralNull(left) || RandomLiteralNull(right) {
		return preflightValue(c, e.Info, sqltype.Null(e.Usage.Type), nil)
	}
	if canFoldPlanning(c, e, true) {
		value, err := FoldPlanningExpression(c, e)
		return preflightValue(c, e.Info, value, err)
	}
	return e, lc || rc, nil
}

// preflightRowComparisonExpr is the plan.RowComparisonExpr case of preflightCoercionNode.
func preflightRowComparisonExpr(c *Context, e plan.RowComparisonExpr) (expr.Expr, bool, error) {
	var pairs []plan.ComparisonExpr
	for i, pair := range e.Comparisons {
		left, leftChanged, err := PreflightCoercionsWithPolicy(c, pair.Left, false)
		if err != nil {
			return nil, false, err
		}
		right, rightChanged, err := PreflightCoercionsWithPolicy(c, pair.Right, false)
		if err != nil {
			return nil, false, err
		}
		// The pair belongs to the row's NULL-aware/lexicographic frontier,
		// not an independently foldable scalar comparison.
		if leftChanged || rightChanged {
			if pairs == nil {
				pairs = append([]plan.ComparisonExpr(nil), e.Comparisons...)
			}
			pair.Left, pair.Right = left, right
			pairs[i] = pair
		}
	}
	if pairs != nil {
		e.Comparisons = pairs
		return e, true, nil
	}
	return e, false, nil
}

// preflightComparisonExpr is the plan.ComparisonExpr case of preflightCoercionNode.
func preflightComparisonExpr(
	c *Context,
	e plan.ComparisonExpr,
	expression expr.Expr,
	decisiveDefaults bool,
) (expr.Expr, bool, error) {
	left, leftChanged, err := PreflightCoercionsWithPolicy(c, e.Left, decisiveDefaults)
	if err != nil {
		return nil, false, err
	}
	right, rightChanged, err := PreflightCoercionsWithPolicy(c, e.Right, decisiveDefaults)
	if err != nil {
		return nil, false, err
	}
	if decisiveDefaults {
		_, leftConstant := left.(plan.LiteralExpr)
		_, rightConstant := right.(plan.LiteralExpr)
		if leftConstant && rightConstant && !planningExecutionBarrier(c, e) {
			e.Left, e.Right = left, right
			value, err := FoldPlanningExpression(c, e)
			return preflightValue(c, e.Info, value, err)
		}
	}
	if leftChanged || rightChanged {
		e.Left, e.Right = left, right
		return e, true, nil
	}
	return expression, false, nil
}

// preflightBitwiseExpr is the plan.BitwiseExpr case of preflightCoercionNode.
func preflightBitwiseExpr(
	c *Context,
	e plan.BitwiseExpr,
	expression expr.Expr,
	decisiveDefaults bool,
) (expr.Expr, bool, error) {
	left, lc, err := PreflightCoercionsWithPolicy(c, e.Left, decisiveDefaults)
	if err != nil {
		return nil, false, err
	}
	var right expr.Expr
	var rc bool
	if e.Right != nil {
		right, rc, err = PreflightCoercionsWithPolicy(c, e.Right, decisiveDefaults)
		if err != nil {
			return nil, false, err
		}
	}
	e.Left, e.Right = left, right
	if bitwiseConstantNull(left) || bitwiseConstantNull(right) {
		return preflightValue(c, e.Info, sqltype.Null(e.Usage.Type), nil)
	}
	// Network operators follow the release's custom-plan Execute frontier:
	// imported parameters are available now, but retain their provenance.
	if e.Usage.Type.ID() == sqltype.Inet && OperatorExecutionConstant(e, c) && !planningExecutionBarrier(c, e) {
		if folded, changed, err := preflightStrictParameterNull(c, e, decisiveDefaults); err != nil || changed {
			return folded, changed, err
		}
		value, err := FoldPlanningExpression(c, e)
		return preflightValue(c, e.Info, value, err)
	}
	if decisiveDefaults || e.Usage.Type.ID() == sqltype.Bit {
		_, l := left.(plan.LiteralExpr)
		_, r := right.(plan.LiteralExpr)
		p := e.Properties()
		if l && (right == nil || r) && p == (expr.Properties{}) && !planningExecutionBarrier(c, e) {
			v, err := FoldPlanningExpression(c, e)
			return preflightValue(c, e.Info, v, err)
		}
	}
	if lc || rc {
		return e, true, nil
	}
	return expression, false, nil
}

// preflightArithmeticExpr is the plan.ArithmeticExpr case of preflightCoercionNode.
func preflightArithmeticExpr(
	c *Context,
	e plan.ArithmeticExpr,
	expression expr.Expr,
	decisiveDefaults bool,
) (expr.Expr, bool, error) {
	left, leftChanged, err := PreflightCoercionsWithPolicy(c, e.Left, decisiveDefaults)
	if err != nil {
		return nil, false, err
	}
	var right expr.Expr
	var rightChanged bool
	if e.Right != nil {
		right, rightChanged, err = PreflightCoercionsWithPolicy(c, e.Right, decisiveDefaults)
		if err != nil {
			return nil, false, err
		}
	}
	e.Left, e.Right = left, right
	if ArithmeticSetConstantNull(expression.(plan.ArithmeticExpr), e) {
		return preflightValue(c, e.Info, sqltype.Null(e.Usage.Type), nil)
	}
	// Only network and pg_lsn arithmetic opt into available-frame folding.
	// Volatile, row/stage/domain-dependent and unavailable children stay runtime.
	leftID := e.Left.ResultUsage().Type.ID()
	rightID := sqltype.ID(0)
	if e.Right != nil {
		rightID = e.Right.ResultUsage().Type.ID()
	}
	if (leftID == sqltype.Inet || rightID == sqltype.Inet || leftID == sqltype.PgLSN || rightID == sqltype.PgLSN) &&
		OperatorExecutionConstant(e, c) &&
		!planningExecutionBarrier(c, e) {
		if folded, changed, err := preflightStrictParameterNull(c, e, decisiveDefaults); err != nil || changed {
			return folded, changed, err
		}
		value, err := FoldPlanningExpression(c, e)
		return preflightValue(c, e.Info, value, err)
	}
	if decisiveDefaults || c.PlanStaticOperators ||
		c.logicalArithmetic.mode == logicalArithmeticEligible || c.logicalArithmetic.mode == logicalArithmeticUnproven {
		// Dependence belongs to the original analyzed recipe: an imported
		// cast may now be a literal without making its parameter static.
		if canFoldPlanning(c, e, false) && ConditionalConstantInputs(e) {
			value, err := FoldPlanningExpression(c, e)
			return preflightValue(c, e.Info, value, err)
		}
	}
	// Other consumers keep arithmetic at their existing row-owned frontier.
	if leftChanged || rightChanged {
		return e, true, nil
	}
	return expression, false, nil
}

// preflightNullTestExpr is the plan.NullTestExpr case of preflightCoercionNode.
func preflightNullTestExpr(
	c *Context,
	e plan.NullTestExpr,
	expression expr.Expr,
	decisiveDefaults bool,
) (expr.Expr, bool, error) {
	child, changed, err := PreflightCoercionsWithPolicy(c, e.Child, decisiveDefaults)
	if err != nil {
		return nil, false, err
	}
	if decisiveDefaults {
		if _, constant := child.(plan.LiteralExpr); constant && !planningExecutionBarrier(c, e) {
			e.Child = child
			value, err := FoldPlanningExpression(c, e)
			return preflightValue(c, e.Info, value, err)
		}
	}
	if changed {
		e.Child = child
		return e, true, nil
	}
	return expression, false, nil
}

// preflightTruthTestExpr is the plan.TruthTestExpr case of preflightCoercionNode.
func preflightTruthTestExpr(
	c *Context,
	e plan.TruthTestExpr,
	expression expr.Expr,
	decisiveDefaults bool,
) (expr.Expr, bool, error) {
	child, changed, err := PreflightCoercionsWithPolicy(c, e.Child, decisiveDefaults)
	if err != nil {
		return nil, false, err
	}
	if decisiveDefaults {
		if _, constant := child.(plan.LiteralExpr); constant && !planningExecutionBarrier(c, e) {
			e.Child = child
			value, err := FoldPlanningExpression(c, e)
			return preflightValue(c, e.Info, value, err)
		}
	}
	if changed {
		e.Child = child
		return e, true, nil
	}
	return expression, false, nil
}

// preflightDistinctExpr is the plan.DistinctExpr case of preflightCoercionNode.
func preflightDistinctExpr(
	c *Context,
	e plan.DistinctExpr,
	expression expr.Expr,
	decisiveDefaults bool,
) (expr.Expr, bool, error) {
	left, leftChanged, err := PreflightCoercionsWithPolicy(c, e.Left, decisiveDefaults)
	if err != nil {
		return nil, false, err
	}
	right, rightChanged, err := PreflightCoercionsWithPolicy(c, e.Right, decisiveDefaults)
	if err != nil {
		return nil, false, err
	}
	if decisiveDefaults {
		_, leftConstant := left.(plan.LiteralExpr)
		_, rightConstant := right.(plan.LiteralExpr)
		if leftConstant && rightConstant && !planningExecutionBarrier(c, e) {
			e.Left, e.Right = left, right
			value, err := FoldPlanningExpression(c, e)
			return preflightValue(c, e.Info, value, err)
		}
	}
	if leftChanged || rightChanged {
		e.Left, e.Right = left, right
		return e, true, nil
	}
	return expression, false, nil
}

// preflightLogicalExpr is the plan.LogicalExpr case of preflightCoercionNode.
func preflightLogicalExpr(
	c *Context,
	e plan.LogicalExpr,
	expression expr.Expr,
	decisiveDefaults bool,
	truth *plan.Truth,
) (expr.Expr, bool, error) {
	planRight := e.Right != nil && !decisiveDefaults && !c.PlanStaticOperators &&
		!c.SpecializeRuleParameters && c.logicalArithmetic.mode != logicalArithmeticExcluded
	leftTruth, rightTruth := plan.Unknown, plan.Unknown
	var leftWitness *plan.Truth
	if planRight || truth != nil {
		leftWitness = &leftTruth
	}
	left, leftChanged, err := preflightCoercionsWithTruth(c, e.Left, decisiveDefaults, leftWitness)
	if err != nil {
		return nil, false, err
	}
	var leftConstant bool
	if decisiveDefaults {
		_, leftConstant = left.(plan.LiteralExpr)
		e.Left = left
		value, decisive, err := plan.DecisiveLogicalValue(&e)
		if err != nil {
			return nil, false, err
		}
		if decisive {
			return preflightValue(c, e.Info, value, nil)
		}
	}
	leftDecisive := logicalTruthDecides(e.Op, leftTruth)
	var right expr.Expr
	var rightChanged bool
	if e.Right != nil {
		previous := c.logicalArithmetic
		if planRight {
			c.logicalArithmetic = previous.forRight(c, e.Right, leftDecisive)
		}
		var rightWitness *plan.Truth
		if truth != nil && !leftDecisive {
			rightWitness = &rightTruth
		}
		right, rightChanged, err = preflightCoercionsWithTruth(c, e.Right, decisiveDefaults, rightWitness)
		c.logicalArithmetic = previous
		if err != nil {
			return nil, false, err
		}
	}
	if decisiveDefaults && leftConstant {
		_, rightConstant := right.(plan.LiteralExpr)
		if (e.Op == parser.LogicalNot || rightConstant) && !planningExecutionBarrier(c, e) {
			e.Left, e.Right = left, right
			value, err := FoldPlanningExpression(c, e)
			return preflightValue(c, e.Info, value, err)
		}
	}
	if truth != nil {
		*truth = structuralLogicalTruth(e.Op, leftTruth, rightTruth)
	}
	if leftChanged || rightChanged {
		e.Left, e.Right = left, right
		return e, true, nil
	}
	return expression, false, nil
}

func logicalTruthDecides(op parser.LogicalOperator, truth plan.Truth) bool {
	return op == parser.LogicalAnd && truth == plan.False || op == parser.LogicalOr && truth == plan.True
}

func structuralLogicalTruth(op parser.LogicalOperator, left, right plan.Truth) plan.Truth {
	switch op {
	case parser.LogicalAnd, parser.LogicalOr:
		if logicalTruthDecides(op, left) {
			return left
		}
		if logicalTruthDecides(op, right) || left == right {
			return right
		}
	case parser.LogicalNot:
		switch left {
		case plan.False:
			return plan.True
		case plan.True:
			return plan.False
		}
	}
	return plan.Unknown
}

// Strict arithmetic may erase a target-set subtree when a physical constant
// NULL makes its result independent of producer demand. Ordinary row arithmetic
// and imported parameter NULLs retain their existing execution-owned behavior.
func ArithmeticSetConstantNull(original, current plan.ArithmeticExpr) bool {
	return (bitwiseConstantNull(current.Left) || bitwiseConstantNull(current.Right)) &&
		(plan.QuerySetDepth(original) != 0 || plan.QuerySetDepth(current) != 0)
}
