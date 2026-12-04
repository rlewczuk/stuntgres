package exec

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

type logicalArithmeticMode uint8

const (
	logicalArithmeticNeutral  logicalArithmeticMode = iota
	logicalArithmeticEligible                       // The original lexical subtree has no barrier in this authority scope.
	logicalArithmeticUnproven                       // Arithmetic remains eligible, but a new RHS must check its barrier.
	logicalArithmeticExcluded
)

type logicalArithmeticScope struct {
	mode    logicalArithmeticMode
	blocked blockedLogicalRights
}

func (scope logicalArithmeticScope) withoutBarrierProof() logicalArithmeticScope {
	if scope.mode == logicalArithmeticEligible {
		scope.mode = logicalArithmeticUnproven
	}
	scope.blocked = nil
	return scope
}

func (scope logicalArithmeticScope) forRight(c *Context, right expr.Expr, leftDecisive bool) logicalArithmeticScope {
	if leftDecisive {
		return logicalArithmeticScope{mode: logicalArithmeticExcluded}
	}
	if _, literal := right.(plan.LiteralExpr); literal || !expr.PropertiesMatch(right.Properties(), expr.ExactImmutable) {
		scope.mode = logicalArithmeticNeutral
		return scope
	}
	if scope.mode == logicalArithmeticEligible {
		return scope
	}
	if scope.blocked.contains(right) {
		scope.mode = logicalArithmeticNeutral
		return scope
	}
	var blocked blockedLogicalRights
	if blocked.scan(newPlanningBarrierCheck(c), right) {
		return logicalArithmeticScope{blocked: blocked}
	}
	return logicalArithmeticScope{mode: logicalArithmeticEligible}
}

// A folded value retains conservative type/dependence metadata and the original
// binding retains its lifetime manifest, but the value is not a callable node.
func foldedExpressionInfo(node expr.Expr) expr.Info {
	info := expr.InfoOf(node)
	info.RoutineReference = nil
	return info
}

// PreflightCoercions materializes immutable conversions from the imported
// execution frame, never rows or stages. Only changed branches are copied;
// analyzed nodes and their conservative dependence metadata remain immutable.
func PreflightCoercions(c *Context, expression expr.Expr) (expr.Expr, bool, error) {
	return PreflightCoercionsWithPolicy(c, expression, false)
}

// Consumed stored defaults and standalone CHECK preparation use decisive
// constant planning. Ordinary source, DELETE and supplied-value preflight
// retain their existing traversal demand.
func PreflightCoercionsWithPolicy(c *Context, expression expr.Expr, decisiveDefaults bool) (expr.Expr, bool, error) {
	return preflightCoercionsWithTruth(c, expression, decisiveDefaults, nil)
}

func preflightCoercionsWithTruth(c *Context, expression expr.Expr, decisiveDefaults bool, truth *plan.Truth) (expr.Expr, bool, error) {
	if err := BeginRoutineInitialization(c); err != nil {
		return nil, false, err
	}
	node, changed, err := preflightCoercionNodeWithTruth(c, expression, decisiveDefaults, truth)
	if err != nil {
		return nil, false, err
	}
	node, folded, err := preflightStrictParameterNull(c, node, decisiveDefaults)
	return node, changed || folded, err
}

func preflightStrictParameterNull(c *Context, node expr.Expr, decisiveDefaults bool) (expr.Expr, bool, error) {
	return foldStrictParameterNull(c, node, func(child expr.Expr) error {
		// Conversion preflight is not ordinary constant planning. Complete
		// that work before a proven NULL discards its executable siblings,
		// without evaluating the parent or runtime-only child providers.
		_, _, err := SimplifyConditional(c, child, decisiveDefaults)
		return err
	})
}

func preflightCoercionNode(c *Context, expression expr.Expr, decisiveDefaults bool) (expr.Expr, bool, error) {
	return preflightCoercionNodeWithTruth(c, expression, decisiveDefaults, nil)
}

