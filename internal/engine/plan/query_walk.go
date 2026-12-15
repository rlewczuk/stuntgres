package plan

import (
	"fmt"

	"stuntgres/internal/engine/expr"
)

// queryExprWalker traverses a single query node in visit mode (visit != nil)
// or copy-on-write rewrite mode (rewrite != nil).
type queryExprWalker struct {
	visit       func(expr.Expr)
	rewrite     func(expr.Expr) (expr.Expr, bool, error)
	rewriteNode func(Node) (Node, error)
	changed     bool
	err         error
}

// Copy only paths changed by an expression rewrite. Query-local frame identities
// and analyzed schemas are preserved across outer grouping and stored replay.
func RewriteQueryExpressions(node Node, rewrite func(expr.Expr) (expr.Expr, bool, error), rewriteNode ...func(Node) (Node, error)) (Node, error) {
	var hook func(Node) (Node, error)
	if len(rewriteNode) != 0 {
		hook = rewriteNode[0]
	}
	return rewriteQueryExpressions(node, rewrite, hook)
}

func rewriteQueryExpressions(node Node, rewrite func(expr.Expr) (expr.Expr, bool, error), hook func(Node) (Node, error)) (Node, error) {
	if node == nil {
		return nil, nil
	}
	if hook != nil {
		next, err := hook(node)
		if err != nil || next != node {
			return next, err
		}
	}
	w := queryExprWalker{rewrite: rewrite, rewriteNode: hook}
	out, ok := w.walkNode(node)
	if !ok {
		return nil, fmt.Errorf("stuntgres: invalid query expression rewrite node %T", node)
	}
	return w.result(node, out)
}

func QueryExpressions(node Node, visit func(expr.Expr)) {
	if node == nil {
		return
	}
	w := queryExprWalker{visit: visit}
	w.walkNode(node)
}

func (w *queryExprWalker) child(old Node) Node {
	if w.rewrite == nil || w.err != nil {
		return old
	}
	next, failure := rewriteQueryExpressions(old, w.rewrite, w.rewriteNode)
	w.err = failure
	w.changed = w.changed || next != old
	return next
}

func (w *queryExprWalker) expr(old expr.Expr) (expr.Expr, bool) {
	if w.visit != nil {
		w.visit(old)
		return old, false
	}
	if old == nil || w.err != nil {
		return old, false
	}
	next, different, failure := w.rewrite(old)
	if failure != nil {
		w.err = failure
		return old, false
	}
	if different {
		w.changed = true
		return next, true
	}
	return old, false
}

func (w *queryExprWalker) exprs(old []expr.Expr) ([]expr.Expr, bool) {
	if w.visit != nil {
		for _, item := range old {
			w.visit(item)
		}
		return old, false
	}
	var next []expr.Expr
	for i, item := range old {
		if w.err != nil {
			break
		}
		if item == nil {
			continue
		}
		replaced, different, failure := w.rewrite(item)
		if failure != nil {
			w.err = failure
			break
		}
		if different {
			if next == nil {
				next = append([]expr.Expr(nil), old...)
			}
			next[i] = replaced
			w.changed = true
		}
	}
	if next == nil {
		return old, false
	}
	return next, true
}

// Set calls cannot be replaced by outer GROUP keys or folded into scalars.
// Visit mode inspects the whole call; rewrite mode rewrites only its arguments.
func (w *queryExprWalker) setCalls(old []expr.Expr) ([]expr.Expr, bool) {
	if w.visit != nil {
		for _, call := range old {
			w.visit(call)
		}
		return old, false
	}
	var next []expr.Expr
	for i, call := range old {
		if w.err != nil {
			break
		}
		composite := call.(expr.Composite)
		arguments, changed := w.exprs(composite.Children())
		if !changed || w.err != nil {
			continue
		}
		if next == nil {
			next = append([]expr.Expr(nil), old...)
		}
		next[i], w.err = expr.Substitute(composite, expr.InfoOf(call), arguments)
	}
	if next == nil {
		return old, false
	}
	return next, true
}

func (w *queryExprWalker) sortKeys(old []SortKey) ([]SortKey, bool) {
	if w.visit != nil {
		for _, key := range old {
			w.visit(key.Expression)
		}
		return old, false
	}
	var next []SortKey
	for i, key := range old {
		if w.err != nil {
			break
		}
		expression, changed := w.expr(key.Expression)
		if changed {
			if next == nil {
				next = append([]SortKey(nil), old...)
			}
			next[i].Expression = expression
		}
	}
	if next == nil {
		return old, false
	}
	return next, true
}

