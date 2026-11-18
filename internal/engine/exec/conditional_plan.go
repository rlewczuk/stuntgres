package exec

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// Conditional planning folds immutable SQL constants; the common post-child
// strict-NULL rule can additionally eliminate a call using a literal NULL or an
// execution-known parameter. It neither substitutes parameters generally nor
// runs domain truth.
func SimplifyConditional(c *Context, expression expr.Expr, decisiveDefaults bool) (expr.Expr, bool, error) {
	node, changed, err := simplifyConditionalNode(c, expression, decisiveDefaults)
	if err != nil {
		return nil, false, err
	}
	node, folded, err := FoldStrictParameterNull(c, node)
	return node, changed || folded, err
}

// conditionalWalker is one simplifyConditionalNode call: the planning context, whether DEFAULT
// calls are decisive, and the changed flag and err of its cases.
type conditionalWalker struct {
	c                *Context
	decisiveDefaults bool
	changed          bool
	err              error
}

func simplifyConditionalNode(c *Context, expression expr.Expr, decisiveDefaults bool) (expr.Expr, bool, error) {
	if expression == nil {
		return nil, false, nil
	}
	if err := EvaluationContext(c); err != nil {
		return nil, false, err
	}
	if call, ok := expression.(*defaultPreparationCall); ok {
		return call.preflight(c, decisiveDefaults, true)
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
		if _, _, err := SimplifyConditional(&local, call.original, decisiveDefaults); err != nil {
			return nil, false, err
		}
		c.PreparedDomainChecks = local.PreparedDomainChecks
		return call, false, nil
	}
	recipe, recipeErr := routine.ExpressionRecipeDescriptor(expression)
	if recipeErr != nil {
		return nil, false, recipeErr
	}
	if recipe != nil && (!c.RoutineGraft || c.RoutineGraftSource != recipe) || recipe == nil && c.RoutineGraft {
		parent := c
		local := *c
		if err := SelectExpressionRecipe(&local, recipe); err != nil {
			return nil, false, err
		}
		c = &local
		defer func() { parent.PreparedDomainChecks = c.PreparedDomainChecks }()
	}
	w := conditionalWalker{c: c, decisiveDefaults: decisiveDefaults}
	switch e := expression.(type) {
	case plan.PLAssignmentExpr:
		next, did, failure := SimplifyConditional(c, e.Child, decisiveDefaults)
		if failure != nil {
			return nil, false, &plan.PLAssignmentPlanningError{Err: failure}
		}
		e.Child = next
		return e, did, nil
	case plan.RowExpr:
		var did bool
		e, did, w.err = plan.MapRow(e, func(old expr.Expr) (expr.Expr, bool, error) { return SimplifyConditional(c, old, decisiveDefaults) })
		if w.err != nil {
			return nil, false, w.err
		}
		w.changed = w.changed || did
		expression = e
	case plan.FieldExpr:
		return w.fieldExpr(e, expression)
	case plan.ArrayExpr:
		return w.arrayExpr(e, expression)
	case plan.SubscriptExpr:
		var did bool
		e, did, w.err = plan.MapSubscript(e, func(old expr.Expr) (expr.Expr, bool, error) { return SimplifyConditional(c, old, decisiveDefaults) })
		if w.err != nil {
			return nil, false, w.err
		}
		w.changed = w.changed || did
		expression = e
	case plan.CaseExpr:
		return w.caseExpr(e, expression)
	case plan.ConditionalExpr:
		return w.conditionalExpr(e, expression)
	case plan.CollationExpr:
		e.Child, w.err = w.child(e.Child)
		expression = e
	case plan.CoercionExpr:
		e.Child, w.err = w.child(e.Child)
		if w.err == nil && e.Plan.ChecksDomain() {
			w.err = prepareDomainConversion(c, e.Child.ResultUsage().Type, e.Usage.Type)
		}
		expression = e
	case plan.BitwiseExpr:
		e.Left, w.err = w.child(e.Left)
		if w.err == nil {
			e.Right, w.err = w.child(e.Right)
		}
		if w.err == nil && (bitwiseConstantNull(e.Left) || bitwiseConstantNull(e.Right)) {
			return preflightValue(c, e.Info, sqltype.Null(e.Usage.Type), nil)
		}
		expression = e
	case plan.SelectedOperatorExpr:
		e.Provider, w.err = w.child(e.Provider)
		expression = e
	case plan.ArithmeticExpr:
		e.Left, w.err = w.child(e.Left)
		if w.err == nil {
			e.Right, w.err = w.child(e.Right)
		}
		if w.err == nil && ArithmeticSetConstantNull(expression.(plan.ArithmeticExpr), e) {
			return preflightValue(c, e.Info, sqltype.Null(e.Usage.Type), nil)
		}
		expression = e
	case plan.LikeExpr:
		e.Left, w.err = w.child(e.Left)
		if w.err == nil {
			e.Right, w.err = w.child(e.Right)
		}
		expression = e
	case plan.RowComparisonExpr:
		e.Comparisons = append([]plan.ComparisonExpr(nil), e.Comparisons...)
		for i, pair := range e.Comparisons {
			pair.Left, w.err = w.child(pair.Left)
			if w.err == nil {
				pair.Right, w.err = w.child(pair.Right)
			}
			if w.err != nil {
				break
			}
			e.Comparisons[i] = pair
		}
		expression = e
	case plan.ScalarArrayComparisonExpr:
		var replaced bool
		e, replaced, w.err = plan.MapScalarArrayChildren(e, func(old expr.Expr) (expr.Expr, bool, error) {
			return SimplifyConditional(c, old, decisiveDefaults)
		})
		w.changed = w.changed || replaced
		expression = e
	case plan.ComparisonExpr:
		e.Left, w.err = w.child(e.Left)
		if w.err == nil {
			e.Right, w.err = w.child(e.Right)
		}
		expression = e
	case plan.LogicalExpr:
		if decisiveDefaults {
			// Reuse the existing consumed-default AND/OR policy before
			// visiting a right child that a decisive left constant excludes.
			return PreflightCoercionsWithPolicy(c, e, true)
		}
		e.Left, w.err = w.child(e.Left)
		if w.err == nil {
			e.Right, w.err = w.child(e.Right)
		}
		expression = e
	case plan.NullTestExpr:
		e.Child, w.err = w.child(e.Child)
		expression = e
	case plan.TruthTestExpr:
		e.Child, w.err = w.child(e.Child)
		expression = e
	case plan.DistinctExpr:
		e.Left, w.err = w.child(e.Left)
		if w.err == nil {
			e.Right, w.err = w.child(e.Right)
		}
		expression = e
	case plan.ExtensionPathsExpr:
		arg, did, failure := SimplifyConditional(c, e.Arg, decisiveDefaults)
		if failure != nil {
			return nil, false, failure
		}
		e.Arg = arg
		w.changed = w.changed || did
		expression = e
	case plan.InstalledSoundexExpr, plan.InstalledMetaphoneExpr, plan.InstalledLevenshteinExpr,
		plan.InstalledUUIDOsspExpr, plan.InstalledCryptoExpr, plan.InstalledTextExpr:
		return w.installedWrapper(expression)
	case expr.Composite:
		// InstalledCubeExpr deliberately uses this protocol path: its Rebuild
		// preserves installed authority, including when a child simplifies.
		// Other explicit engine wrappers above keep precedence.
		next, did, done, failure := simplifyCompositeNode(c, e, decisiveDefaults)
		if failure != nil {
			return nil, false, failure
		}
		if done {
			return next, w.changed || did, nil
		}
		w.changed = w.changed || did
		expression = next
	}
	return w.fold(expression)
}