// A truth witness describes the original node if its evaluation succeeds.
// Preflighted replacements never contribute to it.
func preflightCoercionNodeWithTruth(c *Context, expression expr.Expr, decisiveDefaults bool, truth *plan.Truth) (expr.Expr, bool, error) {
	if truth != nil {
		*truth = plan.Unknown
	}
	if err := EvaluationContext(c); err != nil {
		return nil, false, err
	}
	if call, ok := expression.(*defaultPreparationCall); ok {
		return call.preflight(c, decisiveDefaults, false)
	}
	if root, ok := expression.(*acceptedDefaultRoot); ok {
		return preflightAcceptedDefault(c, root, decisiveDefaults)
	}
	if call, ok := expression.(*acceptedDefaultCall); ok {
		local := *c
		local.defaultCall = call
		if _, err := local.acceptedDefaultInvocation(call); err != nil {
			return nil, false, err
		}
		local.logicalArithmetic = local.logicalArithmetic.withoutBarrierProof()
		if _, _, err := preflightCoercionNode(&local, call.original, decisiveDefaults); err != nil {
			return nil, false, err
		}
		c.PreparedDomainChecks = local.PreparedDomainChecks
		return call, false, nil
	}
	recipe, err := routine.ExpressionRecipeDescriptor(expression)
	if err != nil {
		return nil, false, err
	}
	if recipe != nil && (!c.RoutineGraft || c.RoutineGraftSource != recipe) || recipe == nil && c.RoutineGraft {
		parent := c
		local := *c
		if err := SelectExpressionRecipe(&local, recipe); err != nil {
			return nil, false, err
		}
		local.logicalArithmetic = local.logicalArithmetic.withoutBarrierProof()
		c = &local
		defer func() { parent.PreparedDomainChecks = c.PreparedDomainChecks }()
	}
	if assignment, ok := expression.(plan.PLAssignmentExpr); ok {
		// Establish SQL-constant origin before importing this execution's
		// parameter values or preflighting a conversion that can fail.
		planned, changed, err := SimplifyConditional(c, assignment, decisiveDefaults)
		if err != nil {
			return nil, false, err
		}
		surviving, ok := planned.(plan.PLAssignmentExpr)
		if !ok {
			return planned, changed, nil
		}
		child, imported, err := PreflightCoercionsWithPolicy(c, surviving.Child, decisiveDefaults)
		if err != nil {
			return nil, false, err
		}
		if !changed && !imported {
			return expression, false, nil
		}
		surviving.Child = child
		return surviving, true, nil
	}
	if c.SpecializeRuleParameters && expression != nil && expression.Properties().ParameterDependent {
		specialized, changed, err := specializeRuleParameters(c, expression)
		if err != nil {
			return nil, false, err
		}
		if changed {
			folded, foldedChanged, err := PreflightCoercionsWithPolicy(c, specialized, decisiveDefaults)
			return folded, changed || foldedChanged, err
		}
	}
	switch e := expression.(type) {
	case plan.LiteralExpr:
		if truth != nil {
			typ := e.Value.Type()
			if typ != nil && typ.Concrete() && typ.ID() == sqltype.Bool {
				if *truth, err = plan.TruthOf(e.Value); err != nil {
					return nil, false, err
				}
			}
		}
	case plan.SubqueryExpr:
		return preflightSubqueryExpr(c, e)
	case plan.EarthCheckExpr:
		// VALUE cannot be folded or evaluated before a candidate frame exists.
		return e, false, nil
	case plan.DomainValueExpr:
		return e, false, nil
	case plan.InstalledCubeExpr:
		return preflightComposite(c, e, decisiveDefaults)
	case plan.InstalledEarthPointExpr:
		return preflightComposite(c, e, decisiveDefaults)
	case plan.InstalledEarthExpr:
		// Its protocol rebuild retains procedure authority while the shared
		// preflight materializes child coercions and applies constant folding.
		return preflightComposite(c, e, decisiveDefaults)
	case plan.InstalledSoundexExpr:
		return preflightInstalledSoundexExpr(c, e, decisiveDefaults)
	case plan.InstalledMetaphoneExpr:
		return preflightInstalledMetaphoneExpr(c, e, decisiveDefaults)
	case plan.InstalledLevenshteinExpr:
		return preflightInstalledLevenshteinExpr(c, e, decisiveDefaults)
	case plan.InstalledUUIDOsspExpr:
		return preflightInstalledUUIDOsspExpr(c, e, decisiveDefaults)
	case plan.InstalledCryptoExpr:
		return preflightInstalledCryptoExpr(c, e, decisiveDefaults)
	case plan.AssignmentValueExpr:
		return preflightAssignmentValueExpr(c, e, decisiveDefaults)
	case plan.InstalledTextExpr:
		dictionaryChanged := false
		if e.Dictionary != nil {
			dictionary, changed, err := PreflightCoercionsWithPolicy(c, e.Dictionary, decisiveDefaults)
			if err != nil {
				return nil, false, err
			}
			e.Dictionary = dictionary
			dictionaryChanged = changed
		}
		arg, changed, err := PreflightCoercionsWithPolicy(c, e.Arg, decisiveDefaults)
		if changed {
			e.Arg = arg
		}
		return e, changed || dictionaryChanged, err
	case plan.ViewQualificationExpr, plan.ExtensionPathsExpr, plan.FieldExpr, plan.SubscriptExpr, plan.CollationExpr,
		plan.SelectedOperatorExpr:
		return plan.MapLexicalChildren(e, nil, func(child expr.Expr) (expr.Expr, bool, error) {
			return PreflightCoercionsWithPolicy(c, child, decisiveDefaults)
		})
	case plan.GroupingExpr:
		return preflightGroupingExpr(c, e, decisiveDefaults)
	case plan.CaseExpr:
		return SimplifyConditional(c, expression, decisiveDefaults)
	case plan.ConditionalExpr:
		return preflightConditionalExpr(c, e, expression, decisiveDefaults)
	case plan.RowExpr:
		next, changed, err := plan.MapRow(e, func(old expr.Expr) (expr.Expr, bool, error) {
			next, changed, err := SimplifyConditional(c, old, decisiveDefaults)
			if err != nil {
				return nil, false, err
			}
			folded, did, err := PreflightCoercionsWithPolicy(c, next, decisiveDefaults)
			return folded, changed || did, err
		})
		return next, changed, err
	case plan.ArrayExpr:
		return preflightArrayExpr(c, e, decisiveDefaults)
	case plan.CoercionExpr:
		return preflightCoercionExpr(c, e, expression, decisiveDefaults)
	case plan.LikeExpr:
		return preflightLikeExpr(c, e, decisiveDefaults)
	case plan.RowComparisonExpr:
		return preflightRowComparisonExpr(c, e)
	case plan.ScalarArrayComparisonExpr:
		next, changed, err := plan.MapScalarArrayChildren(e, func(child expr.Expr) (expr.Expr, bool, error) {
			return PreflightCoercionsWithPolicy(c, child, decisiveDefaults)
		})
		if err != nil {
			return nil, false, err
		}
		if decisiveDefaults && ConditionalConstantInputs(next) && !planningExecutionBarrier(c, next) {
			value, err := FoldPlanningExpression(c, next)
			return preflightValue(c, next.Info, value, err)
		}
		if changed {
			return next, true, nil
		}
	case plan.ComparisonExpr:
		return preflightComparisonExpr(c, e, expression, decisiveDefaults)
	case plan.BitwiseExpr:
		return preflightBitwiseExpr(c, e, expression, decisiveDefaults)
	case plan.ArithmeticExpr:
		return preflightArithmeticExpr(c, e, expression, decisiveDefaults)
	case plan.NullTestExpr:
		return preflightNullTestExpr(c, e, expression, decisiveDefaults)
	case plan.TruthTestExpr:
		return preflightTruthTestExpr(c, e, expression, decisiveDefaults)
	case plan.DistinctExpr:
		return preflightDistinctExpr(c, e, expression, decisiveDefaults)
	case plan.LogicalExpr:
		return preflightLogicalExpr(c, e, expression, decisiveDefaults, truth)
	case expr.Composite:
		// Function nodes name their fold; installed-routine wrappers keep
		// their cases above.
		return preflightComposite(c, e, decisiveDefaults)
	}
	return expression, false, nil
}

