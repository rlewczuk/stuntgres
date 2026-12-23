package analyze

import (
	"slices"

	"stuntgres/internal/parser"
)

// A postfix cast reports its child's SourcePosition for expression diagnostics,
// but its own token identifies the syntax occurrence. Lowering the child must
// not erase an enclosing cast; deliberate cast lowering owns that token instead.
func (b *Binder) storedExpressionSyntaxKey(raw parser.Expr) storedExpressionSyntaxKey {
	if cast, ok := raw.(parser.CastExpr); ok {
		switch cast.Syntax {
		case parser.PostfixCast:
			return storedExpressionSyntaxKey{Frame: b.Query.FrameID(), Position: cast.Pos}
		case parser.FunctionCast:
			// Legacy typename-call syntax can resolve to a genuine user
			// function. It owns the same written call/input as FunctionExpr.
			return storedExpressionSyntaxKey{Frame: b.Query.FrameID(), Position: cast.Pos, Input: cast.Child.SourcePosition()}
		}
	}
	var args []parser.Expr
	switch call := raw.(type) {
	case parser.FunctionExpr:
		args = call.Args
	case parser.AggregateExpr:
		args = call.Args
	}
	if len(args) != 0 {
		return storedExpressionSyntaxKey{Frame: b.Query.FrameID(), Position: raw.SourcePosition(), Input: args[0].SourcePosition()}
	}
	return storedExpressionSyntaxKey{Frame: b.Query.FrameID(), Position: raw.SourcePosition()}
}

// Stored syntax follows analyzed lowering, including independently typed IN
// operands and erased quantified constructor casts. Only changed ancestors are
// copied; child queries normalize in their own lexical binding frame.
func (b *Binder) NormalizeStoredExpression(raw parser.Expr) parser.Expr {
	if len(b.Stored.Syntax) == 0 && len(b.Stored.Coercions) == 0 {
		return raw
	}
	next, _ := b.NormalizeInListExpression(raw)
	return next
}

func (b *Binder) NormalizeInListExpression(raw parser.Expr) (parser.Expr, bool) {
	if raw != nil {
		key := b.storedExpressionSyntaxKey(raw)
		generatedCoercion := false
		if call, ok := raw.(parser.FunctionExpr); ok {
			if source, exists := b.Stored.CoercionSources[key]; exists {
				wrapper := b.Stored.Coercions[source]
				generatedCoercion = call.Pos == wrapper.Pos && slices.Equal(call.Name.Parts, wrapper.Name.Parts)
				if generatedCoercion && !b.wrappingSyntax[source] {
					if b.wrappingSyntax == nil {
						b.wrappingSyntax = make(map[storedExpressionSyntaxKey]bool)
					}
					b.wrappingSyntax[source] = true
					defer delete(b.wrappingSyntax, source)
				}
			}
		}
		if wrapper, exists := b.Stored.Coercions[key]; exists && !b.wrappingSyntax[key] {
			if b.wrappingSyntax == nil {
				b.wrappingSyntax = make(map[storedExpressionSyntaxKey]bool)
			}
			b.wrappingSyntax[key] = true
			defer delete(b.wrappingSyntax, key)
			next, _ := b.NormalizeInListExpression(wrapper)
			return next, true
		}
		switch raw.(type) {
		case parser.InListExpr, parser.CastExpr, parser.AggregateExpr, parser.FunctionExpr, parser.ColumnExpr:
			lowered, exists := b.Stored.Syntax[key]
			// A generated call and a written call can share token/input keys.
			// Lower the written input, not the surrounding coercion, with its
			// ordinary selected-call annotation.
			if generatedCoercion {
				call, ok := lowered.(parser.FunctionExpr)
				exists = exists && ok && slices.Equal(call.Name.Parts, raw.(parser.FunctionExpr).Name.Parts)
			}
			if exists && !b.normalizingSyntax[key] {
				if b.normalizingSyntax == nil {
					b.normalizingSyntax = make(map[storedExpressionSyntaxKey]bool)
				}
				b.normalizingSyntax[key] = true
				defer delete(b.normalizingSyntax, key)
				next, _ := b.NormalizeInListExpression(lowered)
				return next, true
			}
		}
	}
	return parser.MapExprChildren(raw, b.NormalizeInListExpression)
}

func (b *Binder) NormalizeStoredQuerySyntax(s *parser.Select) {
	if len(b.Stored.Syntax) == 0 && len(b.Stored.Coercions) == 0 {
		return
	}
	s.Targets, _ = parser.MapExprs(s.Targets, b.NormalizeInListExpression)
	s.Where, s.Having = b.NormalizeStoredExpression(s.Where), b.NormalizeStoredExpression(s.Having)
	s.From = b.normalizeInListFrom(s.From)
	if s.Order != nil {
		if keys, changed := parser.MapOrderKeys(s.Order.Keys, b.NormalizeInListExpression); changed {
			order := *s.Order
			order.Keys = keys
			s.Order = &order
		}
	}
	if s.Distinct != nil {
		if on, changed := parser.MapExprs(s.Distinct.On, b.NormalizeInListExpression); changed {
			distinct := *s.Distinct
			distinct.On = on
			s.Distinct = &distinct
		}
	}
	if s.GroupBy != nil {
		if items, changed := b.normalizeInListGroups(s.GroupBy.Items); changed {
			group := *s.GroupBy
			group.Items = items
			s.GroupBy = &group
		}
	}
	var windows []parser.WindowDefinition
	for i, definition := range s.Windows {
		if spec, changed := parser.MapWindowSpec(&definition.Spec, b.NormalizeInListExpression); changed {
			if windows == nil {
				windows = append([]parser.WindowDefinition(nil), s.Windows...)
			}
			definition.Spec = *spec
			windows[i] = definition
		}
	}
	if windows != nil {
		s.Windows = windows
	}
	s.Bounds = b.normalizeInListBounds(s.Bounds)
	if s.Values != nil {
		s.Values = b.normalizeInListValues(s.Values)
	}
}

