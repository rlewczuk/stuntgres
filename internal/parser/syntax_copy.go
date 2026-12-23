package parser

import "slices"

// CopyStatement returns a copy of a stored definition that binding may write
// to. Every SELECT, data-modifying statement, INSERT source and view or CREATE
// query wrapper is a new node, and so is every node on the path to one; a node
// that the original holds twice is held twice by the copy. All other nodes are
// shared with the original, so they must not be written. Statements of other
// kinds are returned as they are.
func CopyStatement(statement Statement) Statement {
	return newSyntaxCopier().copyStatement(statement)
}

// CopyExpr is CopyStatement for the queries of a scalar definition.
func CopyExpr(e Expr) Expr {
	return newSyntaxCopier().value(e)
}

// syntaxCopier holds the SELECT copies of one tree.
type syntaxCopier struct{ selects map[*Select]*Select }

func newSyntaxCopier() syntaxCopier {
	return syntaxCopier{selects: make(map[*Select]*Select)}
}

func (c syntaxCopier) copyStatement(statement Statement) Statement {
	switch s := statement.(type) {
	case *Select:
		return c.query(s)
	case *Insert:
		return c.insert(s)
	case *Update:
		return c.update(s)
	case *Delete:
		next := *s
		next.With = c.with(s.With)
		next.Using, _ = c.from(s.Using)
		next.Where = c.value(s.Where)
		next.Returning = c.returning(s.Returning)
		return &next
	case *Merge:
		return c.merge(s)
	case *CreateView:
		next := *s
		next.Query = c.query(s.Query)
		return &next
	case *CreateQueryTable:
		next := *s
		next.Query = c.query(s.Query)
		return &next
	}
	return statement
}

// expr replaces the queries under e; only the ancestors of a query change.
func (c syntaxCopier) expr(e Expr) (Expr, bool) {
	switch n := e.(type) {
	case SubqueryExpr:
		n.Query = c.query(n.Query)
		n.Left = c.value(n.Left)
		return n, true
	case SQLJSONExpr:
		if n.Query != nil {
			n.Query = c.query(n.Query)
			n.Args = c.list(n.Args)
			return n, true
		}
	}
	return MapExprChildren(e, c.expr)
}

func (c syntaxCopier) value(e Expr) Expr {
	if e == nil {
		return nil
	}
	next, _ := c.expr(e)
	return next
}

func (c syntaxCopier) list(items []Expr) []Expr {
	next, _ := MapExprs(items, c.expr)
	return next
}

func (c syntaxCopier) call(call FunctionExpr) (FunctionExpr, bool) {
	next, changed := c.expr(call)
	return next.(FunctionExpr), changed
}

func (c syntaxCopier) query(s *Select) *Select {
	if s == nil {
		return nil
	}
	if prior := c.selects[s]; prior != nil {
		return prior
	}
	next := *s
	c.selects[s] = &next
	next.With = c.with(s.With)
	next.From, _ = c.from(s.From)
	next.Values, _ = c.values(s.Values)
	next.Targets = c.list(s.Targets)
	next.Where, next.Having = c.value(s.Where), c.value(s.Having)
	if s.GroupBy != nil {
		if items, changed := c.groups(s.GroupBy.Items); changed {
			group := *s.GroupBy
			group.Items = items
			next.GroupBy = &group
		}
	}
	next.Windows, _ = mapSlice(s.Windows, func(definition WindowDefinition) (WindowDefinition, bool) {
		spec, changed := MapWindowSpec(&definition.Spec, c.expr)
		if changed {
			definition.Spec = *spec
		}
		return definition, changed
	})
	next.Order, _ = c.order(s.Order)
	next.Bounds, _ = c.bounds(s.Bounds)
	if s.Distinct != nil {
		if on, changed := MapExprs(s.Distinct.On, c.expr); changed {
			distinct := *s.Distinct
			distinct.On = on
			next.Distinct = &distinct
		}
	}
	if s.Set != nil {
		set := *s.Set
		set.Left, set.Right = c.query(set.Left), c.query(set.Right)
		next.Set = &set
	}
	return &next
}