// preflightSubqueryExpr is the plan.SubqueryExpr case of preflightCoercionNode.
func preflightSubqueryExpr(c *Context, e plan.SubqueryExpr) (expr.Expr, bool, error) {
	if !c.PlanStaticOperators || e.CTEEdge || e.QueryPlan == nil {
		return e, false, nil
	}
	input := e.QueryPlan.Root
	var presence *plan.ProjectNode
	if e.PresenceOnly {
		// Eligible EXISTS uses nextOccurrence, never its outer targets.
		// Keep actual child predicate and presence/sort preparation.
		presence = input.(*plan.ProjectNode)
		input = presence.Child
	}
	root, err := preflightQuery(c, input)
	if err != nil {
		return nil, false, err
	}
	if root == input {
		return e, false, nil
	}
	if presence != nil {
		copy := *presence
		copy.Child = root
		root = &copy
	}
	query := *e.QueryPlan
	query.Root = root
	e.QueryPlan = &query
	return e, true, nil
}

// preflightInstalledSoundexExpr is the plan.InstalledSoundexExpr case of preflightCoercionNode.
func preflightInstalledSoundexExpr(
	c *Context,
	e plan.InstalledSoundexExpr,
	decisiveDefaults bool,
) (expr.Expr, bool, error) {
	var args []expr.Expr
	for i, arg := range e.Args {
		next, changed, err := PreflightCoercionsWithPolicy(c, arg, decisiveDefaults)
		if err != nil {
			return nil, false, err
		}
		if changed {
			if args == nil {
				args = append([]expr.Expr(nil), e.Args...)
			}
			args[i] = next
		}
	}
	if args != nil {
		next, err := e.Reconstruct(e.Info, args)
		if err != nil {
			return nil, false, err
		}
		e.Soundex = next
	}
	return e, args != nil, nil
}

