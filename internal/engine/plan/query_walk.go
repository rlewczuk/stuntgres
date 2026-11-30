package plan

import (
	"fmt"

	"stuntgres/internal/engine/expr"
)

// queryRewriteWalker is one RewriteQueryExpressions call: the sticky changed flag and err of the
// children rewritten so far.
type queryRewriteWalker struct {
	changed bool
	err     error
}

// queryRewriteChildren rewrites the children of one node for RewriteQueryExpressions; its closures
// stay closures so that the caller's rewrite callbacks are not moved to the heap.
type queryRewriteChildren struct {
	child       func(old Node) Node
	expression  func(old expr.Expr) expr.Expr
	args        func(old []expr.Expr) []expr.Expr
	stringCalls func(old []expr.Expr) []expr.Expr
}

// Copy only paths changed by an expression rewrite. Query-local frame identities
// and analyzed schemas are preserved across outer grouping and stored replay.
func RewriteQueryExpressions(node Node, rewrite func(expr.Expr) (expr.Expr, bool, error), rewriteNode ...func(Node) (Node, error)) (Node, error) {
	if node == nil {
		return nil, nil
	}
	if len(rewriteNode) != 0 && rewriteNode[0] != nil {
		next, err := rewriteNode[0](node)
		if err != nil || next != node {
			return next, err
		}
	}
	w := queryRewriteWalker{}
	child := func(old Node) Node {
		if w.err != nil {
			return old
		}
		next, failure := RewriteQueryExpressions(old, rewrite, rewriteNode...)
		w.err = failure
		w.changed = w.changed || next != old
		return next
	}
	expression := func(old expr.Expr) expr.Expr {
		if old == nil || w.err != nil {
			return old
		}
		next, different, failure := rewrite(old)
		w.err = failure
		w.changed = w.changed || different
		return next
	}
	args := func(old []expr.Expr) []expr.Expr {
		var next []expr.Expr
		for i, item := range old {
			if w.err != nil {
				break
			}
			replaced, different, failure := rewrite(item)
			w.err = failure
			if different {
				if next == nil {
					next = append([]expr.Expr(nil), old...)
				}
				next[i] = replaced
				w.changed = true
			}
		}
		if next == nil {
			return old
		}
		return next
	}
	// Stage-owned set calls cannot be replaced by outer GROUP keys or folded
	// into scalars. Their lexical arguments still use the ordinary rewrite.
	stringCalls := func(old []expr.Expr) []expr.Expr {
		var next []expr.Expr
		for i, call := range old {
			original := call.(expr.Composite).Children()
			arguments := args(original)
			if len(arguments) == 0 || &arguments[0] == &original[0] {
				continue
			}
			if next == nil {
				next = append([]expr.Expr(nil), old...)
			}
			if w.err == nil {
				next[i], w.err = expr.Substitute(call.(expr.Composite), expr.InfoOf(call), arguments)
			}
		}
		if next == nil {
			return old
		}
		return next
	}
	ch := queryRewriteChildren{
		child:       child,
		expression:  expression,
		args:        args,
		stringCalls: stringCalls,
	}
	var out Node
	switch n := node.(type) {
	case *FunctionFromNode:
		calls := stringCalls(n.Calls)
		if w.changed && w.err == nil {
			copy := *n
			copy.Calls = calls
			out = &copy
		}
	case *SetProjectNode:
		return w.setProjectNode(ch, n, node)
	case *SetNode:
		left, right := child(n.Left), child(n.Right)
		leftExpressions, rightExpressions := args(n.LeftExpressions), args(n.RightExpressions)
		if w.changed && w.err == nil {
			copy := *n
			copy.Left, copy.Right = left.(*ProjectNode), right.(*ProjectNode)
			copy.LeftExpressions, copy.RightExpressions = leftExpressions, rightExpressions
			out = &copy
		}
	case *RecursiveUnionNode:
		return w.recursiveUnionNode(ch, n, node)
	case *WorktableScanNode:
		return node, nil
	case *SourceNode:
		if n.Sample != nil {
			count := expression(n.Sample.Argument)
			if w.changed && w.err == nil {
				copy, sample := *n, *n.Sample
				sample.Argument = count
				copy.Sample = &sample
				out = &copy
			}
		}
	case *NamedRelationScanNode, *SingletonNode:
		return node, nil
	case *ProjectNode:
		input, expressions := child(n.Child), args(n.Expressions)
		analysis := args(n.AnalysisExpressions)
		if w.changed && w.err == nil {
			copy := *n
			copy.Child, copy.Expressions, copy.AnalysisExpressions = input, expressions, analysis
			out = &copy
		}
	case *DistinctNode:
		input, expressions := child(n.Child), args(n.Expressions)
		if w.changed && w.err == nil {
			copy := *n
			copy.Child, copy.Expressions = input, expressions
			out = &copy
		}
	case *DistinctOnNode:
		input, expressions := child(n.Child), args(n.Expressions)
		if w.changed && w.err == nil {
			copy := *n
			copy.Child, copy.Expressions = input, expressions
			out = &copy
		}
	case *FilterNode:
		input, predicate := child(n.Child), expression(n.Predicate)
		if w.changed && w.err == nil {
			copy := *n
			copy.Child, copy.Predicate = input, predicate
			out = &copy
		}
	case *RowLockNode:
		input := child(n.Child)
		if w.changed && w.err == nil {
			copy := *n
			copy.Child = input
			out = &copy
		}
	case *LimitNode:
		input := child(n.Child)
		offset, count := expression(n.Offset), expression(n.Count)
		if w.changed && w.err == nil {
			copy := *n
			copy.Child, copy.Offset, copy.Count = input, offset, count
			out = &copy
		}
	case *EvaluationNode:
		input, expressions := child(n.Child), args(n.Expressions)
		if w.changed && w.err == nil {
			copy := *n
			copy.Child, copy.Expressions = input, expressions
			out = &copy
		}
	case *JoinNode:
		left, right := child(n.Left), child(n.Right)
		predicate, merges := expression(n.Predicate), args(n.Merges)
		if w.changed && w.err == nil {
			copy := *n
			copy.Left, copy.Right, copy.Predicate, copy.Merges = left, right, predicate, merges
			out = &copy
		}
	case *DerivedNode:
		if n.Query == nil {
			break
		}
		root := child(n.Query.Root)
		if root != n.Query.Root && w.err == nil {
			copy := *n
			query := *n.Query
			query.Root = root
			copy.Query = &query
			out = &copy
		}
	case *SortNode:
		return w.sortNode(ch, n, node, rewrite)
	case *WindowNode:
		return w.windowNode(ch, n, node, rewrite)
	case *AggregateNode:
		return w.aggregateNode(ch, n, node, rewrite)
	case *ValuesNode:
		return w.valuesNode(ch, n, node)
	default:
		return nil, fmt.Errorf("stuntgres: invalid query expression rewrite node %T", node)
	}
	return w.result(node, out)
}

