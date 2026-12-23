package analyze

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

const maximumGroupingSets = 4096

type AnalyzedGroupItem struct {
	Kind  parser.GroupKind
	Key   int
	Items []AnalyzedGroupItem
	pos   parser.Position
}

// BindGroupClause binds the GROUP BY clause raw against the SELECT outputs. It
// returns the grouping keys, their comparisons, the grouping sets and the clause
// a stored query retains: a copy of raw in which every item that names an output
// column, by alias or by position, is that column's 1-based position. A name
// must not be bound again, because an input column may since have taken it over.
func (b *Binder) BindGroupClause(raw *parser.GroupClause, projection []expr.Expr, names []string) ([]expr.Expr, []plan.Grouping, [][]int, *parser.GroupClause, error) {
	if raw == nil {
		return nil, nil, nil, nil, nil
	}
	var keys []expr.Expr
	var families []plan.Grouping
	leaf := 0
	var bind func(*parser.GroupItem) (AnalyzedGroupItem, error)
	// bind replaces item, a private copy, with the retained item.
	bind = func(item *parser.GroupItem) (AnalyzedGroupItem, error) {
		if err := b.Ctx.Err(); err != nil {
			return AnalyzedGroupItem{}, err
		}
		out := AnalyzedGroupItem{Kind: item.Kind, pos: item.Pos}
		if item.Kind != parser.GroupExpression {
			out.Items = make([]AnalyzedGroupItem, len(item.Items))
			item.Items = slices.Clone(item.Items)
			for i := range item.Items {
				next, err := bind(&item.Items[i])
				if err != nil {
					return out, err
				}
				out.Items[i] = next
			}
			// Child resolution precedes the independent CUBE width guard.
			if item.Kind == parser.GroupCube && len(item.Items) > 12 {
				return out, expr.ErrorAt("54011", "CUBE is limited to 12 elements", item.Pos)
			}
			return out, nil
		}
		ordinal, isOrdinal, err := GroupOrdinal(item.Expr, len(projection))
		if err != nil {
			return out, err
		}
		if !isOrdinal {
			if column, ok := item.Expr.(parser.ColumnExpr); ok && len(column.Name.Parts) == 1 {
				name := column.Name.Parts[0].Text
				input := false
				for _, candidate := range b.Query.Namespace.Columns {
					input = input || candidate.Descriptor.Name == name
				}
				if !input {
					output := -1
					for i, label := range names {
						if label != name {
							continue
						}
						if output >= 0 && !b.SameQueryTarget(projection[output], projection[i]) {
							return out, expr.ErrorAt("42702", fmt.Sprintf(`GROUP BY "%s" is ambiguous`, name), column.Pos)
						}
						output = i
					}
					if output >= 0 {
						ordinal, isOrdinal = output, true
					}
				}
			}
		}
		var key expr.Expr
		if isOrdinal {
			key = projection[ordinal]
		} else {
			key, err = b.Bind(item.Expr, ExpressionPolicy{Context: ProjectionContext})
			// GROUP BY prefers an input column, unlike ORDER BY. Only a
			// missing bare column can fall back to a SELECT output alias.
			if column, ok := item.Expr.(parser.ColumnExpr); ok && len(column.Name.Parts) == 1 {
				if diagnostic, ok := err.(*sqlstate.Error); ok && diagnostic.Code == "42703" {
					output := -1
					for i, name := range names {
						if name != column.Name.Parts[0].Text {
							continue
						}
						if output >= 0 && !b.SameQueryTarget(projection[output], projection[i]) {
							return out, expr.ErrorAt("42702", fmt.Sprintf(`GROUP BY "%s" is ambiguous`, name), column.Pos)
						}
						output = i
					}
					if output >= 0 {
						ordinal, isOrdinal = output, true
						key, err = projection[output], nil
					}
				}
			}
		}
		if err != nil {
			return out, err
		}
		if unknown, ok := key.(plan.UnknownOutput); ok {
			key, err = b.Bind(unknown.Raw, ExpressionPolicy{Context: ProjectionContext})
			if err != nil {
				return out, err
			}
		}
		var operation *plan.GroupingExpr
		plan.WalkExpression(key, func(node expr.Expr) {
			if n, ok := node.(plan.GroupingExpr); ok && n.Frame == b.Query.FrameID() && operation == nil {
				operation = &n
			}
		})
		if operation != nil {
			return out, expr.ErrorAt("42803", "grouping operations are not allowed in GROUP BY", operation.Pos)
		}
		if call := AggregateOccurrence(key); call != nil && (call.Frame == 0 || call.Frame == b.Query.FrameID()) {
			return out, expr.ErrorAt("42803", "aggregate functions are not allowed in GROUP BY", call.Pos)
		}
		if call := WindowOccurrence(key); call != nil && call.Frame == b.Query.FrameID() {
			return out, expr.ErrorAt("42P20", "window functions are not allowed in GROUP BY", call.Pos)
		}
		key, err = b.FinalizeProjection(key)
		if err != nil {
			return out, err
		}
		if (b.Params.NoParameters || b.Consumer.frozenDefinition) && !isOrdinal {
			if err := b.CaptureViewLiterals(item.Expr, key, ViewGroupLiteral, leaf); err != nil {
				return out, err
			}
		}
		leaf++
		if isOrdinal {
			item.Expr = parser.LiteralExpr{Value: parser.Value{Kind: parser.IntegerValue, Integer: int64(ordinal + 1), Pos: item.Expr.SourcePosition()}}
		}
		// PostgreSQL reuses an equivalent SELECT target, including its
		// collation provenance, rather than the later GROUP BY spelling.
		for _, target := range projection {
			if b.SameGroupExpression(key, target) {
				key = target
				break
			}
		}
		for i, existing := range keys {
			if b.SameGroupExpression(key, existing) {
				out.Key = i
				return out, nil
			}
		}
		family, err := b.bindDistinctGrouping(key)
		if err != nil {
			if diagnostic, ok := err.(*sqlstate.Error); ok && diagnostic.Code == "42883" {
				copy := *diagnostic
				copy.Message = "could not identify an equality operator for type " + b.DiagnosticTypeName(key.ResultUsage().Type)
				if pos := item.Expr.SourcePosition(); pos.Character > 0 {
					copy.Position = fmt.Sprint(pos.Character)
				}
				return out, &copy
			}
			return out, err
		}
		out.Key = len(keys)
		keys = append(keys, key)
		families = append(families, family)
		return out, nil
	}
	retained := *raw
	retained.Items = slices.Clone(raw.Items)
	items := make([]AnalyzedGroupItem, len(raw.Items))
	for i := range retained.Items {
		next, err := bind(&retained.Items[i])
		if err != nil {
			return nil, nil, nil, nil, err
		}
		items[i] = next
	}
	sets, err := ExpandGroupingItems(b.Ctx, items)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if raw.Distinct {
		sort.Slice(sets, func(i, j int) bool { return slices.Compare(sets[i], sets[j]) < 0 })
		sets = slices.CompactFunc(sets, func(a, b []int) bool { return slices.Equal(a, b) })
	}
	if b.capturesReleaseQuery() {
		b.releaseState().groupItems = items
	}
	return keys, families, sets, &retained, nil
}

