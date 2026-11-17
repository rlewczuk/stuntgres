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
	changed := false
	child := func(raw parser.Expr) parser.Expr {
		next, did := b.NormalizeInListExpression(raw)
		changed = changed || did
		return next
	}
	args := func(raw []parser.Expr) []parser.Expr {
		next, did := b.normalizeInListArguments(raw)
		changed = changed || did
		return next
	}
	order := func(raw []parser.OrderKey) []parser.OrderKey {
		next, did := b.normalizeInListOrder(raw)
		changed = changed || did
		return next
	}
	window := func(raw *parser.WindowSpec) *parser.WindowSpec {
		next, did := b.normalizeInListWindow(raw)
		changed = changed || did
		return next
	}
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
	switch r := raw.(type) {
	case parser.XMLConstructExpr:
		r.Args = args(r.Args)
		if r.Version != nil {
			r.Version = child(r.Version)
		}
		named := append([]parser.XMLNamedOperand(nil), r.Named...)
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
	case parser.XMLDocumentPredicateExpr:
		r.Child = child(r.Child)
		if changed {
			return r, true
		}
	case parser.XMLParseExpr:
		r.Child = child(r.Child)
		if changed {
			return r, true
		}
	case parser.XMLSerializeExpr:
		r.Child = child(r.Child)
		if changed {
			return r, true
		}
	case parser.InListExpr:
		r.Left, r.Items = child(r.Left), args(r.Items)
		if changed {
			return r, true
		}
	case parser.ArrayComparisonExpr:
		r.Left, r.Right = child(r.Left), child(r.Right)
		if changed {
			return r, true
		}
	case parser.OperatorExpr:
		r.Args = args(r.Args)
		if changed {
			return r, true
		}
	case parser.LogicalExpr:
		r.Left, r.Right = child(r.Left), child(r.Right)
		if changed {
			return r, true
		}
	case parser.PredicateExpr:
		r.Left, r.Right = child(r.Left), child(r.Right)
		if changed {
			return r, true
		}
	case parser.SubqueryExpr:
		r.Left = child(r.Left)
		if changed {
			return r, true
		}
	case parser.ArrayExpr:
		r.Elements = args(r.Elements)
		if changed {
			return r, true
		}
	case parser.SubscriptExpr:
		r.Base = child(r.Base)
		var subs []parser.ArraySubscript
		for i, sub := range r.Subscripts {
			lower, lc := b.NormalizeInListExpression(sub.Lower)
			upper, uc := b.NormalizeInListExpression(sub.Upper)
			if lc || uc {
				if subs == nil {
					subs = append([]parser.ArraySubscript(nil), r.Subscripts...)
				}
				sub.Lower, sub.Upper = lower, upper
				subs[i] = sub
				changed = true
			}
		}
		if subs != nil {
			r.Subscripts = subs
		}
		if changed {
			return r, true
		}
	case parser.CastExpr:
		r.Child = child(r.Child)
		if changed {
			return r, true
		}
	case parser.CollateExpr:
		r.Child = child(r.Child)
		if changed {
			return r, true
		}
	case parser.RegclassExpr:
		r.Child = child(r.Child)
		if changed {
			return r, true
		}
	case parser.TimeZoneExpr:
		r.Value, r.Zone = child(r.Value), child(r.Zone)
		if changed {
			return r, true
		}
	case parser.FieldExpr:
		r.Base = child(r.Base)
		if changed {
			return r, true
		}
	case parser.RowExpr:
		r.Fields = args(r.Fields)
		if changed {
			return r, true
		}
	case parser.GroupingExpr:
		r.Args = args(r.Args)
		if changed {
			return r, true
		}
	case parser.ConditionalExpr:
		r.Args = args(r.Args)
		if changed {
			return r, true
		}
	case parser.CaseExpr:
		r.Test, r.Else = child(r.Test), child(r.Else)
		var arms []parser.CaseArm
		for i, arm := range r.Arms {
			condition, cc := b.NormalizeInListExpression(arm.Condition)
			result, rc := b.NormalizeInListExpression(arm.Result)
			if cc || rc {
				if arms == nil {
					arms = append([]parser.CaseArm(nil), r.Arms...)
				}
				arm.Condition, arm.Result = condition, result
				arms[i] = arm
				changed = true
			}
		}
		if arms != nil {
			r.Arms = arms
		}
		if changed {
			return r, true
		}
	case parser.SQLJSONQueryExpr:
		children := args(r.Children())
		if changed {
			return r.WithChildren(children), true
		}
	case parser.SQLJSONExpr:
		r.Args = args(r.Args)
		if changed {
			return r, true
		}
	case parser.JSONPredicateExpr:
		r.Child = child(r.Child)
		if changed {
			return r, true
		}
	case parser.FunctionExpr:
		r.Args, r.Order, r.Filter, r.Window = args(r.Args), order(r.Order), child(r.Filter), window(r.Window)
		if changed {
			return r, true
		}
	case parser.AggregateExpr:
		r.Args, r.Order, r.Filter, r.Window = args(r.Args), order(r.Order), child(r.Filter), window(r.Window)
		if changed {
			return r, true
		}
	case parser.CallExpr:
		r.Args = args(r.Args)
		if changed {
			return r, true
		}
	}
	return raw, changed
}