// preflightInstalledMetaphoneExpr is the plan.InstalledMetaphoneExpr case of preflightCoercionNode.
func preflightInstalledMetaphoneExpr(
	c *Context,
	e plan.InstalledMetaphoneExpr,
	decisiveDefaults bool,
) (expr.Expr, bool, error) {
	var args []expr.Expr
	for i, arg := range e.Args {
		next, changed, err := PreflightCoercionsWithPolicy(c, arg, decisiveDefaults)
		if err != nil {
			return nil, false, err
		}
		if changed {
			if args == nil {
				args = append([]expr.Expr(nil), e.Args...)
			}
			args[i] = next
		}
	}
	if args != nil {
		next, err := e.Reconstruct(e.Info, args)
		if err != nil {
			return nil, false, err
		}
		e.Metaphone = next
	}
	return e, args != nil, nil
}

// preflightInstalledLevenshteinExpr is the plan.InstalledLevenshteinExpr case of preflightCoercionNode.
func preflightInstalledLevenshteinExpr(
	c *Context,
	e plan.InstalledLevenshteinExpr,
	decisiveDefaults bool,
) (expr.Expr, bool, error) {
	var args []expr.Expr
	for i, arg := range e.Args {
		next, changed, err := PreflightCoercionsWithPolicy(c, arg, decisiveDefaults)
		if err != nil {
			return nil, false, err
		}
		if changed {
			if args == nil {
				args = append([]expr.Expr(nil), e.Args...)
			}
			args[i] = next
		}
	}
	if args != nil {
		next, err := e.Reconstruct(e.Info, args)
		if err != nil {
			return nil, false, err
		}
		e.Levenshtein = next
	}
	return e, args != nil, nil
}

// preflightInstalledUUIDOsspExpr is the plan.InstalledUUIDOsspExpr case of preflightCoercionNode.
func preflightInstalledUUIDOsspExpr(
	c *Context,
	e plan.InstalledUUIDOsspExpr,
	decisiveDefaults bool,
) (expr.Expr, bool, error) {
	var args []expr.Expr
	for i, arg := range e.Args {
		next, changed, err := PreflightCoercionsWithPolicy(c, arg, decisiveDefaults)
		if err != nil {
			return nil, false, err
		}
		if changed {
			if args == nil {
				args = append([]expr.Expr(nil), e.Args...)
			}
			args[i] = next
		}
	}
	if args != nil {
		next, err := e.Reconstruct(e.Info, args, nil)
		if err != nil {
			return nil, false, err
		}
		e.UUIDGeneration = next
	}
	return e, args != nil, nil
}