func GroupingUnion(a, b []int) []int {
	if len(a) == 0 {
		return b
	}
	if len(b) == 0 || slices.Equal(a, b) {
		return a
	}
	out := make([]int, 0, len(a)+len(b))
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		switch {
		case j == len(b) || i < len(a) && a[i] < b[j]:
			out = append(out, a[i])
			i++
		case i == len(a) || b[j] < a[i]:
			out = append(out, b[j])
			j++
		default:
			out = append(out, a[i])
			i++
			j++
		}
	}
	return out
}

func ExpandGroupingItems(ctx context.Context, items []AnalyzedGroupItem) ([][]int, error) {
	sets := [][]int{{}}
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		part, err := expandGroupingItem(ctx, item)
		if err != nil {
			return nil, err
		}
		if len(part) > maximumGroupingSets/len(sets) {
			return nil, sqlstate.New("54001", "too many grouping sets present (maximum 4096)")
		}
		product := make([][]int, 0, len(sets)*len(part))
		for _, a := range sets {
			for _, b := range part {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				product = append(product, GroupingUnion(a, b))
			}
		}
		sets = product
	}
	return sets, nil
}

func expandGroupingItem(ctx context.Context, item AnalyzedGroupItem) ([][]int, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch item.Kind {
	case parser.GroupExpression:
		return [][]int{{item.Key}}, nil
	case parser.GroupEmpty:
		return [][]int{{}}, nil
	case parser.GroupList:
		return ExpandGroupingItems(ctx, item.Items)
	case parser.GroupSets:
		var out [][]int
		for _, child := range item.Items {
			sets, err := expandGroupingItem(ctx, child)
			if err != nil {
				return nil, err
			}
			if len(sets) > maximumGroupingSets-len(out) {
				return nil, expr.ErrorAt("54001", "too many grouping sets present (maximum 4096)", item.pos)
			}
			out = append(out, sets...)
		}
		return out, nil
	case parser.GroupRollup:
		var out [][]int
		for n := len(item.Items); n >= 0; n-- {
			sets, err := ExpandGroupingItems(ctx, item.Items[:n])
			if err != nil {
				return nil, err
			}
			if len(sets) > maximumGroupingSets-len(out) {
				return nil, expr.ErrorAt("54001", "too many grouping sets present (maximum 4096)", item.pos)
			}
			out = append(out, sets...)
		}
		return out, nil
	case parser.GroupCube:
		if len(item.Items) > 12 {
			return nil, expr.ErrorAt("54011", "CUBE is limited to 12 elements", item.pos)
		}
		var out [][]int
		units := make([]AnalyzedGroupItem, 0, len(item.Items))
		for mask := range 1 << len(item.Items) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			units = units[:0]
			for i, child := range item.Items {
				if mask&(1<<i) != 0 {
					units = append(units, child)
				}
			}
			sets, err := ExpandGroupingItems(ctx, units)
			if err != nil {
				return nil, err
			}
			if len(sets) > maximumGroupingSets-len(out) {
				return nil, expr.ErrorAt("54001", "too many grouping sets present (maximum 4096)", item.pos)
			}
			out = append(out, sets...)
		}
		return out, nil
	}
	return nil, fmt.Errorf("stuntgres: invalid grouping item")
}

