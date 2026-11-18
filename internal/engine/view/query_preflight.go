package view

import (
	"fmt"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/stored"
)

// PreflightQuery retains schemas and source identity from analysis. Only paths
// containing folded coercions are copied for this execution.
func PreflightQuery(c *exec.Context, node plan.Node) (plan.Node, error) {
	if err := exec.EvaluationContext(c); err != nil {
		return nil, err
	}
	switch n := node.(type) {
	case *plan.FunctionFromNode:
		return preflightFunctionFrom(c, n)
	case *plan.SetProjectNode:
		return preflightQuerySet(c, n)
	case *plan.WindowNode:
		return plan.RewriteQueryExpressions(
			n,
			func(expr expr.Expr) (expr.Expr, bool, error) { return exec.PreflightCoercions(c, expr) },
			func(child plan.Node) (plan.Node, error) {
				if child == n {
					return child, nil
				}
				return PreflightQuery(c, child)
			},
		)
	case *plan.SetNode:
		return preflightSet(c, n)
	case *plan.RecursiveUnionNode:
		bound, err := preflightSet(c, &n.SetNode)
		if err != nil {
			return nil, err
		}
		copy := *n
		copy.SetNode = *bound.(*plan.SetNode)
		if n.Cycle != nil {
			recipe := *n.Cycle
			recipe.Mark, _, err = exec.PreflightCoercions(c, recipe.Mark)
			if err != nil {
				return nil, err
			}
			recipe.Fallback, _, err = exec.PreflightCoercions(c, recipe.Fallback)
			if err != nil {
				return nil, err
			}
			copy.Cycle = &recipe
		}
		return &copy, nil
	case *plan.WorktableScanNode:
		return n, nil
	case *plan.DistinctNode:
		return preflightDistinct(c, n)
	case *plan.DistinctOnNode:
		return preflightDistinctOn(c, n)
	case *plan.DerivedNode:
		// Ordinary queries retain their runtime projection frontier. Rule
		// programs prepare only the child payload retained by producer demand.
		if !c.PlanStaticOperators || n.Query == nil {
			return n, nil
		}
		root, err := PreflightQuery(c, n.Query.Root)
		if err != nil {
			return nil, err
		}
		if root == n.Query.Root {
			return n, nil
		}
		copy, query := *n, *n.Query
		query.Root = root
		copy.Query = &query
		return &copy, nil
	case *plan.LimitNode:
		child, err := PreflightQuery(c, n.Child)
		if err != nil {
			return nil, err
		}
		// Bounds retain their ordered runtime coercion and value-check frontier.
		// Folding COUNT here could overtake a failing OFFSET.
		if child != n.Child {
			copy := *n
			copy.Child = child
			return &copy, nil
		}
		return n, nil
	case *plan.EvaluationNode:
		return preflightEvaluationNode(c, n)
	case *plan.RowLockNode:
		child, err := PreflightQuery(c, n.Child)
		if err != nil {
			return nil, err
		}
		if child != n.Child {
			copy := *n
			copy.Child = child
			return &copy, nil
		}
		return n, nil
	case *plan.JoinNode:
		return preflightJoin(c, n)
	case *plan.SourceNode:
		// Sampling count coercion/value checks belong to demanded source
		// startup, like runtime query bounds. Keep constant WHERE rejection's
		// existing ability to avoid this frontier.
		return n, nil
	case *plan.SingletonNode, *plan.NamedRelationScanNode:
		return n, nil
	case *plan.ValuesNode:
		return preflightValuesNode(c, n, node)
	case *plan.AggregateNode:
		return preflightAggregateNode(c, n, node)
	case *plan.FilterNode:
		predicate, changed, err := exec.PreflightCoercions(c, n.Predicate)
		if err != nil {
			return nil, err
		}
		child, err := PreflightQuery(c, n.Child)
		if err != nil {
			return nil, err
		}
		if changed || child != n.Child {
			copy := *n
			copy.Child, copy.Predicate = child, predicate
			return &copy, nil
		}
	case *plan.SortNode:
		return preflightSortNode(c, n, node)
	case *plan.ProjectNode:
		// Projection initialization precedes opening its child. CHECK recipes
		// may fail here, but checked conversion truth stays in each runtime row.
		var expressions []expr.Expr
		var analysis []expr.Expr
		for i, expression := range n.Expressions {
			folded, changed, err := exec.PreflightCoercions(c, expression)
			if err != nil {
				return nil, err
			}
			if changed {
				if expressions == nil {
					expressions = append([]expr.Expr(nil), n.Expressions...)
				}
				expressions[i] = folded
				// Retained originals must follow this occurrence's completed
				// planning, not independently prepare unused value payloads.
				// Keep unmatched carriers (such as unused window clauses) for
				// their existing current-invoker admission and lifetime checks.
				for j, original := range n.AnalysisExpressions {
					if expr.InfoOf(expression) != expr.InfoOf(original) || !analyze.SameGroupExpression(expression, original) {
						continue
					}
					if analysis == nil {
						analysis = append([]expr.Expr(nil), n.AnalysisExpressions...)
					}
					analysis[j] = folded
				}
			}
		}
		if expressions != nil || analysis != nil {
			copy := *n
			if expressions != nil {
				copy.Expressions = expressions
			}
			if analysis != nil {
				copy.AnalysisExpressions = analysis
			}
			n, node = &copy, &copy
			expressions = nil
		}
		pruned, err := analyze.PruneProjectWindows(n)
		if err != nil {
			return nil, err
		}
		n, node = pruned, pruned
		if c.PlanStaticOperators {
			// Use surviving scalar recipes, not dead conditional branches, to
			// choose child payload demand. Scalar preparation keeps its usual
			// precedence over opening/preparing the source.
			demanded, err := ruleQueryProducerDemand(n, nil, 0)
			if err != nil {
				return nil, err
			}
			n, node = demanded.(*plan.ProjectNode), demanded
		}
		child, err := PreflightQuery(c, n.Child)
		if err != nil {
			return nil, err
		}
		for i, expression := range n.Expressions {
			if expressions != nil {
				expression = expressions[i]
			}
			if owned, changed := analyze.QueryScalarOwner(child, expression); changed {
				if expressions == nil {
					expressions = append([]expr.Expr(nil), n.Expressions...)
				}
				expressions[i] = owned
			}
		}
		if expressions != nil || child != n.Child {
			copy := *n
			copy.Child = child
			if expressions != nil {
				copy.Expressions = expressions
			}
			return &copy, nil
		}
	default:
		return nil, fmt.Errorf("stuntgres: invalid logical query node")
	}
	return node, nil
}