// fieldExpr is the plan.FieldExpr case of simplifyConditionalNode.
func (w *conditionalWalker) fieldExpr(e plan.FieldExpr, expression expr.Expr) (expr.Expr, bool, error) {
	e.Base, w.err = w.child(e.Base)
	if w.err != nil {
		return nil, false, w.err
	}
	// Simplify every constructor child before narrowing physical demand:
	// unused immutable failures still precede selected-field execution.
	// Only genuine ROW constructors can discard their other children;
	// source rows retain occurrence absence and transition semantics.
	if row, ok := e.Base.(plan.RowExpr); ok && row.Raw != nil && e.Index >= 0 && e.Index < len(row.Fields) {
		shape := row.ResultUsage().Type.BaseType()
		index, valid := shape.CompositeAttributeIndex(e.Attribute)
		source := row.FieldSourceIndex(index)
		if valid && source == e.Index && shape.CompositeMember(index).Usage == e.ResultUsage() &&
			row.Fields[source].ResultUsage() == e.ResultUsage() {
			return plannedConditionalResult(e.Info, row.Fields[source]), true, nil
		}
	}
	expression = e
	return w.fold(expression)
}

// arrayExpr is the plan.ArrayExpr case of simplifyConditionalNode.
func (w *conditionalWalker) arrayExpr(e plan.ArrayExpr, expression expr.Expr) (expr.Expr, bool, error) {
	var elements []expr.Expr
	for i, old := range e.Elements {
		next, did, failure := SimplifyConditional(w.c, old, w.decisiveDefaults)
		if failure != nil {
			return nil, false, failure
		}
		if did {
			w.changed = true
			if elements == nil {
				elements = append([]expr.Expr(nil), e.Elements...)
			}
			elements[i] = next
		}
	}
	if elements != nil {
		e.Elements = elements
	}
	expression = e
	return w.fold(expression)
}

