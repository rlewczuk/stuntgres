package parser

import "slices"

// VisitExprChildren calls visit for each non-nil scalar child of e in stored AST order and stops at
// the first error. This order may differ from SQL text order for normalized syntax. Query bodies
// (SubqueryExpr.Query, SQLJSONExpr.Query) are separate frames; leaves have no children.
func VisitExprChildren(e Expr, visit func(Expr) error) error {
	one := func(child Expr) error {
		if child == nil {
			return nil
		}
		return visit(child)
	}
	list := func(children []Expr) error {
		for _, child := range children {
			if err := one(child); err != nil {
				return err
			}
		}
		return nil
	}
	keys := func(order []OrderKey) error {
		for _, key := range order {
			if err := one(key.Expr); err != nil {
				return err
			}
		}
		return nil
	}
	call := func(args []Expr, order []OrderKey, filter Expr, window *WindowSpec) error {
		if err := list(args); err != nil {
			return err
		}
		if err := keys(order); err != nil {
			return err
		}
		if err := one(filter); err != nil {
			return err
		}
		if window == nil {
			return nil
		}
		if err := list(window.Partition); err != nil {
			return err
		}
		if err := keys(window.Order); err != nil {
			return err
		}
		offsets := window.Offsets()
		return list(offsets[:])
	}
	switch n := e.(type) {
	case XMLConstructExpr:
		return list(n.Children())
	case SQLJSONQueryExpr:
		return list(n.Children())
	case XMLDocumentPredicateExpr:
		return one(n.Child)
	case XMLParseExpr:
		return one(n.Child)
	case XMLSerializeExpr:
		return one(n.Child)
	case JSONPredicateExpr:
		return one(n.Child)
	case CastExpr:
		return one(n.Child)
	case RegclassExpr:
		return one(n.Child)
	case CollateExpr:
		return one(n.Child)
	case FieldExpr:
		return one(n.Base)
	case SubqueryExpr:
		return one(n.Left)
	case GroupingExpr:
		return list(n.Args)
	case ConditionalExpr:
		return list(n.Args)
	case CallExpr:
		return list(n.Args)
	case OperatorExpr:
		return list(n.Args)
	case SQLJSONExpr:
		return list(n.Args)
	case ArrayExpr:
		return list(n.Elements)
	case RowExpr:
		return list(n.Fields)
	case InListExpr:
		if err := one(n.Left); err != nil {
			return err
		}
		return list(n.Items)
	case ArrayComparisonExpr:
		return list([]Expr{n.Left, n.Right})
	case LogicalExpr:
		return list([]Expr{n.Left, n.Right})
	case PredicateExpr:
		return list([]Expr{n.Left, n.Right})
	case TimeZoneExpr:
		if n.Local {
			return one(n.Value)
		}
		return list([]Expr{n.Value, n.Zone})
	case CaseExpr:
		if err := one(n.Test); err != nil {
			return err
		}
		for _, arm := range n.Arms {
			if err := list([]Expr{arm.Condition, arm.Result}); err != nil {
				return err
			}
		}
		return one(n.Else)
	case SubscriptExpr:
		if err := one(n.Base); err != nil {
			return err
		}
		for _, s := range n.Subscripts {
			if err := list([]Expr{s.Lower, s.Upper}); err != nil {
				return err
			}
		}
		return nil
	case AggregateExpr:
		return call(n.Args, n.Order, n.Filter, n.Window)
	case FunctionExpr:
		return call(n.Args, n.Order, n.Filter, n.Window)
	}
	return nil
}

