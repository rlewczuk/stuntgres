package stored

import (
	"slices"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// INSERT values and write targets keep their positional input order. These
// parallel metadata lanes instead follow the physical destination slots.
func refreshInsertSlotLane[T any](old, current *catalog.Relation, lane []T, missing T) ([]T, error) {
	if len(lane) == 0 {
		return lane, nil
	}
	if len(lane) != len(old.Attributes) {
		return nil, ids.ErrCatalogReplaced
	}
	next := make([]T, len(current.Attributes))
	for slot, attribute := range current.Attributes {
		original := old.IndexForAttribute(attribute)
		if original >= 0 {
			next[slot] = lane[original]
		} else {
			next[slot] = missing
		}
	}
	return next, nil
}

func RefreshRuleBinding(catalog catalog.Read, b analyze.Binding, current *catalog.Relation) (analyze.Binding, error) {
	return refreshRuleBinding(catalog, b, current, nil, false)
}

func refreshRuleBinding(catalog catalog.Read, b analyze.Binding, current *catalog.Relation, retired routineRetiredReads, routineRows bool) (analyze.Binding, error) {
	old := b.Relation
	if slices.Equal(old.Attributes, current.Attributes) {
		b.Relation = current
		return b, nil
	}
	remapSlots := func(original []int, retireReads bool) ([]int, error) {
		growing := retireReads && routineRows && b.WholeRowRead
		if len(original) == 0 && !growing {
			return original, nil
		}
		capacity := len(original)
		if growing {
			capacity = len(current.Attributes)
		}
		next := make([]int, 0, capacity)
		for _, slot := range original {
			if slot < 0 || slot >= len(old.Attributes) {
				return nil, ids.ErrCatalogReplaced
			}
			attribute := old.Attributes[slot]
			live := current.IndexForAttribute(attribute)
			if live < 0 {
				if retireReads && b.WholeRowRead && retired.contains(b.Ref, attribute) {
					continue
				}
				return nil, ids.ErrCatalogReplaced
			}
			next = append(next, live)
		}
		if growing {
			next = appendNewWholeRowUses(next, old, current)
		}
		return next, nil
	}
	slots := func(original []int) ([]int, error) { return remapSlots(original, false) }
	reads := func(original []int) ([]int, error) { return remapSlots(original, true) }
	var err error
	b.Targets, err = slots(b.Targets)
	if err != nil {
		return b, err
	}
	b.UsedColumns, err = reads(b.UsedColumns)
	if err != nil {
		return b, err
	}
	b.Insert.Defaults, err = refreshInsertSlotLane(old, current, b.Insert.Defaults, nil)
	if err != nil {
		return b, err
	}
	b.Insert.DefaultOrigins, err = refreshInsertSlotLane(old, current, b.Insert.DefaultOrigins, analyze.DefaultOrigin{})
	if err != nil {
		return b, err
	}
	b.Insert.IdentityDiscard, err = refreshInsertSlotLane(old, current, b.Insert.IdentityDiscard, false)
	if err != nil {
		return b, err
	}
	b.Insert.Projection, err = refreshInsertSlotLane(old, current, b.Insert.Projection, -1)
	if err != nil {
		return b, err
	}
	originalReturning := b.Returning
	if b.Insert.Conflict != nil {
		conflict, err := refreshRuleConflict(catalog, b, current, slots, reads)
		if err != nil {
			return b, err
		}
		b.Insert.Conflict = conflict
	}
	leaf := func(expr expr.Expr) (expr.Expr, bool, error) {
		if column, ok := expr.(plan.ColumnExpr); ok && column.WholeRowExtra && column.Scope == 1 && column.Frame == 1 {
			owner := column.Origin
			owner.Address.SubID = 0
			if owner == b.Ref && old.IndexForAttribute(column.Origin.Address.SubID) < 0 {
				if current.IndexForAttribute(column.Origin.Address.SubID) != column.Slot {
					return nil, false, ids.ErrCatalogReplaced
				}
				return column, false, nil
			}
		}
		if column, ok := expr.(plan.ColumnExpr); ok && column.Scope == 1 && column.Frame == 1 && column.Slot >= len(old.Columns) {
			column.Slot += len(current.Columns) - len(old.Columns)
			if column.Virtual != nil {
				column.RowStart += len(current.Columns) - len(old.Columns)
			}
			return column, true, nil
		}
		column, ok := expr.(plan.ColumnExpr)
		if !ok || column.Origin.Domain() != b.Ref.Domain() || column.Origin.Epoch != b.Ref.Epoch ||
			column.Origin.Address.ClassID != b.Ref.Address.ClassID || column.Origin.Address.ObjectID != b.Ref.Address.ObjectID {
			return expr, false, nil
		}
		if !(column.Scope == 0 && column.Frame == 0) && !(column.Scope == 1 && column.Frame == 1 && column.Slot < len(old.Columns)) {
			return expr, false, nil
		}
		column.Slot = current.IndexForAttribute(column.Origin.Address.SubID)
		if column.Slot < 0 {
			return nil, false, ids.ErrCatalogReplaced
		}
		if column.Virtual != nil {
			column.RowWidth = len(current.Columns)
		}
		return column, true, nil
	}
	mapExpr := func(expr expr.Expr) (expr.Expr, error) {
		next, _, err := RewriteViewExpression(catalog, expr, nil, leaf)
		return next, err
	}
	mapTargets := func(targets []*plan.ArrayAssignmentTarget) ([]*plan.ArrayAssignmentTarget, error) {
		return MapRuleAssignmentTargets(
			targets,
			func(expr expr.Expr) (expr.Expr, bool, error) { return RewriteViewExpression(catalog, expr, nil, leaf) },
			func(usage sqltype.Usage) (sqltype.Usage, error) { return usage, nil },
		)
	}
	b.ArrayTargets, err = mapTargets(b.ArrayTargets)
	if err != nil {
		return b, err
	}
	if b.Query != nil {
		next := *b.Query
		next.Root, err = plan.RewriteQueryExpressions(
			next.Root,
			func(expr expr.Expr) (expr.Expr, bool, error) { return RewriteViewExpression(catalog, expr, nil, leaf) },
		)
		if err != nil {
			return b, err
		}
		b.Query = &next
	}
	if b.Returning != nil {
		next := *b.Returning
		next.Reads, err = reads(next.Reads)
		if err != nil {
			return b, err
		}
		next.Expressions = slices.Clone(next.Expressions)
		for i, expr := range next.Expressions {
			next.Expressions[i], err = mapExpr(expr)
			if err != nil {
				return b, err
			}
		}
		b.Returning = &next
		if conflict := b.Insert.Conflict; conflict != nil && conflict.Returning == originalReturning {
			conflict.Returning = b.Returning
		}
	}
	if b.Update != nil {
		u := *b.Update
		u.Assignments = slices.Clone(u.Assignments)
		u.ArrayTargets, err = mapTargets(u.ArrayTargets)
		if err != nil {
			return b, err
		}
		for i, expr := range u.Assignments {
			u.Assignments[i], _, err = RewriteViewExpression(catalog, expr, nil, leaf)
			if err != nil {
				return b, err
			}
		}
		u.Predicate, _, err = RewriteViewExpression(catalog, u.Predicate, nil, leaf)
		if err != nil {
			return b, err
		}
		b.Update = &u
	}
	b.Predicate, _, err = RewriteViewExpression(catalog, b.Predicate, nil, leaf)
	if err != nil {
		return b, err
	}
	if b.Merge != nil {
		merge := *b.Merge
		merge.On, err = mapExpr(merge.On)
		if err != nil {
			return b, err
		}
		merge.InsertTargets, err = slots(merge.InsertTargets)
		if err != nil {
			return b, err
		}
		merge.UpdateTargets, err = slots(merge.UpdateTargets)
		if err != nil {
			return b, err
		}
		merge.TargetWidth = len(current.Columns)
		merge.Arms = slices.Clone(merge.Arms)
		for i := range merge.Arms {
			arm := &merge.Arms[i]
			// NOT MATCHED BY TARGET has a source-only frame. In other arms
			// the target prefix shifts, but the source producer never does.
			if arm.Match != parser.MergeNotMatched {
				arm.Condition, err = mapExpr(arm.Condition)
				if err != nil {
					return b, err
				}
			}
			if arm.Input.Relation != nil {
				arm.Input, err = refreshRuleBinding(catalog, arm.Input, current, retired, routineRows)
				if err != nil {
					return b, err
				}
			}
		}
		b.Merge = &merge
	}
	b.Relation = current
	return b, nil
}

func refreshRuleConflict(
	catalog catalog.Read,
	b analyze.Binding,
	current *catalog.Relation,
	slots, reads func([]int) ([]int, error),
) (*analyze.InsertConflict, error) {
	c := *b.Insert.Conflict
	var err error
	c.Targets, err = slots(c.Targets)
	if err != nil {
		return nil, err
	}
	c.UpdateTargets, err = slots(c.UpdateTargets)
	if err != nil {
		return nil, err
	}
	c.Reads, err = slots(c.Reads)
	if err != nil {
		return nil, err
	}
	c.ActionReads, err = reads(c.ActionReads)
	if err != nil {
		return nil, err
	}
	sharedReturning := c.Returning == b.Returning
	if sharedReturning {
		c.Returning = nil // The command refreshes the shared RETURNING recipe.
	}
	oldWidth, width := len(b.Relation.Attributes), len(current.Attributes)
	leaf := func(expr expr.Expr) (expr.Expr, bool, error) {
		column, ok := expr.(plan.ColumnExpr)
		if !ok || column.Origin.Address.ClassID != b.Ref.Address.ClassID || column.Origin.Address.ObjectID != b.Ref.Address.ObjectID {
			return expr, false, nil
		}
		if column.WholeRowExtra && b.Relation.IndexForAttribute(column.Origin.Address.SubID) < 0 {
			if current.IndexForAttribute(column.Origin.Address.SubID) != column.Slot {
				return nil, false, ids.ErrCatalogReplaced
			}
			return column, false, nil
		}
		if !(column.Scope == 0 && column.Frame == 0) && !(column.Scope == 1 && column.Frame == 1) {
			return expr, false, nil
		}
		slot := current.IndexForAttribute(column.Origin.Address.SubID)
		if slot < 0 {
			return nil, false, ids.ErrCatalogReplaced
		}
		if column.Scope == 1 && column.Frame == 1 && column.Slot >= oldWidth {
			slot += width
		}
		column.Slot = slot
		if column.Virtual != nil {
			if column.RowStart >= oldWidth {
				column.RowStart = width
			}
			column.RowWidth = width
		}
		return column, true, nil
	}
	mapper := NewRuleTreeMapper(catalog, nil, 0, nil, RuleTreeMapping{Leaf: leaf})
	mapped, err := MapRuleBindingRecipes(analyze.Binding{Insert: analyze.InsertBinding{Conflict: &c}}, mapper)
	if err != nil {
		return nil, err
	}
	c = *mapped.Insert.Conflict
	if sharedReturning {
		c.Returning = b.Returning
	}
	c.Width = width
	return &c, nil
}