// preflightInstalledCryptoExpr is the plan.InstalledCryptoExpr case of preflightCoercionNode.
func preflightInstalledCryptoExpr(
	c *Context,
	e plan.InstalledCryptoExpr,
	decisiveDefaults bool,
) (expr.Expr, bool, error) {
	var args []expr.Expr
	for i, arg := range e.Args {
		next, changed, err := PreflightCoercionsWithPolicy(c, arg, decisiveDefaults)
		if err != nil {
			return nil, false, err
		}
		if changed {
			if args == nil {
				args = append([]expr.Expr(nil), e.Args...)
			}
			args[i] = next
		}
	}
	if args != nil {
		next, err := e.Reconstruct(e.Info, args)
		if err != nil {
			return nil, false, err
		}
		e.Pgcrypto = next
	}
	p := e.Properties()
	if p.Volatility == expr.Immutable &&
		!p.RowDependent &&
		!p.ParameterDependent &&
		!p.StageDependent &&
		!p.DomainDependent &&
		!p.RuntimeDomainConversion &&
		ConditionalConstantInputs(e) &&
		!planningExecutionBarrier(c, e) {
		// Prune a strict constant NULL before authentic routine initialization.
		// Other literal calls use the ordinary accepted fold owner, retaining
		// values rather than a call under its old session policy.
		pruned, null, err := preflightStrictParameterNull(c, e, decisiveDefaults)
		if err != nil || null {
			return pruned, null, err
		}
		value, err := FoldPlanningExpression(c, e)
		return preflightValue(c, e.Info, value, err)
	}
	return e, args != nil, nil
}

// preflightAssignmentValueExpr is the plan.AssignmentValueExpr case of preflightCoercionNode.
func preflightAssignmentValueExpr(
	c *Context,
	e plan.AssignmentValueExpr,
	decisiveDefaults bool,
) (expr.Expr, bool, error) {
	base, baseChanged, err := PreflightCoercionsWithPolicy(c, e.Base, decisiveDefaults)
	if err != nil {
		return nil, false, err
	}
	value, valueChanged, err := PreflightCoercionsWithPolicy(c, e.Value, decisiveDefaults)
	if err != nil {
		return nil, false, err
	}
	targets, err := PreflightArrayTargetsWithPlanning(c, []*plan.ArrayAssignmentTarget{e.Target}, decisiveDefaults)
	if err != nil {
		return nil, false, err
	}
	changed := baseChanged || valueChanged || targets[0] != e.Target
	if changed {
		e.Base, e.Value, e.Target = base, value, targets[0]
	}
	return e, changed, nil
}

// preflightGroupingExpr is the plan.GroupingExpr case of preflightCoercionNode.
func preflightGroupingExpr(c *Context, e plan.GroupingExpr, decisiveDefaults bool) (expr.Expr, bool, error) {
	var args []expr.Expr
	for i, arg := range e.Args {
		next, changed, err := PreflightCoercionsWithPolicy(c, arg, decisiveDefaults)
		if err != nil {
			return nil, false, err
		}
		if changed {
			if args == nil {
				args = append([]expr.Expr(nil), e.Args...)
			}
			args[i] = next
		}
	}
	if args != nil {
		e.Args = args
	}
	return e, args != nil, nil
}

// preflightConditionalExpr is the plan.ConditionalExpr case of preflightCoercionNode.
func preflightConditionalExpr(
	c *Context,
	e plan.ConditionalExpr,
	expression expr.Expr,
	decisiveDefaults bool,
) (expr.Expr, bool, error) {
	if err := e.ExtremaError(); err != nil {
		return nil, false, err
	}
	if e.Kind == parser.Coalesce {
		return SimplifyConditional(c, expression, decisiveDefaults)
	}
	var args []expr.Expr
	for i, arg := range e.Args {
		next, changed, err := PreflightCoercionsWithPolicy(c, arg, decisiveDefaults)
		if err != nil {
			return nil, false, err
		}
		if changed {
			if args == nil {
				args = append([]expr.Expr(nil), e.Args...)
			}
			args[i] = next
		}
	}
	if args != nil {
		e.Args = args
	}
	next, changed, err := SimplifyConditional(c, e, decisiveDefaults)
	return next, changed || args != nil, err
}

