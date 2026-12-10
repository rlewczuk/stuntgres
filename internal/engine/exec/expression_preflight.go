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
	case plan.InstalledSoundexExpr, plan.InstalledMetaphoneExpr, plan.InstalledLevenshteinExpr, plan.InstalledUUIDOsspExpr:
		return preflightInstalledArgsExpr(c, e.(expr.Composite), decisiveDefaults)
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

func preflightExprSlice(c *Context, items []expr.Expr, decisiveDefaults bool) ([]expr.Expr, bool, error) {
	var out []expr.Expr
	for i, item := range items {
		next, changed, err := PreflightCoercionsWithPolicy(c, item, decisiveDefaults)
		if err != nil {
			return nil, false, err
		}
		if changed {
			if out == nil {
				out = append([]expr.Expr(nil), items...)
			}
			out[i] = next
		}
	}
	if out == nil {
		return items, false, nil
	}
	return out, true, nil
}

func canFoldPlanning(c *Context, e expr.Expr, allowParameterDependent bool) bool {
	p := e.Properties()
	return p.Volatility == expr.Immutable &&
		!p.RowDependent &&
		(allowParameterDependent || !p.ParameterDependent) &&
		!p.StageDependent &&
		!p.DomainDependent &&
		!p.RuntimeDomainConversion &&
		!planningExecutionBarrier(c, e)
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

func preflightInstalledArgsExpr(
	c *Context,
	node expr.Composite,
	decisiveDefaults bool,
) (expr.Expr, bool, error) {
	args, changed, err := preflightExprSlice(c, node.Children(), decisiveDefaults)
	if err != nil {
		return nil, false, err
	}
	if !changed {
		return node, false, nil
	}
	next, err := node.Rebuild(expr.InfoOf(node), args)
	if err != nil {
		return nil, false, err
	}
	return next, true, nil
}

// preflightInstalledCryptoExpr is the plan.InstalledCryptoExpr case of preflightCoercionNode.
func preflightInstalledCryptoExpr(
	c *Context,
	e plan.InstalledCryptoExpr,
	decisiveDefaults bool,
) (expr.Expr, bool, error) {
	args, changed, err := preflightExprSlice(c, e.Args, decisiveDefaults)
	if err != nil {
		return nil, false, err
	}
	if changed {
		next, err := e.Reconstruct(e.Info, args)
		if err != nil {
			return nil, false, err
		}
		e.Pgcrypto = next
	}
	if canFoldPlanning(c, e, false) && ConditionalConstantInputs(e) {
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
	return e, changed, nil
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
	args, changed, err := preflightExprSlice(c, e.Args, decisiveDefaults)
	if err != nil {
		return nil, false, err
	}
	if changed {
		e.Args = args
	}
	return e, changed, nil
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
	args, argsChanged, err := preflightExprSlice(c, e.Args, decisiveDefaults)
	if err != nil {
		return nil, false, err
	}
	if argsChanged {
		e.Args = args
	}
	next, changed, err := SimplifyConditional(c, e, decisiveDefaults)
	return next, changed || argsChanged, err
}

// preflightArrayExpr is the plan.ArrayExpr case of preflightCoercionNode.
func preflightArrayExpr(c *Context, e plan.ArrayExpr, decisiveDefaults bool) (expr.Expr, bool, error) {
	elements, changed, err := preflightExprSlice(c, e.Elements, decisiveDefaults)
	if err != nil {
		return nil, false, err
	}
	if changed {
		e.Elements = elements
	}
	if canFoldPlanning(c, e, false) {
		value, err := FoldPlanningExpression(c, e)
		return preflightValue(c, e.Info, value, err)
	}
	return e, changed, nil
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
	if canFoldPlanning(c, e, true) {
		value, err := FoldPlanningExpression(c, e)
		return preflightValue(c, e.Info, value, err)
	}
	if changed {
		return e, true, nil
	}
	return expression, false, nil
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