// with always copies the list: its items hold statements.
func (c syntaxCopier) with(definitions []CommonTableExpression) []CommonTableExpression {
	next := slices.Clone(definitions)
	for i := range next {
		next[i].Query = c.copyStatement(next[i].Query)
		if cycle := next[i].Cycle; cycle != nil {
			value, fallback := c.value(cycle.Value), c.value(cycle.Default)
			copied := *cycle
			copied.Value, copied.Default = value, fallback
			next[i].Cycle = &copied
		}
	}
	return next
}

func (c syntaxCopier) from(item FromItem) (FromItem, bool) {
	switch n := item.(type) {
	case *TableReference:
		if n.Sample != nil {
			arguments, changed := MapExprs(n.Sample.Arguments, c.expr)
			seed, seeded := mapExpr(n.Sample.Repeatable, c.expr)
			if changed || seeded {
				next, sample := *n, *n.Sample
				sample.Arguments, sample.Repeatable = arguments, seed
				next.Sample = &sample
				return &next, true
			}
		}
	case *DerivedQuery:
		next := *n
		next.Query = c.query(n.Query)
		return &next, true
	case *ValuesQuery:
		if next, changed := c.values(n); changed {
			return next, true
		}
	case *FunctionFrom:
		if calls, changed := mapSlice(n.Calls, c.call); changed {
			next := *n
			next.Calls = calls
			return &next, true
		}
	case *FunctionTable:
		if calls, changed := mapSlice(n.Calls, c.call); changed {
			next := *n
			next.Calls = calls
			return &next, true
		}
	case *XMLTable:
		if children, changed := MapExprs(n.Expressions(), c.expr); changed {
			return n.WithExpressions(children), true
		}
	case *JSONTable:
		if children, changed := MapExprs(n.Expressions(), c.expr); changed {
			return n.WithExpressions(children), true
		}
	case *JoinReference:
		left, lc := c.from(n.Left)
		right, rc := c.from(n.Right)
		on, oc := mapExpr(n.On, c.expr)
		if lc || rc || oc {
			next := *n
			next.Left, next.Right, next.On = left, right, on
			return &next, true
		}
	case *AliasReference:
		if input, changed := c.from(n.Input); changed {
			next := *n
			next.Input = input
			return &next, true
		}
	}
	return item, false
}

func (c syntaxCopier) values(v *ValuesQuery) (*ValuesQuery, bool) {
	if v == nil {
		return nil, false
	}
	rows, rc := c.rows(v.Rows)
	order, oc := c.order(v.Order)
	bounds, bc := c.bounds(v.Bounds)
	if !rc && !oc && !bc {
		return v, false
	}
	next := *v
	next.Rows, next.Order, next.Bounds = rows, order, bounds
	return &next, true
}

func (c syntaxCopier) rows(rows [][]Expr) ([][]Expr, bool) {
	return mapSlice(rows, func(row []Expr) ([]Expr, bool) { return MapExprs(row, c.expr) })
}

func (c syntaxCopier) order(o *Order) (*Order, bool) {
	if o == nil {
		return nil, false
	}
	keys, changed := MapOrderKeys(o.Keys, c.expr)
	if !changed {
		return o, false
	}
	next := *o
	next.Keys = keys
	return &next, true
}

func (c syntaxCopier) bounds(b *QueryBounds) (*QueryBounds, bool) {
	if b == nil {
		return nil, false
	}
	offset, count := c.value(b.Offset), c.value(b.Count)
	next := *b
	next.Offset, next.Count = offset, count
	return &next, true
}