func (w *queryExprWalker) walkNode(node Node) (Node, bool) {
	switch n := node.(type) {
	case *FunctionFromNode:
		calls, _ := w.setCalls(n.Calls)
		if w.changed && w.err == nil {
			copy := *n
			copy.Calls = calls
			return &copy, true
		}
		return node, true
	case *SetProjectNode:
		return w.setProjectNode(n), true
	case *SetNode:
		left, right := w.child(n.Left), w.child(n.Right)
		leftExpressions, _ := w.exprs(n.LeftExpressions)
		rightExpressions, _ := w.exprs(n.RightExpressions)
		if w.changed && w.err == nil {
			copy := *n
			copy.Left, copy.Right = left.(*ProjectNode), right.(*ProjectNode)
			copy.LeftExpressions, copy.RightExpressions = leftExpressions, rightExpressions
			return &copy, true
		}
		return node, true
	case *RecursiveUnionNode:
		return w.recursiveUnionNode(n), true
	case *WorktableScanNode, *NamedRelationScanNode, *SingletonNode:
		return node, true
	case *SourceNode:
		if n.Sample != nil {
			argument, _ := w.expr(n.Sample.Argument)
			seed := n.Sample.Seed
			if seed != nil {
				seed, _ = w.expr(seed)
			}
			if w.changed && w.err == nil {
				copy, sample := *n, *n.Sample
				sample.Argument, sample.Seed = argument, seed
				copy.Sample = &sample
				return &copy, true
			}
		}
		return node, true
	case *ProjectNode:
		input := w.child(n.Child)
		expressions, _ := w.exprs(n.Expressions)
		analysis, _ := w.exprs(n.AnalysisExpressions)
		if w.changed && w.err == nil {
			copy := *n
			copy.Child, copy.Expressions, copy.AnalysisExpressions = input, expressions, analysis
			return &copy, true
		}
		return node, true
	case *DistinctNode:
		input := w.child(n.Child)
		expressions, _ := w.exprs(n.Expressions)
		if w.changed && w.err == nil {
			copy := *n
			copy.Child, copy.Expressions = input, expressions
			return &copy, true
		}
		return node, true
	case *DistinctOnNode:
		input := w.child(n.Child)
		expressions, _ := w.exprs(n.Expressions)
		if w.changed && w.err == nil {
			copy := *n
			copy.Child, copy.Expressions = input, expressions
			return &copy, true
		}
		return node, true
	case *FilterNode:
		input := w.child(n.Child)
		predicate, _ := w.expr(n.Predicate)
		if w.changed && w.err == nil {
			copy := *n
			copy.Child, copy.Predicate = input, predicate
			return &copy, true
		}
		return node, true
	case *RowLockNode:
		input := w.child(n.Child)
		if w.changed && w.err == nil {
			copy := *n
			copy.Child = input
			return &copy, true
		}
		return node, true
	case *LimitNode:
		input := w.child(n.Child)
		offset, _ := w.expr(n.Offset)
		count, _ := w.expr(n.Count)
		if w.changed && w.err == nil {
			copy := *n
			copy.Child, copy.Offset, copy.Count = input, offset, count
			return &copy, true
		}
		return node, true
	case *EvaluationNode:
		input := w.child(n.Child)
		expressions, _ := w.exprs(n.Expressions)
		if w.changed && w.err == nil {
			copy := *n
			copy.Child, copy.Expressions = input, expressions
			return &copy, true
		}
		return node, true
	case *JoinNode:
		left, right := w.child(n.Left), w.child(n.Right)
		predicate, _ := w.expr(n.Predicate)
		merges, _ := w.exprs(n.Merges)
		if w.changed && w.err == nil {
			copy := *n
			copy.Left, copy.Right, copy.Predicate, copy.Merges = left, right, predicate, merges
			return &copy, true
		}
		return node, true
	case *DerivedNode:
		if n.Query != nil {
			root := w.child(n.Query.Root)
			if w.changed && w.err == nil {
				copy := *n
				query := *n.Query
				query.Root = root
				copy.Query = &query
				return &copy, true
			}
		}
		return node, true
	case *SortNode:
		return w.sortNode(n), true
	case *WindowNode:
		return w.windowNode(n), true
	case *AggregateNode:
		return w.aggregateNode(n), true
	case *ValuesNode:
		return w.valuesNode(n), true
	default:
		return nil, false
	}
}