// caseExpr is the plan.CaseExpr case of simplifyConditionalNode.
func (w *conditionalWalker) caseExpr(e plan.CaseExpr, expression expr.Expr) (expr.Expr, bool, error) {
	if e.Test != nil {
		e.Test, w.err = w.child(e.Test)
		if w.err != nil {
			return nil, false, w.err
		}
	}
	var arms []plan.CaseBranch
	for i, old := range e.Arms {
		arm := old
		if arm.Test != nil {
			arm.Test, w.err = w.child(arm.Test)
			if w.err != nil {
				return nil, false, w.err
			}
		}
		arm.Condition, w.err = w.child(arm.Condition)
		if w.err != nil {
			return nil, false, w.err
		}
		known, match := false, false
		if condition, ok := arm.Condition.(plan.LiteralExpr); ok {
			if e.Test == nil {
				known, match, w.err = plan.LiteralSearchedCaseMatch(arm.Condition)
			} else if test, ok := e.Test.(plan.LiteralExpr); ok {
				// Only an already-retained fixed recipe is safe to execute
				// here. User routines and IO retain their execution frontier.
				fixed, safe := plan.FixedCaseTest(arm.Test)
				known = safe && !fixed.ChecksDomain()
				var view sqltype.Value
				if known {
					view, w.err = fixed.Apply(w.c.Context, test.Value, w.c.Input, w.c.Output)
				}
				if known && w.err == nil && !view.IsNull() && !condition.Value.IsNull() {
					if err := admitCaseEquality(w.c, arm); err != nil {
						return nil, false, err
					}
					source := arm.Source
					source.RoutineReference = arm.Routine
					source.RoutineRecipeReference = e.RoutineRecipeReference
					arguments := [2]sqltype.Value{view, condition.Value}
					token, failure := source.EnterRoutine(w.c, arguments[:])
					if failure != nil {
						return nil, false, failure
					}
					match, w.err = arm.Equality.EqualValues(w.c.Context, view, condition.Value, w.c.Input)
					token.Leave()
				}
			}
			if w.err != nil {
				return nil, false, w.err
			}
		}
		if known && !match {
			if arms == nil {
				arms = append([]plan.CaseBranch{}, e.Arms[:i]...)
			}
			w.changed = true
			continue
		}
		arm.Result, w.err = w.child(arm.Result)
		if w.err != nil {
			return nil, false, w.err
		}
		if known && match {
			if arms == nil && i == 0 {
				return plannedConditionalResult(e.Info, arm.Result), true, nil
			}
			if arms == nil {
				arms = append([]plan.CaseBranch{}, e.Arms[:i]...)
			}
			e.Arms = arms
			e.Otherwise = arm.Result
			return e, true, nil
		}
		if w.changed && arms == nil {
			arms = append([]plan.CaseBranch{}, e.Arms[:i]...)
		}
		if arms != nil {
			arms = append(arms, arm)
		}
	}
	if arms != nil {
		e.Arms = arms
	}
	e.Otherwise, w.err = w.child(e.Otherwise)
	if w.err != nil {
		return nil, false, w.err
	}
	if len(e.Arms) == 0 {
		return plannedConditionalResult(e.Info, e.Otherwise), true, nil
	}
	if w.changed {
		return e, true, nil
	}
	return expression, false, nil
}

