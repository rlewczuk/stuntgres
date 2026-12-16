package parser

func (w *querySourceWalker) expressions(items []Expr) error {
	for _, item := range items {
		if err := w.expression(item); err != nil {
			return err
		}
	}
	return nil
}

func (w *querySourceWalker) sample(sample *TableSample) error {
	if sample == nil {
		return nil
	}
	if err := w.expressions(sample.Arguments); err != nil {
		return err
	}
	return w.expression(sample.Repeatable)
}

func (w *querySourceWalker) bounds(b *QueryBounds) error {
	if b == nil {
		return nil
	}
	if err := w.expression(b.Offset); err != nil {
		return err
	}
	return w.expression(b.Count)
}

func (w *querySourceWalker) orderKeys(keys []OrderKey) error {
	for _, key := range keys {
		if err := w.expression(key.Expr); err != nil {
			return err
		}
	}
	return nil
}

func (w *querySourceWalker) order(o *Order) error {
	if o == nil {
		return nil
	}
	return w.orderKeys(o.Keys)
}

func (w *querySourceWalker) values(v *ValuesQuery) error {
	for _, row := range v.Rows {
		if err := w.expressions(row); err != nil {
			return err
		}
	}
	if err := w.order(v.Order); err != nil {
		return err
	}
	return w.bounds(v.Bounds)
}

func (w *querySourceWalker) window(spec *WindowSpec) error {
	if spec == nil {
		return nil
	}
	if err := w.expressions(spec.Partition); err != nil {
		return err
	}
	if err := w.orderKeys(spec.Order); err != nil {
		return err
	}
	for _, offset := range spec.Offsets() {
		if err := w.expression(offset); err != nil {
			return err
		}
	}
	return nil
}

func (w *querySourceWalker) expression(raw Expr) error {
	if raw != nil && w.inspect != nil {
		if err := w.inspect(raw); err != nil {
			return err
		}
	}
	switch e := raw.(type) {
	case SubqueryExpr:
		if w.recursiveLegality {
			old := w.context
			w.context = "subquery"
			err := w.walk(e.Query)
			w.context = old
			if err != nil {
				return err
			}
			return w.expression(e.Left)
		}
		if err := w.expression(e.Left); err != nil {
			return err
		}
		old := w.context
		if w.context == "" {
			w.context = "subquery"
		}
		defer func() { w.context = old }()
		return w.walk(e.Query)
	case SQLJSONExpr:
		if err := w.expressions(e.Args); err != nil {
			return err
		}
		if e.Query != nil {
			return w.expression(SubqueryExpr{Query: e.Query, Pos: e.Pos})
		}
		return nil
	}
	return VisitExprChildren(raw, w.expression)
}

func (w *querySourceWalker) from(item FromItem, s *Select) error {
	switch n := item.(type) {
	case *XMLTable:
		for _, child := range n.Expressions() {
			if err := w.expression(child); err != nil {
				return err
			}
		}
	case *JSONTable:
		for _, child := range n.Expressions() {
			if err := w.expression(child); err != nil {
				return err
			}
		}
	case *FunctionTable:
		for _, call := range n.Calls {
			if err := w.expression(call); err != nil {
				return err
			}
		}
	case *TableReference:
		return w.table(n, s)
	case *DerivedQuery:
		return w.walk(n.Query)
	case *ValuesQuery:
		return w.values(n)
	case *FunctionFrom:
		for _, call := range n.Calls {
			if err := w.expression(call); err != nil {
				return err
			}
		}
	case *AliasReference:
		return w.from(n.Input, s)
	case *JoinReference:
		old := w.context
		if w.context == "" && (n.Kind == JoinRight || n.Kind == JoinFull) {
			w.context = "outer join"
		}
		if err := w.from(n.Left, s); err != nil {
			w.context = old
			return err
		}
		w.context = old
		if w.context == "" && (n.Kind == JoinLeft || n.Kind == JoinFull) {
			w.context = "outer join"
		}
		if err := w.from(n.Right, s); err != nil {
			w.context = old
			return err
		}
		w.context = old
		return w.expression(n.On)
	}
	return nil
}

func (w *querySourceWalker) table(n *TableReference, s *Select) error {
	if len(n.Name.Parts) == 1 {
		name := n.Name.Parts[0].Text
		for i := len(w.visible) - 1; i >= 0; i-- {
			if w.visible[i].Name.Text == name {
				if w.classify != nil {
					w.classify(n, true, "")
				}
				if w.resolveCTE != nil {
					if err := w.resolveCTE(n, w.visible[i], w.context); err != nil {
						return err
					}
				}
				return w.sample(n.Sample)
			}
		}
		pendingName := ""
		for i := len(w.pending) - 1; i >= 0; i-- {
			if w.pending[i] == name {
				pendingName = name
				break
			}
		}
		if w.classify != nil {
			w.classify(n, false, pendingName)
		}
	} else if w.classify != nil {
		w.classify(n, false, "")
	}
	if w.visitTable != nil {
		if err := w.visitTable(n, s); err != nil {
			return err
		}
	}
	return w.sample(n.Sample)
}

func (w *querySourceWalker) queryBody(s *Select) error {
	if w.visitQuery != nil {
		if err := w.visitQuery(s); err != nil {
			return err
		}
	}
	if s.Set != nil {
		old := w.context
		if w.context == "" && (s.Set.Operator == "intersect" && s.Set.All || s.Set.Operator == "except" && s.Set.All) {
			w.context = s.Set.Operator
		}
		if err := w.walk(s.Set.Left); err != nil {
			w.context = old
			return err
		}
		w.context = old
		if w.context == "" && (s.Set.Operator == "intersect" && s.Set.All || s.Set.Operator == "except") {
			w.context = s.Set.Operator
		}
		if err := w.walk(s.Set.Right); err != nil {
			w.context = old
			return err
		}
		w.context = old
		if err := w.order(s.Order); err != nil {
			return err
		}
		return w.bounds(s.Bounds)
	}
	if s.Values != nil {
		return w.values(s.Values)
	}
	if err := w.from(s.From, s); err != nil {
		return err
	}
	if err := w.expressions(s.Targets); err != nil {
		return err
	}
	if err := w.expression(s.Where); err != nil {
		return err
	}
	if err := s.GroupBy.VisitExpressions(w.expression); err != nil {
		return err
	}
	if err := w.expression(s.Having); err != nil {
		return err
	}
	if s.Distinct != nil {
		if err := w.expressions(s.Distinct.On); err != nil {
			return err
		}
	}
	for _, definition := range s.Windows {
		if err := w.window(&definition.Spec); err != nil {
			return err
		}
	}
	if err := w.order(s.Order); err != nil {
		return err
	}
	return w.bounds(s.Bounds)
}

func (w *querySourceWalker) returning(r *Returning) error {
	if r == nil {
		return nil
	}
	return w.expressions(r.Targets)
}