func (w *queryExprWalker) setProjectNode(n *SetProjectNode) Node {
	input := w.child(n.Child)
	calls, _ := w.setCalls(n.Calls)
	scalars, _ := w.exprs(n.Scalars)
	template := n.Template
	if template != nil {
		expressions, exprChanged := w.exprs(template.Expressions)
		origins, originsChanged := w.exprs(template.Origins)
		templateScalars, scalarsChanged := w.exprs(template.Scalars)
		if (exprChanged || originsChanged || scalarsChanged) && w.err == nil {
			copy := *template
			copy.Expressions, copy.Origins, copy.Scalars = expressions, origins, templateScalars
			template = &copy
		}
	}
	if w.changed && w.err == nil {
		copy := *n
		copy.Child, copy.Calls, copy.Scalars = input, calls, scalars
		copy.Template = template
		return &copy
	}
	return n
}

func (w *queryExprWalker) recursiveUnionNode(n *RecursiveUnionNode) Node {
	left, right := w.child(n.Left), w.child(n.Right)
	leftExpressions, _ := w.exprs(n.LeftExpressions)
	rightExpressions, _ := w.exprs(n.RightExpressions)
	cycle := n.Cycle
	if cycle != nil {
		mark, markChanged := w.expr(cycle.Mark)
		fallback, fallbackChanged := w.expr(cycle.Fallback)
		if (markChanged || fallbackChanged) && w.err == nil {
			copy := *cycle
			copy.Mark, copy.Fallback = mark, fallback
			cycle = &copy
		}
	}
	if w.changed && w.err == nil {
		copy := *n
		copy.Left, copy.Right = left.(*ProjectNode), right.(*ProjectNode)
		copy.LeftExpressions, copy.RightExpressions = leftExpressions, rightExpressions
		copy.Cycle = cycle
		return &copy
	}
	return n
}

func (w *queryExprWalker) sortNode(n *SortNode) Node {
	input := w.child(n.Child)
	keys, _ := w.sortKeys(n.Keys)
	outputs, _ := w.exprs(n.Outputs)
	if w.changed && w.err == nil {
		copy := *n
		copy.Child, copy.Keys, copy.Outputs = input, keys, outputs
		return &copy
	}
	return n
}

func (w *queryExprWalker) windowNode(n *WindowNode) Node {
	input := w.child(n.Child)
	var calls []WindowCall
	for i, call := range n.Calls {
		if call.AnalysisOnly {
			continue
		}
		if w.err != nil {
			break
		}
		arguments, argsChanged := w.exprs(call.Arguments)
		argument, argChanged := w.expr(call.Argument)
		ordinal, ordChanged := w.expr(call.Ordinal)
		defaultValue, defChanged := w.expr(call.DefaultValue)
		filter, filterChanged := w.expr(call.Filter)
		if (argsChanged || argChanged || ordChanged || defChanged || filterChanged) && w.err == nil {
			if calls == nil {
				calls = append([]WindowCall(nil), n.Calls...)
			}
			calls[i].Arguments = arguments
			calls[i].Argument = argument
			calls[i].Ordinal = ordinal
			calls[i].DefaultValue = defaultValue
			calls[i].Filter = filter
		}
	}
	var specs []WindowSpec
	for i, spec := range n.Specs {
		if !n.SpecActive(i) {
			continue
		}
		if w.err != nil {
			break
		}
		partition, partChanged := w.exprs(spec.Partition)
		order, orderChanged := w.sortKeys(spec.Order)
		startOffset, startChanged := w.expr(spec.Frame.Start.Offset)
		endOffset, endChanged := w.expr(spec.Frame.End.Offset)
		if (partChanged || orderChanged || startChanged || endChanged) && w.err == nil {
			if specs == nil {
				specs = append([]WindowSpec(nil), n.Specs...)
			}
			specs[i].Partition = partition
			specs[i].Order = order
			specs[i].Frame.Start.Offset = startOffset
			specs[i].Frame.End.Offset = endOffset
		}
	}
	if w.changed && w.err == nil {
		copy := *n
		copy.Child = input
		if calls != nil {
			copy.Calls = calls
		}
		if specs != nil {
			copy.Specs = specs
		}
		return &copy
	}
	return n
}