// MapExprChildren returns e with every non-nil scalar child replaced by what
// replace returns for it, and reports whether any child changed. Only a node
// with a changed child is rebuilt; e is never written. As with
// VisitExprChildren, query bodies are separate frames.
func MapExprChildren(e Expr, replace func(Expr) (Expr, bool)) (Expr, bool) {
	changed := false
	child := func(raw Expr) Expr {
		if raw == nil {
			return nil
		}
		next, did := replace(raw)
		changed = changed || did
		return next
	}
	args := func(raw []Expr) []Expr {
		next, did := MapExprs(raw, replace)
		changed = changed || did
		return next
	}
	order := func(raw []OrderKey) []OrderKey {
		next, did := MapOrderKeys(raw, replace)
		changed = changed || did
		return next
	}
	window := func(raw *WindowSpec) *WindowSpec {
		next, did := MapWindowSpec(raw, replace)
		changed = changed || did
		return next
	}
	switch r := e.(type) {
	case XMLConstructExpr:
		r.Args = args(r.Args)
		r.Version = child(r.Version)
		named := slices.Clone(r.Named)
		for i := range named {
			named[i].Expr = child(named[i].Expr)
			if named[i].Name != nil {
				name := *named[i].Name
				named[i].Name = &name
			}
		}
		if changed {
			r.Named = named
			return r, true
		}
	case XMLDocumentPredicateExpr:
		r.Child = child(r.Child)
		if changed {
			return r, true
		}
	case XMLParseExpr:
		r.Child = child(r.Child)
		if changed {
			return r, true
		}
	case XMLSerializeExpr:
		r.Child = child(r.Child)
		if changed {
			return r, true
		}
	case InListExpr:
		r.Left, r.Items = child(r.Left), args(r.Items)
		if changed {
			return r, true
		}
	case ArrayComparisonExpr:
		r.Left, r.Right = child(r.Left), child(r.Right)
		if changed {
			return r, true
		}
	case OperatorExpr:
		r.Args = args(r.Args)
		if changed {
			return r, true
		}
	case LogicalExpr:
		r.Left, r.Right = child(r.Left), child(r.Right)
		if changed {
			return r, true
		}
	case PredicateExpr:
		r.Left, r.Right = child(r.Left), child(r.Right)
		if changed {
			return r, true
		}
	case SubqueryExpr:
		r.Left = child(r.Left)
		if changed {
			return r, true
		}
	case ArrayExpr:
		r.Elements = args(r.Elements)
		if changed {
			return r, true
		}
	case SubscriptExpr:
		r.Base = child(r.Base)
		subscripts, did := mapSlice(r.Subscripts, func(sub ArraySubscript) (ArraySubscript, bool) {
			lower, lc := mapExpr(sub.Lower, replace)
			upper, uc := mapExpr(sub.Upper, replace)
			sub.Lower, sub.Upper = lower, upper
			return sub, lc || uc
		})
		if did {
			r.Subscripts, changed = subscripts, true
		}
		if changed {
			return r, true
		}
	case CastExpr:
		r.Child = child(r.Child)
		if changed {
			return r, true
		}
	case CollateExpr:
		r.Child = child(r.Child)
		if changed {
			return r, true
		}
	case RegclassExpr:
		r.Child = child(r.Child)
		if changed {
			return r, true
		}
	case TimeZoneExpr:
		r.Value, r.Zone = child(r.Value), child(r.Zone)
		if changed {
			return r, true
		}
	case FieldExpr:
		r.Base = child(r.Base)
		if changed {
			return r, true
		}
	case RowExpr:
		r.Fields = args(r.Fields)
		if changed {
			return r, true
		}
	case GroupingExpr:
		r.Args = args(r.Args)
		if changed {
			return r, true
		}
	case ConditionalExpr:
		r.Args = args(r.Args)
		if changed {
			return r, true
		}
	case CaseExpr:
		r.Test, r.Else = child(r.Test), child(r.Else)
		arms, did := mapSlice(r.Arms, func(arm CaseArm) (CaseArm, bool) {
			condition, cc := mapExpr(arm.Condition, replace)
			result, rc := mapExpr(arm.Result, replace)
			arm.Condition, arm.Result = condition, result
			return arm, cc || rc
		})
		if did {
			r.Arms, changed = arms, true
		}
		if changed {
			return r, true
		}
	case SQLJSONQueryExpr:
		children := args(r.Children())
		if changed {
			return r.WithChildren(children), true
		}
	case SQLJSONExpr:
		r.Args = args(r.Args)
		if changed {
			return r, true
		}
	case JSONPredicateExpr:
		r.Child = child(r.Child)
		if changed {
			return r, true
		}
	case FunctionExpr:
		r.Args, r.Order, r.Filter, r.Window = args(r.Args), order(r.Order), child(r.Filter), window(r.Window)
		if changed {
			return r, true
		}
	case AggregateExpr:
		r.Args, r.Order, r.Filter, r.Window = args(r.Args), order(r.Order), child(r.Filter), window(r.Window)
		if changed {
			return r, true
		}
	case CallExpr:
		r.Args = args(r.Args)
		if changed {
			return r, true
		}
	}
	return e, false
}

// mapExpr applies replace to a possibly absent expression.
func mapExpr(e Expr, replace func(Expr) (Expr, bool)) (Expr, bool) {
	if e == nil {
		return nil, false
	}
	return replace(e)
}

// MapExprs is MapExprChildren for a list of expressions.
func MapExprs(items []Expr, replace func(Expr) (Expr, bool)) ([]Expr, bool) {
	return mapSlice(items, func(item Expr) (Expr, bool) { return mapExpr(item, replace) })
}

// MapOrderKeys is MapExprChildren for ORDER BY keys.
func MapOrderKeys(keys []OrderKey, replace func(Expr) (Expr, bool)) ([]OrderKey, bool) {
	return mapSlice(keys, func(key OrderKey) (OrderKey, bool) {
		next, changed := mapExpr(key.Expr, replace)
		key.Expr = next
		return key, changed
	})
}

// MapWindowSpec is MapExprChildren for a window specification.
func MapWindowSpec(spec *WindowSpec, replace func(Expr) (Expr, bool)) (*WindowSpec, bool) {
	if spec == nil {
		return nil, false
	}
	next := *spec
	partition, changed := MapExprs(spec.Partition, replace)
	order, ordered := MapOrderKeys(spec.Order, replace)
	next.Partition, next.Order = partition, order
	changed = changed || ordered
	if spec.Frame != nil {
		start, sc := mapExpr(spec.Frame.Start.Offset, replace)
		end, ec := mapExpr(spec.Frame.End.Offset, replace)
		if sc || ec {
			frame := *spec.Frame
			frame.Start.Offset, frame.End.Offset = start, end
			next.Frame = &frame
			changed = true
		}
	}
	if changed {
		return &next, true
	}
	return spec, false
}

// mapSlice returns items with every element replaced by what replace returns
// for it, copying the slice only when an element changed.
func mapSlice[T any](items []T, replace func(T) (T, bool)) ([]T, bool) {
	var result []T
	for i, item := range items {
		if next, changed := replace(item); changed {
			if result == nil {
				result = slices.Clone(items)
			}
			result[i] = next
		}
	}
	if result != nil {
		return result, true
	}
	return items, false
}