// preflightEvaluationNode is the *plan.EvaluationNode case of PreflightQuery.
func preflightEvaluationNode(c *exec.Context, n *plan.EvaluationNode) (plan.Node, error) {
	child, err := PreflightQuery(c, n.Child)
	if err != nil {
		return nil, err
	}
	var expressions []expr.Expr
	for i, operand := range n.Expressions {
		folded, changed, err := exec.PreflightCoercions(c, operand)
		if err != nil {
			return nil, err
		}
		if owned, did := analyze.QueryScalarOwner(child, folded); did {
			folded, changed = owned, true
		}
		if changed {
			if expressions == nil {
				expressions = append([]expr.Expr(nil), n.Expressions...)
			}
			expressions[i] = folded
		}
	}
	if child != n.Child || expressions != nil {
		copy := *n
		copy.Child = child
		if expressions != nil {
			copy.Expressions = expressions
		}
		return &copy, nil
	}
	return n, nil
}

// preflightValuesNode is the *plan.ValuesNode case of PreflightQuery.
func preflightValuesNode(c *exec.Context, n *plan.ValuesNode, node plan.Node) (plan.Node, error) {
	var rows [][]expr.Expr
	for i, row := range n.Rows {
		var expressions []expr.Expr
		for j, expression := range row {
			folded, changed, err := exec.PreflightCoercions(c, expression)
			if err != nil {
				return nil, err
			}
			if changed {
				if expressions == nil {
					expressions = append([]expr.Expr(nil), row...)
				}
				expressions[j] = folded
			}
		}
		if expressions != nil {
			if rows == nil {
				rows = append([][]expr.Expr(nil), n.Rows...)
			}
			rows[i] = expressions
		}
	}
	if rows != nil {
		copy := *n
		copy.Rows = rows
		return &copy, nil
	}
	return node, nil
}