// conditionalExpr is the plan.ConditionalExpr case of simplifyConditionalNode.
func (w *conditionalWalker) conditionalExpr(e plan.ConditionalExpr, expression expr.Expr) (expr.Expr, bool, error) {
	if err := e.ExtremaError(); err != nil {
		return nil, false, err
	}
	var args []expr.Expr
	for i, old := range e.Args {
		node, err := w.child(old)
		if err != nil {
			return nil, false, err
		}
		if e.Kind == parser.Coalesce {
			if literal, ok := node.(plan.LiteralExpr); ok {
				if literal.Value.IsNull() {
					if args == nil {
						args = append([]expr.Expr{}, e.Args[:i]...)
					}
					w.changed = true
					continue
				}
				if args == nil && i == 0 {
					return plannedConditionalResult(e.Info, literal), true, nil
				}
				if args == nil {
					args = append([]expr.Expr{}, e.Args[:i]...)
				}
				e.Args = append(args, node)
				return e, true, nil
			}
		}
		if w.changed && args == nil {
			args = append([]expr.Expr{}, e.Args[:i]...)
		}
		if args != nil {
			args = append(args, node)
		}
	}
	if args != nil {
		e.Args = args
	}
	if len(e.Args) == 0 {
		return plan.LiteralExpr{Info: e.Info, Value: sqltype.Null(e.Usage.Type)}, true, nil
	}
	expression = e
	return w.fold(expression)
}