// setProjectNode is the *SetProjectNode case of RewriteQueryExpressions.
func (w *queryRewriteWalker) setProjectNode(ch queryRewriteChildren, n *SetProjectNode, node Node) (Node, error) {
	var out Node
	input := ch.child(n.Child)
	calls := ch.stringCalls(n.Calls)
	scalars := ch.args(n.Scalars)
	template := n.Template
	if template != nil {
		expressions, origins, scalars := ch.args(template.Expressions), ch.args(template.Origins), ch.args(template.Scalars)
		if len(expressions) != 0 && &expressions[0] != &template.Expressions[0] ||
			len(origins) != 0 && &origins[0] != &template.Origins[0] ||
			len(scalars) != 0 && &scalars[0] != &template.Scalars[0] {
			copy := *template
			copy.Expressions, copy.Origins, copy.Scalars = expressions, origins, scalars
			template = &copy
		}
	}
	if w.changed && w.err == nil {
		copy := *n
		copy.Child, copy.Calls, copy.Scalars = input, calls, scalars
		copy.Template = template
		out = &copy
	}
	return w.result(node, out)
}

// recursiveUnionNode is the *RecursiveUnionNode case of RewriteQueryExpressions.
func (w *queryRewriteWalker) recursiveUnionNode(
	ch queryRewriteChildren,
	n *RecursiveUnionNode,
	node Node,
) (Node, error) {
	var out Node
	left, right := ch.child(n.Left), ch.child(n.Right)
	leftExpressions, rightExpressions := ch.args(n.LeftExpressions), ch.args(n.RightExpressions)
	cycle := n.Cycle
	if cycle != nil {
		marks := ch.args([]expr.Expr{cycle.Mark, cycle.Fallback})
		if marks[0] != cycle.Mark || marks[1] != cycle.Fallback {
			copy := *cycle
			copy.Mark, copy.Fallback = marks[0], marks[1]
			cycle = &copy
		}
	}
	if w.changed && w.err == nil {
		copy := *n
		copy.Left, copy.Right = left.(*ProjectNode), right.(*ProjectNode)
		copy.LeftExpressions, copy.RightExpressions = leftExpressions, rightExpressions
		copy.Cycle = cycle
		out = &copy
	}
	return w.result(node, out)
}