// preflightAggregateNode is the *plan.AggregateNode case of PreflightQuery.
func preflightAggregateNode(c *exec.Context, n *plan.AggregateNode, node plan.Node) (plan.Node, error) {
	if n.PresenceOnly {
		child, err := PreflightQuery(c, n.Child)
		if err != nil {
			return nil, err
		}
		if child == n.Child {
			return n, nil
		}
		copy := *n
		copy.Child = child
		return &copy, nil
	}
	var keys []expr.Expr
	for i, key := range n.Keys {
		folded, replacement, err := exec.PreflightCoercions(c, key)
		if err != nil {
			return nil, err
		}
		if replacement {
			if keys == nil {
				keys = append([]expr.Expr(nil), n.Keys...)
			}
			keys[i] = folded
		}
	}
	var dependent []expr.Expr
	for i, expression := range n.Dependent {
		folded, replacement, err := exec.PreflightCoercions(c, expression)
		if err != nil {
			return nil, err
		}
		if replacement {
			if dependent == nil {
				dependent = append([]expr.Expr(nil), n.Dependent...)
			}
			dependent[i] = folded
		}
	}
	var calls []plan.AggregateCall
	for i, call := range n.Calls {
		// Ordered-set direct expressions remain group-finalization owned:
		// preflight must not evaluate them for absent keyed groups.
		argumentsCopied := false
		for j := 0; j <= len(call.Arguments); j++ {
			expression := call.Filter
			if j < len(call.Arguments) {
				expression = call.Arguments[j]
			}
			if expression == nil {
				continue
			}
			folded, replacement, err := exec.PreflightCoercions(c, expression)
			if err != nil {
				return nil, err
			}
			if replacement {
				if calls == nil {
					calls = append([]plan.AggregateCall(nil), n.Calls...)
				}
				if j < len(call.Arguments) {
					if !argumentsCopied {
						calls[i].Arguments = append([]expr.Expr(nil), call.Arguments...)
						argumentsCopied = true
					}
					calls[i].Arguments[j] = folded
				} else {
					calls[i].Filter = folded
				}
			}
		}
		var order []plan.SortKey
		for k, key := range call.Order {
			folded, replacement, err := exec.PreflightCoercions(c, key.Expression)
			if err != nil {
				return nil, err
			}
			if replacement {
				if order == nil {
					order = append([]plan.SortKey(nil), call.Order...)
				}
				order[k].Expression = folded
			}
		}
		if order != nil {
			if calls == nil {
				calls = append([]plan.AggregateCall(nil), n.Calls...)
			}
			calls[i].Order = order
		}
	}
	child, err := PreflightQuery(c, n.Child)
	if err != nil {
		return nil, err
	}
	if keys != nil || dependent != nil || calls != nil || child != n.Child {
		copy := *n
		copy.Child = child
		if keys != nil {
			copy.Keys = keys
		}
		if dependent != nil {
			copy.Dependent = dependent
		}
		if calls != nil {
			copy.Calls = calls
		}
		return &copy, nil
	}
	return node, nil
}