// installedWrapper is the installed-wrapper cases of simplifyConditionalNode (plan.Installed...Expr
// from fuzzystrmatch to the text search wrappers), in their host order and unchanged.
func (w *conditionalWalker) installedWrapper(expression expr.Expr) (expr.Expr, bool, error) {
	switch e := expression.(type) {
	case plan.InstalledSoundexExpr:
		var args []expr.Expr
		for i, old := range e.Args {
			node, did, failure := SimplifyConditional(w.c, old, w.decisiveDefaults)
			if failure != nil {
				return nil, false, failure
			}
			if did {
				if args == nil {
					args = append([]expr.Expr(nil), e.Args...)
				}
				args[i], w.changed = node, true
			}
		}
		if args != nil {
			next, failure := e.Reconstruct(e.Info, args)
			if failure != nil {
				return nil, false, failure
			}
			e.Soundex = next
		}
		expression = e
	case plan.InstalledMetaphoneExpr:
		var args []expr.Expr
		for i, old := range e.Args {
			node, did, failure := SimplifyConditional(w.c, old, w.decisiveDefaults)
			if failure != nil {
				return nil, false, failure
			}
			if did {
				if args == nil {
					args = append([]expr.Expr(nil), e.Args...)
				}
				args[i], w.changed = node, true
			}
		}
		if args != nil {
			next, failure := e.Reconstruct(e.Info, args)
			if failure != nil {
				return nil, false, failure
			}
			e.Metaphone = next
		}
		expression = e
	case plan.InstalledLevenshteinExpr:
		var args []expr.Expr
		for i, old := range e.Args {
			node, did, failure := SimplifyConditional(w.c, old, w.decisiveDefaults)
			if failure != nil {
				return nil, false, failure
			}
			if did {
				if args == nil {
					args = append([]expr.Expr(nil), e.Args...)
				}
				args[i], w.changed = node, true
			}
		}
		if args != nil {
			next, failure := e.Reconstruct(e.Info, args)
			if failure != nil {
				return nil, false, failure
			}
			e.Levenshtein = next
		}
		expression = e
	case plan.InstalledUUIDOsspExpr:
		var args []expr.Expr
		for i, old := range e.Args {
			node, did, failure := SimplifyConditional(w.c, old, w.decisiveDefaults)
			if failure != nil {
				return nil, false, failure
			}
			if did {
				if args == nil {
					args = append([]expr.Expr(nil), e.Args...)
				}
				args[i], w.changed = node, true
			}
		}
		if args != nil {
			next, failure := e.Reconstruct(e.Info, args, nil)
			if failure != nil {
				return nil, false, failure
			}
			e.UUIDGeneration = next
		}
		expression = e
	case plan.InstalledCryptoExpr:
		var args []expr.Expr
		for i, old := range e.Args {
			node, did, failure := SimplifyConditional(w.c, old, w.decisiveDefaults)
			if failure != nil {
				return nil, false, failure
			}
			if did {
				if args == nil {
					args = append([]expr.Expr(nil), e.Args...)
				}
				args[i] = node
				w.changed = true
			}
		}
		if args != nil {
			next, failure := e.Reconstruct(e.Info, args)
			if failure != nil {
				return nil, false, failure
			}
			e.Pgcrypto = next
		}
		expression = e
	case plan.InstalledTextExpr:
		if e.Dictionary != nil {
			next, did, failure := SimplifyConditional(w.c, e.Dictionary, w.decisiveDefaults)
			if failure != nil {
				return nil, false, failure
			}
			e.Dictionary = next
			w.changed = w.changed || did
		}
		next, did, failure := SimplifyConditional(w.c, e.Arg, w.decisiveDefaults)
		if failure != nil {
			return nil, false, failure
		}
		e.Arg = next
		w.changed = w.changed || did
		expression = e
	}
	return w.fold(expression)
}

// fold ends every case of simplifyConditionalNode: the case's error, else the immutable
// constant-input expression folded to a literal, else the simplified expression.
func (w *conditionalWalker) fold(expression expr.Expr) (expr.Expr, bool, error) {
	if w.err != nil {
		return nil, false, w.err
	}
	p := expression.Properties()
	if _, literal := expression.(plan.LiteralExpr); !literal &&
		p.Volatility == expr.Immutable &&
		!p.RuntimeDomainConversion &&
		ConditionalConstantInputs(expression) &&
		!planningExecutionBarrier(w.c, expression) {
		value, err := FoldPlanningExpression(w.c, expression)
		if err != nil {
			return nil, false, err
		}
		return plan.LiteralExpr{Info: foldedExpressionInfo(expression), Value: value}, true, nil
	}
	return expression, w.changed, nil
}

func (w *conditionalWalker) child(old expr.Expr) (expr.Expr, error) {
	node, did, err := SimplifyConditional(w.c, old, w.decisiveDefaults)
	w.changed = w.changed || did
	return node, err
}

