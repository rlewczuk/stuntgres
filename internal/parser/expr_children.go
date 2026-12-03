package parser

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