func (b *Binder) normalizeInListGroups(raw []parser.GroupItem) ([]parser.GroupItem, bool) {
	var result []parser.GroupItem
	for i, item := range raw {
		expr, ec := b.NormalizeInListExpression(item.Expr)
		items, ic := b.normalizeInListGroups(item.Items)
		if ec || ic {
			if result == nil {
				result = append([]parser.GroupItem(nil), raw...)
			}
			item.Expr, item.Items = expr, items
			result[i] = item
		}
	}
	if result != nil {
		return result, true
	}
	return raw, false
}

func (b *Binder) normalizeInListBounds(raw *parser.QueryBounds) *parser.QueryBounds {
	if raw == nil {
		return raw
	}
	offset, oc := b.NormalizeInListExpression(raw.Offset)
	count, cc := b.NormalizeInListExpression(raw.Count)
	if !oc && !cc {
		return raw
	}
	next := *raw
	next.Offset, next.Count = offset, count
	return &next
}

func (b *Binder) normalizeInListValues(raw *parser.ValuesQuery) *parser.ValuesQuery {
	var rows [][]parser.Expr
	for i, row := range raw.Rows {
		if next, changed := parser.MapExprs(row, b.NormalizeInListExpression); changed {
			if rows == nil {
				rows = append([][]parser.Expr(nil), raw.Rows...)
			}
			rows[i] = next
		}
	}
	bounds := b.normalizeInListBounds(raw.Bounds)
	order := raw.Order
	if order != nil {
		if keys, changed := parser.MapOrderKeys(order.Keys, b.NormalizeInListExpression); changed {
			next := *order
			next.Keys = keys
			order = &next
		}
	}
	if rows == nil && bounds == raw.Bounds && order == raw.Order {
		return raw
	}
	next := *raw
	if rows != nil {
		next.Rows = rows
	}
	next.Bounds, next.Order = bounds, order
	return &next
}

func (b *Binder) normalizeInListFrom(raw parser.FromItem) parser.FromItem {
	switch r := raw.(type) {
	case *parser.TableReference:
		if r.Sample != nil {
			arguments, changed := parser.MapExprs(r.Sample.Arguments, b.NormalizeInListExpression)
			seed, seedChanged := b.NormalizeInListExpression(r.Sample.Repeatable)
			if changed || seedChanged {
				next, sample := *r, *r.Sample
				sample.Arguments, sample.Repeatable = arguments, seed
				next.Sample = &sample
				return &next
			}
		}
	case *parser.XMLTable:
		children := r.Expressions()
		changed := false
		for i, child := range children {
			next, ok := b.NormalizeInListExpression(child)
			if ok {
				children[i] = next
				changed = true
			}
		}
		if changed {
			return r.WithExpressions(children)
		}
	case *parser.JSONTable:
		children := r.Expressions()
		changed := false
		for i, child := range children {
			next, ok := b.NormalizeInListExpression(child)
			if ok {
				children[i] = next
				changed = true
			}
		}
		if changed {
			return r.WithExpressions(children)
		}
	case *parser.JoinReference:
		left, right := b.normalizeInListFrom(r.Left), b.normalizeInListFrom(r.Right)
		on, changed := b.NormalizeInListExpression(r.On)
		if changed || left != r.Left || right != r.Right {
			next := *r
			next.Left, next.Right, next.On = left, right, on
			return &next
		}
	case *parser.AliasReference:
		input := b.normalizeInListFrom(r.Input)
		if input != r.Input {
			next := *r
			next.Input = input
			return &next
		}
	case *parser.ValuesQuery:
		return b.normalizeInListValues(r)
	case *parser.FunctionFrom:
		if calls := b.normalizeInListCalls(r.Calls); calls != nil {
			next := *r
			next.Calls = calls
			return &next
		}
	case *parser.FunctionTable:
		written := parser.NormalizedFunctionCalls(r)
		calls := b.normalizeInListCalls(written)
		if calls != nil || len(written) != len(r.Calls) {
			next := *r
			if calls == nil {
				calls = written
			}
			next.Calls = calls
			return &next
		}
	}
	return raw
}

func (b *Binder) normalizeInListCalls(raw []parser.FunctionExpr) []parser.FunctionExpr {
	var result []parser.FunctionExpr
	for i, call := range raw {
		if next, changed := b.NormalizeInListExpression(call); changed {
			if result == nil {
				result = append([]parser.FunctionExpr(nil), raw...)
			}
			result[i] = next.(parser.FunctionExpr)
		}
	}
	return result
}