// Keep the analyzed usage, position and conservative dependence even when a
// decisive constant eliminates runtime branches. Nonliteral selection uses the
// existing CASE control node with no tests, not a second evaluator or a cast.
func plannedConditionalResult(info expr.Info, node expr.Expr) expr.Expr {
	if literal, ok := node.(plan.LiteralExpr); ok {
		literal.Info = info
		return literal
	}
	return plan.CaseExpr{Info: info, Otherwise: node}
}

// Analysis properties retain dead-arm dependence; literal children after
// pruning identify ordinary immutable constants. A runtime domain barrier is
// different: its literal physical child has not consumed CHECK truth. Neither
// checked conversions nor enclosing barriers belong in this foldable set.
func ConditionalConstantInputs(node expr.Expr) bool {
	if node.Properties().RuntimeDomainConversion {
		return false
	}
	literal := func(child expr.Expr) bool { _, ok := child.(plan.LiteralExpr); return ok }
	switch e := node.(type) {
	case plan.ArrayExpr:
		for _, item := range e.Elements {
			if !literal(item) {
				return false
			}
		}
		return true
	case plan.RowExpr:
		for _, item := range e.Fields {
			if !literal(item) {
				return false
			}
		}
		return true
	case plan.CollationExpr:
		return literal(e.Child)
	case plan.CoercionExpr:
		return e.UnknownInputCast == nil && !e.Plan.ChecksDomain() && literal(e.Child)
	case plan.BitwiseExpr:
		return literal(e.Left) && (e.Right == nil || literal(e.Right))
	case plan.SelectedOperatorExpr:
		return ConditionalConstantInputs(e.Provider)
	case plan.ArithmeticExpr:
		return literal(e.Left) && (e.Right == nil || literal(e.Right))
	case plan.LikeExpr:
		return literal(e.Left) && literal(e.Right)
	case plan.RowComparisonExpr:
		for _, pair := range e.Comparisons {
			if !literal(pair.Left) || !literal(pair.Right) {
				return false
			}
		}
		return true
	case plan.ScalarArrayComparisonExpr:
		if !literal(e.Left) || e.Array != nil && !literal(e.Array) {
			return false
		}
		for _, item := range e.Items {
			if !literal(item) {
				return false
			}
		}
		return true
	case plan.ComparisonExpr:
		return literal(e.Left) && literal(e.Right)
	case plan.LogicalExpr:
		return literal(e.Left) && (e.Right == nil || literal(e.Right))
	case plan.NullTestExpr:
		return literal(e.Child)
	case plan.TruthTestExpr:
		return literal(e.Child)
	case plan.DistinctExpr:
		return literal(e.Left) && literal(e.Right)
	case plan.ConditionalExpr:
		for _, arg := range e.Args {
			if !literal(arg) {
				return false
			}
		}
		return true
	case plan.ExtensionPathsExpr:
		return false
	case plan.InstalledSoundexExpr:
		for _, arg := range e.Args {
			if !literal(arg) {
				return false
			}
		}
		return true
	case plan.InstalledMetaphoneExpr:
		for _, arg := range e.Args {
			if !literal(arg) {
				return false
			}
		}
		return true
	case plan.InstalledLevenshteinExpr:
		for _, arg := range e.Args {
			if !literal(arg) {
				return false
			}
		}
		return true
	case plan.InstalledUUIDOsspExpr:
		if e.Procedure == nil || e.Procedure.Volatility != expr.Immutable {
			return false
		}
		for _, arg := range e.Args {
			if !literal(arg) {
				return false
			}
		}
		return true
	case plan.InstalledCryptoExpr:
		for _, arg := range e.Args {
			if !literal(arg) {
				return false
			}
		}
		return true
	case plan.InstalledTextExpr:
		return e.Procedure != nil && e.Procedure.Volatility == expr.Immutable && (e.Dictionary == nil || literal(e.Dictionary)) && literal(e.Arg)
	case expr.Composite:
		// Last, so the explicit engine wrappers above keep precedence.
		return compositeConstantInputs(e)
	}
	return false
}