func (b *Binder) bindGrouping(raw parser.GroupingExpr) (expr.Expr, error) {
	if len(raw.Args) > 31 {
		return nil, expr.ErrorAt("54023", "GROUPING must have fewer than 32 arguments", raw.Pos)
	}
	parent := b.Grouping.ArgumentOwner
	b.Grouping.ArgumentOwner = ArgumentWindowOwner{Active: true}
	defer func() { b.Grouping.ArgumentOwner = parent }()
	args := make([]expr.Expr, len(raw.Args))
	positions := make([]parser.Position, len(raw.Args))
	for i, arg := range raw.Args {
		child, err := b.Bind(arg, ExpressionPolicy{Context: ProjectionContext})
		if err != nil {
			return nil, err
		}
		args[i] = child
		positions[i] = parser.ExpressionStart(arg)
	}
	if err := b.Grouping.ArgumentOwner.nestingError(); err != nil {
		return nil, err
	}
	if b.Consumer.CheckConsumer {
		return nil, expr.ErrorAt("42803", "grouping operations are not allowed in check constraints", raw.Pos)
	}
	if b.Consumer.IndexPredicateConsumer {
		return nil, expr.ErrorAt("42803", "grouping operations are not allowed in index predicates", raw.Pos)
	}
	if b.Consumer.IndexConsumer {
		return nil, expr.ErrorAt("42803", "grouping operations are not allowed in index expressions", raw.Pos)
	}
	owner, index := b.Query.argumentQueryOwner(func(visit func(expr.Expr)) {
		for _, arg := range args {
			WalkQueryArgumentExpression(arg, visit)
		}
	})
	clause := b.Clause.AggregateClause
	if index >= 0 {
		clause = b.Query.Scopes[index].Clause
	}
	var nested expr.Expr
	for _, arg := range args {
		WalkQueryArgumentExpression(arg, func(node expr.Expr) {
			switch n := node.(type) {
			case plan.AggregateExpr:
				if n.Frame == owner && nested == nil {
					nested = n
				}
			case plan.GroupingExpr:
				if n.Frame == owner && nested == nil {
					nested = n
				}
			}
		})
	}
	if nested != nil {
		return nil, expr.ErrorAt("42803", "aggregate function calls cannot be nested", nested.SourcePosition())
	}
	if clause == "INSERT VALUES" {
		clause = "VALUES"
	}
	switch clause {
	case "SELECT", "HAVING", "ORDER BY", "window definitions":
	case "window RANGE", "window GROUPS", "window ROWS":
		return nil, expr.ErrorAt("42803", "grouping operations are not allowed in "+clause, raw.Pos)
	case "WHERE", "GROUP BY", "JOIN conditions", "LIMIT", "OFFSET", "RETURNING", "VALUES", "FILTER", "UPDATE":
		return nil, expr.ErrorAt("42803", "grouping operations are not allowed in "+clause, raw.Pos)
	default:
		return nil, expr.ErrorAt("42803", "grouping operations are not allowed in "+clause, raw.Pos)
	}
	if index >= 0 {
		b.Query.Scopes[index].groupingActive = true
	} else {
		b.Grouping.active = true
	}
	usage := b.Type(sqltype.Int4).Usage()
	info := expr.Info{Usage: usage, Pos: raw.Pos, Property: expr.Properties{StageDependent: true}}
	if b.capturesReleaseQuery() {
		var err error
		info.ReleaseTree, err = b.releaseGrouping(args, nil, owner)
		if err != nil {
			return nil, err
		}
	}
	return plan.GroupingExpr{Info: info,
		Args:      args,
		Positions: positions,
		Frame:     owner,
		Slot:      -1,
	}, nil
}