func (c syntaxCopier) groups(items []GroupItem) ([]GroupItem, bool) {
	return mapSlice(items, func(item GroupItem) (GroupItem, bool) {
		expression, changed := mapExpr(item.Expr, c.expr)
		nested, inner := c.groups(item.Items)
		item.Expr, item.Items = expression, nested
		return item, changed || inner
	})
}

func (c syntaxCopier) returning(r *Returning) *Returning {
	if r == nil {
		return nil
	}
	targets, changed := MapExprs(r.Targets, c.expr)
	if !changed {
		return r
	}
	next := *r
	next.Targets = targets
	return &next
}

// steps copies the subscripts of one assignment or INSERT target path.
func (c syntaxCopier) steps(steps []TargetStep) ([]TargetStep, bool) {
	return mapSlice(steps, func(step TargetStep) (TargetStep, bool) {
		if step.Subscript == nil {
			return step, false
		}
		lower, lc := mapExpr(step.Subscript.Lower, c.expr)
		upper, uc := mapExpr(step.Subscript.Upper, c.expr)
		if !lc && !uc {
			return step, false
		}
		subscript := *step.Subscript
		subscript.Lower, subscript.Upper = lower, upper
		step.Subscript = &subscript
		return step, true
	})
}

func (c syntaxCopier) targets(targets []InsertTarget) ([]InsertTarget, bool) {
	return mapSlice(targets, func(target InsertTarget) (InsertTarget, bool) {
		steps, changed := c.steps(target.Steps)
		target.Steps = steps
		return target, changed
	})
}

func (c syntaxCopier) assignments(assignments []UpdateAssignment) []UpdateAssignment {
	next, _ := mapSlice(assignments, func(assignment UpdateAssignment) (UpdateAssignment, bool) {
		steps, sc := c.steps(assignment.Steps)
		targets, tc := c.targets(assignment.Targets)
		value, vc := mapExpr(assignment.Value, c.expr)
		assignment.Steps, assignment.Targets, assignment.Value = steps, targets, value
		return assignment, sc || tc || vc
	})
	return next
}

func (c syntaxCopier) insert(s *Insert) *Insert {
	next := *s
	next.With = c.with(s.With)
	next.Targets, _ = c.targets(s.Targets)
	next.Rows, _ = c.rows(s.Rows)
	if s.Source != nil {
		source := *s.Source
		source.Select = c.query(source.Select)
		source.Values, _ = c.values(source.Values)
		next.Source = &source
	}
	if s.Conflict != nil {
		conflict := *s.Conflict
		conflict.Keys, _ = mapSlice(conflict.Keys, func(key IndexKey) (IndexKey, bool) {
			expression, changed := mapExpr(key.Expression, c.expr)
			key.Expression = expression
			return key, changed
		})
		conflict.Predicate = c.value(conflict.Predicate)
		conflict.Assignments = c.assignments(conflict.Assignments)
		conflict.Where = c.value(conflict.Where)
		next.Conflict = &conflict
	}
	next.Returning = c.returning(s.Returning)
	return &next
}

func (c syntaxCopier) update(s *Update) *Update {
	next := *s
	next.With = c.with(s.With)
	next.From, _ = c.from(s.From)
	next.Assignments = c.assignments(s.Assignments)
	next.Where = c.value(s.Where)
	next.Returning = c.returning(s.Returning)
	return &next
}

func (c syntaxCopier) merge(s *Merge) *Merge {
	next := *s
	next.With = c.with(s.With)
	next.Source, _ = c.from(s.Source)
	next.On = c.value(s.On)
	next.Arms, _ = mapSlice(s.Arms, func(arm MergeArm) (MergeArm, bool) {
		arm.Condition = c.value(arm.Condition)
		arm.Assignments = c.assignments(arm.Assignments)
		arm.Targets, _ = c.targets(arm.Targets)
		arm.Values = c.list(arm.Values)
		return arm, true
	})
	next.Returning = c.returning(s.Returning)
	return &next
}