func (w *queryExprWalker) aggregateNode(n *AggregateNode) Node {
	input := w.child(n.Child)
	keys, _ := w.exprs(n.Keys)
	dependent, _ := w.exprs(n.Dependent)
	var calls []AggregateCall
	for i, call := range n.Calls {
		if w.err != nil {
			break
		}
		nextCall, callChanged := w.aggregateCall(call)
		if callChanged && w.err == nil {
			if calls == nil {
				calls = append([]AggregateCall(nil), n.Calls...)
			}
			calls[i] = nextCall
		}
	}
	if w.changed && w.err == nil {
		copy := *n
		copy.Child, copy.Keys, copy.Dependent = input, keys, dependent
		if calls != nil {
			copy.Calls = calls
		}
		return &copy
	}
	return n
}

func (w *queryExprWalker) aggregateCall(call AggregateCall) (AggregateCall, bool) {
	arguments, argsChanged := w.exprs(call.Arguments)
	direct, directChanged := w.exprs(call.Direct)
	order, orderChanged := w.sortKeys(call.Order)
	filter, filterChanged := w.expr(call.Filter)
	if !(argsChanged || directChanged || orderChanged || filterChanged) || w.err != nil {
		return call, false
	}
	call.Arguments = arguments
	call.Direct = direct
	call.Order = order
	call.Filter = filter
	return call, true
}

func (w *queryExprWalker) valuesNode(n *ValuesNode) Node {
	var rows [][]expr.Expr
	for i, row := range n.Rows {
		if w.err != nil {
			break
		}
		next, changed := w.exprs(row)
		if changed && w.err == nil {
			if rows == nil {
				rows = append([][]expr.Expr(nil), n.Rows...)
			}
			rows[i] = next
		}
	}
	if rows != nil && w.err == nil {
		copy := *n
		copy.Rows = rows
		return &copy
	}
	return n
}

// result ends every case of RewriteQueryExpressions: the first error, the original node when
// nothing changed, else the copied node.
func (w *queryExprWalker) result(node Node, out Node) (Node, error) {
	if w.err != nil {
		return nil, w.err
	}
	if !w.changed {
		return node, nil
	}
	return out, nil
}

// Runtime demand omits unused definitions, while PostgreSQL's static folding
// eligibility inspects even nested WITH bodies that will never execute.
func VisitExecutableQuery(node Node, visit func(Node), expression func(expr.Expr)) {
	VisitCTEQuery(node, visit, expression, false)
}

func VisitCTEQuery(node Node, visit func(Node), expression func(expr.Expr), includeDefinitions bool) {
	if node == nil {
		return
	}
	var walkNode func(Node)
	walkSubquery := func(n expr.Expr) {
		if s, ok := n.(SubqueryExpr); ok {
			walkNode(s.QueryPlan.Root)
		}
	}
	walkExpr := func(bound expr.Expr) {
		if bound == nil {
			return
		}
		if edge, ok := bound.(SubqueryExpr); ok && edge.CTEEdge && !includeDefinitions {
			return
		}
		expression(bound)
		WalkExpression(bound, walkSubquery)
	}
	walkNode = func(cur Node) {
		if cur == nil {
			return
		}
		visit(cur)
		QueryExpressions(cur, walkExpr)
		left, right := QueryInputs(cur)
		walkNode(left)
		walkNode(right)
	}
	walkNode(node)
}

// Logical inputs exclude expression-owned queries. Consumers visit those at
// explicit subquery boundaries, preserving lexical frames and leaf occurrences.
func QueryInputs(node Node) (Node, Node) {
	switch n := node.(type) {
	case *SetProjectNode:
		return n.Child, nil
	case *SetNode:
		return n.Left, n.Right
	case *RecursiveUnionNode:
		return n.Left, n.Right
	case *ProjectNode:
		return n.Child, nil
	case *FilterNode:
		return n.Child, nil
	case *SortNode:
		return n.Child, nil
	case *WindowNode:
		return n.Child, nil
	case *AggregateNode:
		return n.Child, nil
	case *DistinctNode:
		return n.Child, nil
	case *DistinctOnNode:
		return n.Child, nil
	case *LimitNode:
		return n.Child, nil
	case *RowLockNode:
		return n.Child, nil
	case *EvaluationNode:
		return n.Child, nil
	case *JoinNode:
		return n.Left, n.Right
	case *DerivedNode:
		if n.Query != nil {
			return n.Query.Root, nil
		}
	}
	return nil, nil
}