func (b *Binder) RewriteGrouping(e plan.GroupingExpr, keys []expr.Expr) (expr.Expr, error) {
	if e.Frame != b.Query.FrameID() {
		return e, nil
	}
	refs := make([]int, len(e.Args))
	for i, arg := range e.Args {
		refs[i] = -1
		_, variable := arg.(plan.ColumnExpr)
		if !b.Grouping.groupSubquery || variable {
			for k, key := range keys {
				if b.SameGroupExpression(arg, key) {
					refs[i] = k
					break
				}
			}
		}
		if refs[i] < 0 {
			pos := arg.SourcePosition()
			if i < len(e.Positions) {
				pos = e.Positions[i]
			}
			return nil, expr.ErrorAt("42803", "arguments to GROUPING must be grouping expressions of the associated query level", pos)
		}
	}
	if e.Info.ReleaseTree != nil {
		releasedRefs := make([]int32, len(refs))
		for i, ref := range refs {
			releasedRefs[i] = int32(ref + 1)
		}
		var err error
		e.Info.ReleaseTree, err = b.releaseGrouping(e.Args, releasedRefs, e.Frame)
		if err != nil {
			return nil, err
		}
	}
	e.Slot = len(keys) + len(b.Grouping.Aggregates)
	e.Masks = make([]int32, len(b.Grouping.GroupSets))
	for i, set := range b.Grouping.GroupSets {
		if err := b.Ctx.Err(); err != nil {
			return nil, err
		}
		for _, ref := range refs {
			e.Masks[i] <<= 1
			if !slices.Contains(set, ref) {
				e.Masks[i] |= 1
			}
		}
	}
	return e, nil
}
