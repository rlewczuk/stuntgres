package exec

import (
	"context"
	"maps"
	"slices"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// A FROM subquery or view with an evaluation barrier computes whole rows.
// Conjuncts that PostgreSQL's subquery pushdown admits also run below that
// barrier, so a row they reject reaches no target list. The canonical tree and
// the outer conjunct stay in place: only this opening reads the restricted copy.

// qualifyInputs adds to restrictInputs the joins that a WHERE predicate reduces.
func qualifyInputs(state *State, node plan.Node, predicate expr.Expr) func() {
	reduced := state.reduced
	state.reduceJoins(node, predicate)
	restore := restrictInputs(state, node, predicate, whereReach)
	return func() {
		restore()
		state.reduced = reduced
	}
}

// restrictInputs registers the pushable conjuncts of predicate for the inputs
// of node until the returned function restores the state.
func restrictInputs(state *State, node plan.Node, predicate expr.Expr, reach func(*plan.JoinNode, uint8, bool) bool) func() {
	restricted := state.restricted
	restore := func() { state.restricted = restricted }
	if predicate == nil || !anyBarrier(node, state.Source) {
		return restore
	}
	var conjunct func(expr.Expr)
	// Plain columns decide before computed fields; see qualification.
	for _, computed := range [2]bool{false, true} {
		conjunct = func(e expr.Expr) {
			if logical, ok := e.(plan.LogicalExpr); ok && logical.Op == parser.LogicalAnd {
				conjunct(logical.Left)
				conjunct(logical.Right)
				return
			}
			state.restrict(node, e, computed, reach)
		}
		conjunct(predicate)
	}
	return restore
}

// A strict conjunct rejects the rows that null-extend the side it reads, so it
// also passes into the nullable side of an outer join.
func whereReach(join *plan.JoinNode, side uint8, strict bool) bool {
	return strict || join.Kind == parser.JoinInner || side == 1 && join.Kind == parser.JoinLeft || side == 2 && join.Kind == parser.JoinRight
}

func onReach(join *plan.JoinNode, side uint8, _ bool) bool {
	return join.Kind == parser.JoinInner || side == 2 && join.Kind == parser.JoinLeft || side == 1 && join.Kind == parser.JoinRight
}

func (s *State) restrict(node plan.Node, conjunct expr.Expr, computed bool, reach func(*plan.JoinNode, uint8, bool) bool) {
	frame := s.Frame
	if frame == 0 {
		frame = 1
	}
	if volatileExpression(conjunct) {
		return
	}
	if local, ok := deferrableExpression(conjunct, frame, func(query plan.SubqueryExpr) bool { return query.InitPlan }); !local || !ok {
		return
	}
	low, high := columnRange(conjunct)
	if low < 0 {
		return
	}
	strict := strictProjection(conjunct)
	offset := 0
descend:
	for {
		switch n := node.(type) {
		case *plan.FilterNode:
			node = n.Child
		case *plan.JoinNode:
			side := conjunctSide(n, low-offset, high-offset)
			if side == 0 || !reach(n, side, strict) {
				return
			}
			if node = n.Left; side == 2 {
				node, offset = n.Right, offset+n.LeftWidth
			}
			reach = whereReach
		default:
			break descend
		}
	}
	project, inputs, layout, barrier := subqueryRoot(node, s.Source)
	if project == nil || project.FrozenValues || barrier && !leakproofExpression(conjunct) || !needsRestriction(project, inputs, barrier) {
		return
	}
	if _, view := node.(*plan.SourceNode); view && s.sharedReads {
		return // Another reader replays the rows that this one captures.
	}
	if earlier := s.restricted[node]; earlier != nil {
		project = earlier
	}
	evaluation := s.Evaluation(nil)
	evaluation.Context = nil
	width := len(project.Schema())
	if layout != nil {
		width = len(layout)
	}
	predicate := &restrictionPredicate{Expr: conjunct, outer: &evaluation, inputs: make([]expr.Expr, offset+width), late: new(bool), observer: s.observation}
	mapped := true
	plan.WalkExpression(conjunct, func(e expr.Expr) {
		column, ok := e.(plan.ColumnExpr)
		if !ok {
			return
		}
		if column.Slot-offset >= width {
			mapped = false
			return
		}
		slot := column.Slot - offset
		if layout != nil {
			slot = layout[slot]
		}
		if slot < 0 {
			mapped = false
			return
		}
		predicate.inputs[column.Slot] = project.Expressions[slot]
	})
	if !mapped {
		return
	}
	restricted, ok := pushRestriction(project, predicate)
	root, projected := restricted.(*plan.ProjectNode)
	if !ok || !projected || *predicate.late != computed {
		return
	}
	s.restricted = maps.Clone(s.restricted)
	if s.restricted == nil {
		s.restricted = make(map[plan.Node]*plan.ProjectNode, 1)
	}
	s.restricted[node] = root
}

func columnRange(conjunct expr.Expr) (low, high int) {
	low, high = -1, -1
	plan.WalkExpression(conjunct, func(e expr.Expr) {
		if column, ok := e.(plan.ColumnExpr); ok {
			if low < 0 || column.Slot < low {
				low = column.Slot
			}
			high = max(high, column.Slot)
		}
	})
	return low, high
}

// conjunctSide reports the one join input that the slots low to high read, or 0.
func conjunctSide(n *plan.JoinNode, low, high int) uint8 {
	switch {
	case n.OutputSlots != nil || low < 0 || high >= n.LeftWidth+n.RightWidth:
		return 0
	case high < n.LeftWidth:
		return 1
	case low >= n.LeftWidth:
		return 2
	}
	return 0
}

// reduceJoins records the outer joins that a strict conjunct turns into inner
// joins: a null-extended row cannot satisfy it.
func (s *State) reduceJoins(node plan.Node, predicate expr.Expr) {
	if logical, ok := predicate.(plan.LogicalExpr); ok && logical.Op == parser.LogicalAnd {
		s.reduceJoins(node, logical.Left)
		s.reduceJoins(node, logical.Right)
		return
	}
	frame := max(s.Frame, 1)
	strict, low, high := false, -1, -1
	for offset := 0; predicate != nil; {
		switch n := node.(type) {
		case *plan.FilterNode:
			node = n.Child
			continue
		case *plan.JoinNode:
			if low < 0 {
				// Most predicates meet no join.
				local, ok := deferrableExpression(predicate, frame, func(plan.SubqueryExpr) bool { return false })
				strict = local && ok && strictProjection(predicate) && predicate.Properties().Volatility != expr.Volatile
				if low, high = columnRange(predicate); low < 0 || !strict {
					return
				}
			}
			side := conjunctSide(n, low-offset, high-offset)
			if side == 0 {
				return
			}
			if side == 2 && n.Kind == parser.JoinLeft || side == 1 && n.Kind == parser.JoinRight {
				s.reduced = maps.Clone(s.reduced)
				if s.reduced == nil {
					s.reduced = make(map[*plan.JoinNode]bool, 1)
				}
				s.reduced[canonicalJoin(n)] = true
			}
			if node = n.Left; side == 2 {
				node, offset = n.Right, offset+n.LeftWidth
			}
			continue
		}
		return
	}
}

func canonicalJoin(n *plan.JoinNode) *plan.JoinNode {
	if n.ScanOwner != nil {
		return n.ScanOwner
	}
	return n
}

// subqueryRoot returns the projection that a FROM leaf expands, its sources and,
// for a frozen view occurrence, its slot layout. barrier is a security barrier.
func subqueryRoot(node plan.Node, source *Source) (project *plan.ProjectNode, inputs *Source, layout []int, barrier bool) {
	switch n := node.(type) {
	case *plan.DerivedNode:
		if n.CTE == nil || n.CTE.Folded() {
			project, _ = n.Query.Root.(*plan.ProjectNode)
		}
		return project, source, nil, false
	case *plan.SourceNode:
		if source == nil || source.Sources != nil && (n.Occurrence < 0 || n.Occurrence >= len(source.Sources)) {
			return nil, nil, nil, false
		}
		leaf := QuerySourceAt(source, n.Occurrence)
		for leaf != nil && leaf.Input != nil {
			if layout != nil {
				return nil, nil, nil, false
			}
			layout, leaf = leaf.Layout, leaf.Input
		}
		if leaf == nil || leaf.Nested.Root == nil || leaf.Nested.Stage != nil {
			return nil, nil, nil, false
		}
		project, _ = leaf.Nested.Root.(*plan.ProjectNode)
		return project, leaf.Nested.Inputs, layout, leaf.Barrier
	}
	return nil, nil, nil, false
}

func anyBarrier(node plan.Node, source *Source) bool {
	switch n := node.(type) {
	case *plan.FilterNode:
		return anyBarrier(n.Child, source)
	case *plan.JoinNode:
		return anyBarrier(n.Left, source) || anyBarrier(n.Right, source)
	}
	project, inputs, _, barrier := subqueryRoot(node, source)
	return project != nil && !project.FrozenValues && needsRestriction(project, inputs, barrier)
}

// needsRestriction reports a whole-row evaluation barrier at or below project.
func needsRestriction(project *plan.ProjectNode, inputs *Source, barrier bool) bool {
	return barrier || !simpleProjection(project) || anyBarrier(project.Child, inputs)
}

// pushRestriction returns a copy of node whose input rows satisfy predicate,
// following PostgreSQL's subquery_is_pushdown_safe and qual_is_pushdown_safe.
func pushRestriction(node plan.Node, predicate *restrictionPredicate) (plan.Node, bool) {
	switch n := node.(type) {
	case *plan.ProjectNode:
		if n.FrozenValues {
			return predicate.filter(node), true
		}
		for _, input := range predicate.inputs {
			if input != nil && volatileExpression(input) {
				return nil, false
			}
		}
		if n.RuleInvocation {
			return nil, false
		}
		child, ok := pushRestriction(n.Child, predicate)
		if !ok {
			return nil, false
		}
		copy := *n
		copy.Child = child
		return predicate.copied(&copy, n), true
	case *plan.SortNode:
		base := n.CacheWidth - len(n.Outputs)
		if !predicate.resolve(func(e expr.Expr) (expr.Expr, bool) {
			cached, ok := e.(plan.CachedOrderExpr)
			if !ok {
				return e, !readsCachedOrder(e)
			}
			if slot := cached.Slot - base; slot >= 0 && slot < len(n.Outputs) {
				return n.Outputs[slot], true
			}
			for _, key := range n.Keys {
				if key.Cache == cached.Slot {
					return key.Expression, true
				}
			}
			return nil, false
		}) {
			return nil, false
		}
		child, ok := pushRestriction(n.Child, predicate)
		copy := *n
		copy.Child = child
		return predicate.copied(&copy, n), ok
	case *plan.EvaluationNode:
		if !predicate.resolve(func(e expr.Expr) (expr.Expr, bool) {
			cached, ok := e.(plan.CachedOrderExpr)
			if !ok {
				return e, !readsCachedOrder(e)
			}
			if slot := cached.Slot - n.Base; slot >= 0 {
				return n.Expressions[slot], !volatileExpression(n.Expressions[slot])
			}
			return e, true
		}) {
			return nil, false
		}
		child, ok := pushRestriction(n.Child, predicate)
		copy := *n
		copy.Child = child
		return predicate.copied(&copy, n), ok
	case *plan.RowLockNode:
		child, ok := pushRestriction(n.Child, predicate)
		copy := *n
		copy.Child = child
		return predicate.copied(&copy, n), ok
	case *plan.DistinctNode:
		if !predicate.resolve(func(e expr.Expr) (expr.Expr, bool) {
			column, ok := e.(plan.ColumnExpr)
			if !ok || column.Slot < 0 || column.Slot >= len(n.Expressions) || volatileExpression(n.Expressions[column.Slot]) {
				return nil, false
			}
			return n.Expressions[column.Slot], true
		}) {
			return nil, false
		}
		child, ok := pushRestriction(n.Child, predicate)
		copy := *n
		copy.Child = child
		return predicate.copied(&copy, n), ok
	case *plan.DistinctOnNode:
		for _, input := range predicate.inputs {
			if input != nil && !containsColumn(n.Expressions, input) {
				return nil, false
			}
		}
		child, ok := pushRestriction(n.Child, predicate)
		copy := *n
		copy.Child = child
		return predicate.copied(&copy, n), ok
	case *plan.WindowNode:
		for _, spec := range n.Specs {
			for _, input := range predicate.inputs {
				if input != nil && !containsColumn(spec.Partition, input) {
					return nil, false
				}
			}
		}
		child, ok := pushRestriction(n.Child, predicate)
		copy := *n
		copy.Child = child
		return predicate.copied(&copy, n), ok
	case *plan.SetProjectNode:
		if !predicate.resolve(func(e expr.Expr) (expr.Expr, bool) {
			if column, ok := e.(plan.ColumnExpr); ok {
				for i, scalar := range n.Scalars {
					if column.Slot == n.BaseWidth+n.MarkerWidth+plan.QuerySetScalarSlot(n.ScalarSlots, i) {
						return scalar, !volatileExpression(scalar)
					}
				}
			}
			return e, belowSlot(e, n.BaseWidth) && plan.QuerySetDepth(e) == 0
		}) {
			return nil, false
		}
		child, ok := pushRestriction(n.Child, predicate)
		copy := *n
		copy.Child = child
		return predicate.copied(&copy, n), ok
	case *plan.SetNode:
		return pushSetRestriction(n, predicate)
	case *plan.AggregateNode:
		return pushGroupRestriction(n, predicate)
	case *plan.FilterNode:
		if _, having := n.Child.(*plan.AggregateNode); having {
			child, ok := pushRestriction(n.Child, predicate)
			copy := *n
			copy.Child = child
			return predicate.copied(&copy, n), ok
		}
		return predicate.filter(node), true
	case *plan.SourceNode, *plan.DerivedNode, *plan.JoinNode, *plan.ValuesNode, *plan.SingletonNode, *plan.FunctionFromNode, *plan.NamedRelationScanNode:
		return predicate.filter(node), true
	}
	return nil, false
}

func pushSetRestriction(n *plan.SetNode, predicate *restrictionPredicate) (plan.Node, bool) {
	if n.Operation == "except" {
		return nil, false
	}
	copy := *n
	for side, arm := range [2]*plan.ProjectNode{n.Left, n.Right} {
		expressions := n.LeftExpressions
		if side == 1 {
			expressions = n.RightExpressions
		}
		local := *predicate
		local.inputs = slices.Clone(predicate.inputs)
		if !local.resolve(func(e expr.Expr) (expr.Expr, bool) {
			column, ok := e.(plan.ColumnExpr)
			if !ok || column.Slot < 0 || column.Slot >= len(expressions) ||
				arm.Schema()[column.Slot].Usage.Type != n.Schema()[column.Slot].Usage.Type ||
				volatileExpression(expressions[column.Slot]) {
				return nil, false
			}
			input := expressions[column.Slot]
			if relabel, ok := input.(plan.CoercionExpr); ok && leakproofCoercion(relabel) && relabel.Child.ResultUsage() == relabel.ResultUsage() {
				input = relabel.Child
			}
			return input, true
		}) {
			return nil, false
		}
		restricted, ok := pushRestriction(arm, &local)
		if !ok {
			return nil, false
		}
		if side == 0 {
			copy.Left = restricted.(*plan.ProjectNode)
		} else {
			copy.Right = restricted.(*plan.ProjectNode)
		}
	}
	return predicate.copied(&copy, n), true
}

// Restrictions on grouping keys run before grouping; others act as HAVING.
func pushGroupRestriction(n *plan.AggregateNode, predicate *restrictionPredicate) (plan.Node, bool) {
	if n.Sets != nil && (len(n.Sets) != 1 || len(n.Sets[0]) != len(n.Keys)) {
		return nil, false
	}
	keys := *predicate
	keys.inputs = slices.Clone(predicate.inputs)
	if len(n.Keys) != 0 && keys.resolve(func(e expr.Expr) (expr.Expr, bool) {
		group, ok := e.(plan.GroupExpr)
		if !ok || group.Slot < 0 || group.Slot >= len(n.Keys) || volatileExpression(n.Keys[group.Slot]) {
			return nil, false
		}
		return n.Keys[group.Slot], true
	}) {
		if child, ok := pushRestriction(n.Child, &keys); ok {
			copy := *n
			copy.Child = child
			return predicate.copied(&copy, n), true
		}
	}
	return predicate.filter(n), true
}

func readsCachedOrder(e expr.Expr) bool {
	found := false
	plan.WalkExpression(e, func(node expr.Expr) {
		_, cached := node.(plan.CachedOrderExpr)
		found = found || cached
	})
	return found
}

func belowSlot(e expr.Expr, width int) bool {
	below := true
	plan.WalkExpression(e, func(node expr.Expr) {
		if column, ok := node.(plan.ColumnExpr); ok && column.Slot >= width {
			below = false
		}
	})
	return below
}

func containsColumn(expressions []expr.Expr, input expr.Expr) bool {
	want, ok := input.(plan.ColumnExpr)
	if !ok {
		return false
	}
	for _, expression := range expressions {
		if column, ok := expression.(plan.ColumnExpr); ok && column.Scope == want.Scope && column.Frame == want.Frame && column.Slot == want.Slot {
			return true
		}
	}
	return false
}

// restrictionPredicate evaluates an outer conjunct over a row of a lower stage.
// Its columns read inputs, the lower expressions of the projected fields, so
// the conjunct's own frame, parameters and authority stay those of the filter.
type restrictionPredicate struct {
	expr.Expr
	outer    *Context
	inputs   []expr.Expr // By the conjunct's column slot; nil when it reads none.
	inner    *Context    // Only during Eval.
	observer *Observation
	late     *bool // Some placed copy evaluates a computed field.
	row      []sqltype.Value
	shared   sqltype.DeferredRow
}

func (p *restrictionPredicate) computed() bool {
	return slices.ContainsFunc(p.inputs, func(input expr.Expr) bool {
		for {
			relabel, ok := input.(plan.CoercionExpr)
			if !ok || !leakproofCoercion(relabel) {
				break
			}
			input = relabel.Child
		}
		switch input.(type) {
		case nil, plan.ColumnExpr, plan.GroupExpr:
			return false
		}
		return true
	})
}

func (p *restrictionPredicate) resolve(next func(expr.Expr) (expr.Expr, bool)) bool {
	for i, input := range p.inputs {
		if input == nil {
			continue
		}
		var ok bool
		if p.inputs[i], ok = next(input); !ok {
			return false
		}
	}
	return true
}

// copied keeps the canonical identity of a restricted node for EXPLAIN ANALYZE.
func (p *restrictionPredicate) copied(copy, canonical plan.Node) plan.Node {
	if p.observer != nil && !p.observer.presentationOnly {
		p.observer.alias(copy, canonical)
	}
	return copy
}

func (p *restrictionPredicate) filter(child plan.Node) plan.Node {
	local := *p
	local.inputs = slices.Clone(p.inputs)
	*p.late = *p.late || p.computed()
	return &plan.FilterNode{QuerySchema: child.Schema(), Child: child, Predicate: &local, NoJoinAssociation: true}
}

func (p *restrictionPredicate) Eval(ctx expr.Context) (sqltype.Value, error) {
	runtime, err := plan.BeginEvaluation(ctx)
	if err != nil {
		return sqltype.Value{}, err
	}
	inner, ok := runtime.(*Context)
	if !ok {
		return p.Expr.Eval(ctx)
	}
	if p.row == nil {
		p.row = make([]sqltype.Value, len(p.inputs))
		p.shared.Resolver = p
	}
	for i, input := range p.inputs {
		if input != nil && !p.row[i].IsDeferred() {
			p.row[i] = sqltype.Deferred(&p.shared, i)
		}
	}
	saved := p.inner
	p.inner = inner
	p.outer.Row = p.row
	p.outer.setContext(inner.Context)
	defer func() { p.inner, p.outer.Row, p.outer.Context = saved, nil, nil }()
	return p.Expr.Eval(p.outer)
}

func (p *restrictionPredicate) ResolveDeferred(ctx context.Context, _ []sqltype.Value, field int) (sqltype.Value, error) {
	return p.inputs[field].Eval(p.inner)
}

func (p *restrictionPredicate) Children() []expr.Expr { return p.inputs }

func (p *restrictionPredicate) Rebuild(_ expr.Info, children []expr.Expr) (expr.Expr, error) {
	rebuilt := *p
	rebuilt.inputs = slices.Clone(children)
	return &rebuilt, nil
}

// leakproofExpression mirrors contain_leaked_vars for the builtin operators: a
// conjunct that can disclose or fail on a value may not precede a security
// barrier. Unknown nodes leak.
func leakproofExpression(e expr.Expr) bool {
	all := func(children ...expr.Expr) bool {
		for _, child := range children {
			if child != nil && !leakproofExpression(child) {
				return false
			}
		}
		return true
	}
	switch n := e.(type) {
	case plan.LiteralExpr, plan.ParameterExpr, plan.ColumnExpr:
		return true
	case plan.SubqueryExpr:
		return n.InitPlan
	case *restrictionPredicate:
		return leakproofExpression(n.Expr) && all(n.inputs...)
	case plan.LogicalExpr:
		return all(n.Left, n.Right)
	case plan.NullTestExpr:
		return all(n.Child)
	case plan.TruthTestExpr:
		return all(n.Child)
	case plan.CollationExpr:
		return all(n.Child)
	case plan.CoercionExpr:
		return leakproofCoercion(n) && all(n.Child)
	case plan.SQLRoutineExpr:
		return n.Procedure != nil && n.Procedure.Display.Leakproof && all(n.Args...)
	case plan.ComparisonExpr:
		return leakproofOperator(n.Operator, n.Left.ResultUsage(), n.Right.ResultUsage()) && all(n.Left, n.Right)
	case plan.DistinctExpr:
		return leakproofOperator("=", n.Left.ResultUsage(), n.Right.ResultUsage()) && all(n.Left, n.Right)
	case plan.ScalarArrayComparisonExpr:
		if n.Array != nil {
			element := n.Array.ResultUsage().Type.Element()
			return element != nil && leakproofOperator(n.Operator, n.Left.ResultUsage(), element.Usage()) && all(n.Left, n.Array)
		}
		for _, item := range n.Items {
			if !leakproofOperator(n.Operator, n.Left.ResultUsage(), item.ResultUsage()) {
				return false
			}
		}
		return all(n.Left) && all(n.Items...)
	}
	return false
}

func leakproofOperator(name string, left, right sqltype.Usage) bool {
	declaration := routine.OperatorRoutine(name, operatorType(left), operatorType(right))
	return declaration != nil && routine.Leakproof(declaration.Identity.ID)
}

// operatorType maps a usage to the operand type its operators are declared on.
func operatorType(usage sqltype.Usage) ids.OID {
	id := usage.Type.BaseType().ID()
	if id == sqltype.VarChar {
		id = sqltype.Text
	}
	return ids.OID(id)
}

// Relabels evaluate nothing; the widening integer casts are leakproof.
func leakproofCoercion(n plan.CoercionExpr) bool {
	if n.UnknownInputCast != nil || n.Plan.ChecksDomain() {
		return false
	}
	from, to := n.Child.ResultUsage(), n.ResultUsage()
	if operatorType(from) == operatorType(to) && to.Typmod == from.Typmod {
		return true
	}
	rank := func(usage sqltype.Usage) int {
		return slices.Index([]sqltype.ID{sqltype.Int2, sqltype.Int4, sqltype.Int8}, usage.Type.BaseType().ID())
	}
	return rank(from) >= 0 && rank(to) > rank(from)
}