// preflightSortNode is the *plan.SortNode case of PreflightQuery.
func preflightSortNode(c *exec.Context, n *plan.SortNode, node plan.Node) (plan.Node, error) {
	if n.PresenceOnly {
		child, err := PreflightQuery(c, n.Child)
		if err != nil {
			return nil, err
		}
		if child == n.Child {
			return n, nil
		}
		copy := *n
		copy.Child = child
		return &copy, nil
	}
	var keys []plan.SortKey
	for i, key := range n.Keys {
		if key.Expression.CollationIndeterminate() {
			return nil, analyze.SetOrderCollationError()
		}
		folded, changed, err := exec.PreflightCoercions(c, key.Expression)
		if err != nil {
			return nil, err
		}
		if changed {
			if keys == nil {
				keys = append([]plan.SortKey(nil), n.Keys...)
			}
			keys[i].Expression = folded
		}
	}
	var outputs []expr.Expr
	for i, operand := range n.Outputs {
		folded, changed, err := exec.PreflightCoercions(c, operand)
		if err != nil {
			return nil, err
		}
		if changed {
			if outputs == nil {
				outputs = append([]expr.Expr(nil), n.Outputs...)
			}
			outputs[i] = folded
		}
	}
	child, err := PreflightQuery(c, n.Child)
	if err != nil {
		return nil, err
	}
	if child != n.Child || keys != nil || outputs != nil {
		copy := *n
		copy.Child = child
		if keys != nil {
			copy.Keys = keys
		}
		if outputs != nil {
			copy.Outputs = outputs
		}
		return &copy, nil
	}
	return node, nil
}

func preflightJoin(c *exec.Context, n *plan.JoinNode) (plan.Node, error) {
	left, err := PreflightQuery(c, n.Left)
	if err != nil {
		return nil, err
	}
	right, err := PreflightQuery(c, n.Right)
	if err != nil {
		return nil, err
	}
	predicate := n.Predicate
	changed := false
	if predicate != nil {
		predicate, changed, err = exec.PreflightCoercions(c, predicate)
		if err != nil {
			return nil, err
		}
	}
	var merges []expr.Expr
	for i, expression := range n.Merges {
		folded, replacement, err := exec.PreflightCoercions(c, expression)
		if err != nil {
			return nil, err
		}
		if replacement {
			if merges == nil {
				merges = append([]expr.Expr(nil), n.Merges...)
			}
			merges[i] = folded
		}
	}
	if changed || merges != nil || left != n.Left || right != n.Right {
		copy := *n
		copy.Left, copy.Right, copy.Predicate = left, right, predicate
		if merges != nil {
			copy.Merges = merges
		}
		return &copy, nil
	}
	return n, nil
}

func preflightSet(c *exec.Context, n *plan.SetNode) (plan.Node, error) {
	left, err := PreflightQuery(c, n.Left)
	if err != nil {
		return nil, err
	}
	right, err := PreflightQuery(c, n.Right)
	if err != nil {
		return nil, err
	}
	copy := *n
	copy.Left, copy.Right = left.(*plan.ProjectNode), right.(*plan.ProjectNode)
	changed := left != n.Left || right != n.Right
	for side, expressions := range [2][]expr.Expr{n.LeftExpressions, n.RightExpressions} {
		var next []expr.Expr
		for i, expression := range expressions {
			folded, different, err := exec.PreflightCoercions(c, expression)
			if err != nil {
				return nil, err
			}
			if different {
				if next == nil {
					next = append([]expr.Expr(nil), expressions...)
				}
				next[i] = folded
				changed = true
			}
		}
		if next != nil {
			if side == 0 {
				copy.LeftExpressions = next
			} else {
				copy.RightExpressions = next
			}
		}
	}
	if changed {
		return &copy, nil
	}
	return n, nil
}

func preflightDistinct(c *exec.Context, n *plan.DistinctNode) (plan.Node, error) {
	if n.PresenceOnly {
		child, err := PreflightQuery(c, n.Child)
		if err != nil {
			return nil, err
		}
		if child == n.Child {
			return n, nil
		}
		copy := *n
		copy.Child = child
		return &copy, nil
	}
	child, err := PreflightQuery(c, n.Child)
	if err != nil {
		return nil, err
	}
	var expressions []expr.Expr
	for i, expression := range n.Expressions {
		folded, changed, err := exec.PreflightCoercions(c, expression)
		if err != nil {
			return nil, err
		}
		if owned, did := analyze.QueryScalarOwner(child, folded); did {
			folded, changed = owned, true
		}
		if changed {
			if expressions == nil {
				expressions = append([]expr.Expr(nil), n.Expressions...)
			}
			expressions[i] = folded
		}
	}
	if child != n.Child || expressions != nil {
		copy := *n
		copy.Child = child
		if expressions != nil {
			copy.Expressions = expressions
		}
		return &copy, nil
	}
	return n, nil
}