// sortNode is the *SortNode case of RewriteQueryExpressions.
func (w *queryRewriteWalker) sortNode(
	ch queryRewriteChildren,
	n *SortNode,
	node Node,
	rewrite func(expr.Expr) (expr.Expr, bool, error),
) (Node, error) {
	var out Node
	input, outputs := ch.child(n.Child), ch.args(n.Outputs)
	var keys []SortKey
	for i, key := range n.Keys {
		if w.err != nil {
			break
		}
		next, different, failure := rewrite(key.Expression)
		w.err = failure
		if different {
			if keys == nil {
				keys = append([]SortKey(nil), n.Keys...)
			}
			keys[i].Expression = next
			w.changed = true
		}
	}
	if w.changed && w.err == nil {
		copy := *n
		copy.Child, copy.Outputs = input, outputs
		if keys != nil {
			copy.Keys = keys
		}
		out = &copy
	}
	return w.result(node, out)
}

// windowNode is the *WindowNode case of RewriteQueryExpressions.
func (w *queryRewriteWalker) windowNode(
	ch queryRewriteChildren,
	n *WindowNode,
	node Node,
	rewrite func(expr.Expr) (expr.Expr, bool, error),
) (Node, error) {
	var out Node
	input := ch.child(n.Child)
	var calls []WindowCall
	for i, call := range n.Calls {
		if call.AnalysisOnly {
			continue
		}
		arguments := ch.args(call.Arguments)
		if len(arguments) > 0 && &arguments[0] != &call.Arguments[0] {
			if calls == nil {
				calls = append([]WindowCall(nil), n.Calls...)
			}
			calls[i].Arguments = arguments
			w.changed = true
		}
		for j, expression := range [4]expr.Expr{call.Argument, call.Ordinal, call.DefaultValue, call.Filter} {
			if expression == nil || w.err != nil {
				continue
			}
			next, different, failure := rewrite(expression)
			w.err = failure
			if different {
				if calls == nil {
					calls = append([]WindowCall(nil), n.Calls...)
				}
				switch j {
				case 0:
					calls[i].Argument = next
				case 1:
					calls[i].Ordinal = next
				case 2:
					calls[i].DefaultValue = next
				case 3:
					calls[i].Filter = next
				}
				w.changed = true
			}
		}
	}
	var specs []WindowSpec
	for i, spec := range n.Specs {
		if !n.SpecActive(i) {
			continue
		}
		partition := ch.args(spec.Partition)
		specChanged := len(partition) > 0 && &partition[0] != &spec.Partition[0]
		var order []SortKey
		for j, key := range spec.Order {
			if w.err != nil {
				break
			}
			next, different, failure := rewrite(key.Expression)
			w.err = failure
			if different {
				if order == nil {
					order = append([]SortKey(nil), spec.Order...)
				}
				order[j].Expression = next
				specChanged = true
				w.changed = true
			}
		}
		frame := spec.Frame
		for _, bound := range []*WindowBound{&frame.Start, &frame.End} {
			if bound.Offset == nil || w.err != nil {
				continue
			}
			next, different, failure := rewrite(bound.Offset)
			w.err = failure
			if different {
				bound.Offset = next
				specChanged = true
				w.changed = true
			}
		}
		if specChanged {
			if specs == nil {
				specs = append([]WindowSpec(nil), n.Specs...)
			}
			specs[i].Partition = partition
			specs[i].Frame = frame
			if order != nil {
				specs[i].Order = order
			}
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
		out = &copy
	}
	return w.result(node, out)
}

// aggregateNode is the *AggregateNode case of RewriteQueryExpressions.
func (w *queryRewriteWalker) aggregateNode(
	ch queryRewriteChildren,
	n *AggregateNode,
	node Node,
	rewrite func(expr.Expr) (expr.Expr, bool, error),
) (Node, error) {
	var out Node
	input, keys, dependent := ch.child(n.Child), ch.args(n.Keys), ch.args(n.Dependent)
	var calls []AggregateCall
	for i, call := range n.Calls {
		if w.err != nil {
			break
		}
		nextCall := call
		callChanged := false
		for j := 0; j <= len(call.Arguments); j++ {
			operand := call.Filter
			if j < len(call.Arguments) {
				operand = call.Arguments[j]
			}
			if operand == nil || w.err != nil {
				continue
			}
			next, different, failure := rewrite(operand)
			w.err = failure
			if different {
				if j < len(call.Arguments) {
					if !callChanged {
						nextCall.Arguments = append([]expr.Expr(nil), call.Arguments...)
					}
					nextCall.Arguments[j] = next
				} else {
					nextCall.Filter = next
				}
				callChanged = true
			}
		}
		var direct []expr.Expr
		for j, operand := range call.Direct {
			if w.err != nil {
				break
			}
			next, different, failure := rewrite(operand)
			w.err = failure
			if different {
				if direct == nil {
					direct = append([]expr.Expr(nil), call.Direct...)
				}
				direct[j] = next
				callChanged = true
			}
		}
		if direct != nil {
			nextCall.Direct = direct
		}
		var order []SortKey
		for k, key := range call.Order {
			if w.err != nil {
				break
			}
			next, different, failure := rewrite(key.Expression)
			w.err = failure
			if different {
				if order == nil {
					order = append([]SortKey(nil), call.Order...)
				}
				order[k].Expression = next
				callChanged = true
			}
		}
		if callChanged {
			if order != nil {
				nextCall.Order = order
			}
			if calls == nil {
				calls = append([]AggregateCall(nil), n.Calls...)
			}
			calls[i] = nextCall
			w.changed = true
		}
	}
	if w.changed && w.err == nil {
		copy := *n
		copy.Child, copy.Keys = input, keys
		copy.Dependent = dependent
		if calls != nil {
			copy.Calls = calls
		}
		out = &copy
	}
	return w.result(node, out)
}

// valuesNode is the *ValuesNode case of RewriteQueryExpressions.
func (w *queryRewriteWalker) valuesNode(ch queryRewriteChildren, n *ValuesNode, node Node) (Node, error) {
	var out Node
	var rows [][]expr.Expr
	for i, row := range n.Rows {
		next := ch.args(row)
		if w.changed && rows == nil {
			rows = append([][]expr.Expr(nil), n.Rows...)
		}
		if rows != nil {
			rows[i] = next
		}
	}
	if rows != nil {
		copy := *n
		copy.Rows = rows
		out = &copy
	}
	return w.result(node, out)
}

// result ends every case of RewriteQueryExpressions: the first error, the original node when
// nothing changed, else the copied node.
func (w *queryRewriteWalker) result(node Node, out Node) (Node, error) {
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
	visit(node)
	QueryExpressions(node, func(bound expr.Expr) {
		if bound == nil {
			return
		}
		if edge, ok := bound.(SubqueryExpr); ok && edge.CTEEdge && !includeDefinitions {
			return
		}
		expression(bound)
		WalkExpression(bound, func(n expr.Expr) {
			if s, ok := n.(SubqueryExpr); ok {
				VisitCTEQuery(s.QueryPlan.Root, visit, expression, includeDefinitions)
			}
		})
	})
	left, right := QueryInputs(node)
	VisitCTEQuery(left, visit, expression, includeDefinitions)
	VisitCTEQuery(right, visit, expression, includeDefinitions)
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

func QueryExpressions(node Node, visit func(expr.Expr)) {
	args := func(items []expr.Expr) {
		for _, expr := range items {
			visit(expr)
		}
	}
	switch n := node.(type) {
	case *SourceNode:
		if n.Sample != nil {
			visit(n.Sample.Argument)
		}
	case *FunctionFromNode:
		for _, call := range n.Calls {
			visit(call)
		}
	case *SetProjectNode:
		for _, call := range n.Calls {
			visit(call)
		}
		args(n.Scalars)
		if n.Template != nil {
			args(n.Template.Expressions)
			args(n.Template.Origins)
			args(n.Template.Scalars)
		}
	case *SetNode:
		args(n.LeftExpressions)
		args(n.RightExpressions)
	case *RecursiveUnionNode:
		args(n.LeftExpressions)
		args(n.RightExpressions)
		if c := n.Cycle; c != nil {
			visit(c.Mark)
			visit(c.Fallback)
		}
	case *ProjectNode:
		args(n.Expressions)
		args(n.AnalysisExpressions)
	case *FilterNode:
		visit(n.Predicate)
	case *SortNode:
		for _, key := range n.Keys {
			visit(key.Expression)
		}
		args(n.Outputs)
	case *WindowNode:
		for _, call := range n.Calls {
			if call.AnalysisOnly {
				continue
			}
			args(call.Arguments)
			visit(call.Argument)
			visit(call.Ordinal)
			visit(call.DefaultValue)
			visit(call.Filter)
		}
		for i, spec := range n.Specs {
			if !n.SpecActive(i) {
				continue
			}
			args(spec.Partition)
			for _, key := range spec.Order {
				visit(key.Expression)
			}
			visit(spec.Frame.Start.Offset)
			visit(spec.Frame.End.Offset)
		}
	case *AggregateNode:
		args(n.Keys)
		args(n.Dependent)
		for _, call := range n.Calls {
			call.Expressions(visit)
		}
	case *DistinctNode:
		args(n.Expressions)
	case *DistinctOnNode:
		args(n.Expressions)
	case *LimitNode:
		visit(n.Offset)
		visit(n.Count)
	case *EvaluationNode:
		args(n.Expressions)
	case *JoinNode:
		visit(n.Predicate)
		args(n.Merges)
	case *ValuesNode:
		for _, row := range n.Rows {
			args(row)
		}
	}
}