func (b *Binder) normalizeInListArguments(raw []parser.Expr) ([]parser.Expr, bool) {
	var result []parser.Expr
	for i, item := range raw {
		next, changed := b.NormalizeInListExpression(item)
		if changed {
			if result == nil {
				result = append([]parser.Expr(nil), raw...)
			}
			result[i] = next
		}
	}
	if result != nil {
		return result, true
	}
	return raw, false
}

func (b *Binder) normalizeInListOrder(raw []parser.OrderKey) ([]parser.OrderKey, bool) {
	var result []parser.OrderKey
	for i, key := range raw {
		next, changed := b.NormalizeInListExpression(key.Expr)
		if changed {
			if result == nil {
				result = append([]parser.OrderKey(nil), raw...)
			}
			key.Expr = next
			result[i] = key
		}
	}
	if result != nil {
		return result, true
	}
	return raw, false
}

func (b *Binder) normalizeInListWindow(raw *parser.WindowSpec) (*parser.WindowSpec, bool) {
	if raw == nil {
		return raw, false
	}
	next := *raw
	partition, pc := b.normalizeInListArguments(raw.Partition)
	order, oc := b.normalizeInListOrder(raw.Order)
	next.Partition, next.Order = partition, order
	changed := pc || oc
	if raw.Frame != nil {
		start, sc := b.NormalizeInListExpression(raw.Frame.Start.Offset)
		end, ec := b.NormalizeInListExpression(raw.Frame.End.Offset)
		if sc || ec {
			frame := *raw.Frame
			frame.Start.Offset, frame.End.Offset = start, end
			next.Frame = &frame
			changed = true
		}
	}
	if changed {
		return &next, true
	}
	return raw, false
}

func (b *Binder) NormalizeStoredQuerySyntax(s *parser.Select) {
	if len(b.Stored.Syntax) == 0 && len(b.Stored.Coercions) == 0 {
		return
	}
	s.Targets, _ = b.normalizeInListArguments(s.Targets)
	s.Where, s.Having = b.NormalizeStoredExpression(s.Where), b.NormalizeStoredExpression(s.Having)
	s.From = b.normalizeInListFrom(s.From)
	if s.Order != nil {
		if keys, changed := b.normalizeInListOrder(s.Order.Keys); changed {
			order := *s.Order
			order.Keys = keys
			s.Order = &order
		}
	}
	if s.Distinct != nil {
		if on, changed := b.normalizeInListArguments(s.Distinct.On); changed {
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
		if spec, changed := b.normalizeInListWindow(&definition.Spec); changed {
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
		if next, changed := b.normalizeInListArguments(row); changed {
			if rows == nil {
				rows = append([][]parser.Expr(nil), raw.Rows...)
			}
			rows[i] = next
		}
	}
	bounds := b.normalizeInListBounds(raw.Bounds)
	order := raw.Order
	if order != nil {
		if keys, changed := b.normalizeInListOrder(order.Keys); changed {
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
			arguments, changed := b.normalizeInListArguments(r.Sample.Arguments)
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