func preflightDistinctOn(c *exec.Context, n *plan.DistinctOnNode) (plan.Node, error) {
	child, err := PreflightQuery(c, n.Child)
	if err != nil {
		return nil, err
	}
	var expressions []expr.Expr
	if !n.PresenceOnly {
		for i, expression := range n.Expressions {
			folded, changed, err := exec.PreflightCoercions(c, expression)
			if err != nil {
				return nil, err
			}
			if changed {
				if expressions == nil {
					expressions = append([]expr.Expr(nil), n.Expressions...)
				}
				expressions[i] = folded
			}
		}
	}
	if child == n.Child && expressions == nil {
		return n, nil
	}
	copy := *n
	copy.Child = child
	if expressions != nil {
		copy.Expressions = expressions
	}
	return &copy, nil
}

func preflightFunctionFrom(c *exec.Context, n *plan.FunctionFromNode) (plan.Node, error) {
	// Plan every child before simplifying a source call. Keep the analyzed
	// call carrier: it owns aliases, record expansion and the fixed stage width.
	planned, err := plan.RewriteQueryExpressions(n, func(expr expr.Expr) (expr.Expr, bool, error) {
		return exec.PreflightCoercions(c, expr)
	})
	if err != nil {
		return nil, err
	}
	source := planned.(*plan.FunctionFromNode)
	var scalarNull []bool
	for i, call := range source.Calls {
		if !exec.StrictScalarFunctionSource(call) {
			continue
		}
		next, _, err := exec.SimplifyConditional(c, call, false)
		if err != nil {
			return nil, err
		}
		if exec.RandomLiteralNull(next) {
			if scalarNull == nil {
				scalarNull = make([]bool, len(source.Calls))
			}
			scalarNull[i] = true
		}
	}
	if scalarNull == nil && source.ScalarNull == nil {
		return source, nil
	}
	copy := *source
	copy.ScalarNull = scalarNull
	return &copy, nil
}

// Legality and source opening consume the same execution-owned projection and
// scheduled producers. Frozen authorization reads and dependencies are unchanged.
func PrepareStoredExecutionRoot(c *exec.Context, definition *stored.View, outputUses []int) (plan.Node, map[int][]int32, error) {
	demanded := definition.Query().Root
	if project, ok := demanded.(*plan.ProjectNode); ok {
		var err error
		demanded, err = StoredProjectionDemand(project, outputUses)
		if err != nil {
			return nil, nil, err
		}
	} else {
		for _, slot := range outputUses {
			if slot < 0 || slot >= len(demanded.Schema()) {
				return nil, nil, fmt.Errorf("stuntgres: invalid stored projection use")
			}
		}
	}
	root, err := PreflightQuery(c, demanded)
	if err != nil {
		return nil, nil, err
	}
	reads := analyze.QueryExecutionSourceReads(root, nil)
	if source, ok := root.(*plan.SourceNode); ok {
		if source.Occurrence < 0 || source.Occurrence >= len(definition.Sources()) {
			return nil, nil, fmt.Errorf("stuntgres: invalid stored source occurrence")
		}
		attributes := definition.Sources()[source.Occurrence].Attributes
		if outputUses == nil {
			reads[source.Occurrence] = attributes
		} else {
			items := make([]int32, 0, len(outputUses))
			for _, slot := range outputUses {
				if slot >= len(attributes) {
					return nil, nil, fmt.Errorf("stuntgres: invalid stored source attribute")
				}
				found := false
				for _, attribute := range items {
					found = found || attribute == attributes[slot]
				}
				if !found {
					items = append(items, attributes[slot])
				}
			}
			reads[source.Occurrence] = items
		}
	}
	return root, reads, nil
}