// preflightArrayExpr is the plan.ArrayExpr case of preflightCoercionNode.
func preflightArrayExpr(c *Context, e plan.ArrayExpr, decisiveDefaults bool) (expr.Expr, bool, error) {
	var elements []expr.Expr
	for i, old := range e.Elements {
		next, changed, err := PreflightCoercionsWithPolicy(c, old, decisiveDefaults)
		if err != nil {
			return nil, false, err
		}
		if changed {
			if elements == nil {
				elements = append([]expr.Expr(nil), e.Elements...)
			}
			elements[i] = next
		}
	}
	if elements != nil {
		e.Elements = elements
	}
	p := e.Properties()
	if p.Volatility == expr.Immutable &&
		!p.RowDependent &&
		!p.ParameterDependent &&
		!p.StageDependent &&
		!p.DomainDependent &&
		!p.RuntimeDomainConversion &&
		!planningExecutionBarrier(c, e) {
		value, err := FoldPlanningExpression(c, e)
		return preflightValue(c, e.Info, value, err)
	}
	return e, elements != nil, nil
}

// preflightCoercionExpr is the plan.CoercionExpr case of preflightCoercionNode.
func preflightCoercionExpr(
	c *Context,
	e plan.CoercionExpr,
	expression expr.Expr,
	decisiveDefaults bool,
) (expr.Expr, bool, error) {
	child, changed, err := PreflightCoercionsWithPolicy(c, e.Child, decisiveDefaults)
	if err != nil {
		return nil, false, err
	}
	e.Child = child
	if e.UnknownInputCast != nil {
		if _, err := e.LogicalInputCast(); err != nil {
			return nil, false, err
		}
		return e, changed, nil // Preserve the logical cast while preflighting its source.
	}
	if e.Plan.ChecksDomain() {
		if err := prepareDomainConversion(c, e.Child.ResultUsage().Type, e.Usage.Type); err != nil {
			return nil, false, err
		}
	}
	// A function-method coercion is subject to the same execution-known
	// strict NULL pruning as other selected scalars. Do this after child
	// input/domain preflight but before constant computation admits EXECUTE.
	if folded, did, err := preflightStrictParameterNull(c, e, decisiveDefaults); err != nil || did {
		return folded, did, err
	}
	p := e.Properties()
	if p.Volatility == expr.Immutable &&
		!p.RowDependent &&
		!p.StageDependent &&
		!p.DomainDependent &&
		!p.RuntimeDomainConversion &&
		!planningExecutionBarrier(c, e) {
		value, err := FoldPlanningExpression(c, e)
		return preflightValue(c, e.Info, value, err)
	}
	if changed {
		return e, true, nil
	}
	return expression, false, nil
}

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
	p := e.Properties()
	if p.Volatility == expr.Immutable &&
		!p.RowDependent &&
		!p.StageDependent &&
		!p.DomainDependent &&
		!p.RuntimeDomainConversion &&
		!planningExecutionBarrier(c, e) {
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
		p := expression.Properties()
		if p.Volatility == expr.Immutable &&
			!p.RowDependent &&
			!p.ParameterDependent &&
			!p.StageDependent &&
			!p.DomainDependent &&
			!p.RuntimeDomainConversion &&
			ConditionalConstantInputs(e) &&
			!planningExecutionBarrier(c, e) {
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

func preflightValue(c *Context, info expr.Info, value sqltype.Value, err error) (expr.Expr, bool, error) {
	if err != nil {
		return nil, false, err
	}
	if err := EvaluationContext(c); err != nil {
		return nil, false, err
	}
	info.RoutineReference = nil
	return plan.LiteralExpr{Info: info, Value: value}, true, nil
}

// Strict arithmetic may erase a target-set subtree when a physical constant
// NULL makes its result independent of producer demand. Ordinary row arithmetic
// and imported parameter NULLs retain their existing execution-owned behavior.
func ArithmeticSetConstantNull(original, current plan.ArithmeticExpr) bool {
	return (bitwiseConstantNull(current.Left) || bitwiseConstantNull(current.Right)) &&
		(plan.QuerySetDepth(original) != 0 || plan.QuerySetDepth(current) != 0)
}
