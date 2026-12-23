package plan

import (
	"stuntgres/internal/engine/expr"
)

// MapRow maps a row's executable fields with child, copying the field list
// only when a field changes.
func MapRow(row RowExpr, child func(expr.Expr) (expr.Expr, bool, error)) (RowExpr, bool, error) {
	var fields []expr.Expr
	for i, old := range row.Fields {
		next, changed, err := child(old)
		if err != nil {
			return row, false, err
		}
		if changed {
			if fields == nil {
				fields = append([]expr.Expr(nil), row.Fields...)
			}
			fields[i] = next
		}
	}
	if fields == nil {
		return row, false, nil
	}
	row.Fields = fields
	return row, true, nil
}

// MapRowAnalysis maps a row's fields and its composite expansions. Analysis
// associations preserve one raw occurrence across expanded slots.
// Catalog/type mapping also reowns these retained associations; runtime demand
// and grouping rewrites deliberately map only the executable fields.
func MapRowAnalysis(row RowExpr, child func(expr.Expr) (expr.Expr, bool, error)) (RowExpr, bool, error) {
	next, changed, err := MapRow(row, child)
	if err != nil {
		return row, false, err
	}
	var expansions map[int]CompositeExpansionBinding
	for source, expansion := range row.Expansions {
		base, replaced, err := child(expansion.Base)
		if err != nil {
			return row, false, err
		}
		var fields []expr.Expr
		for i, old := range expansion.Fields {
			field, mapped, err := child(old)
			if err != nil {
				return row, false, err
			}
			if mapped {
				if fields == nil {
					fields = append([]expr.Expr(nil), expansion.Fields...)
				}
				fields[i] = field
			}
		}
		if !replaced && fields == nil {
			continue
		}
		if expansions == nil {
			expansions = make(map[int]CompositeExpansionBinding, len(row.Expansions))
			for key, value := range row.Expansions {
				expansions[key] = value
			}
		}
		expansion.Base = base
		if fields != nil {
			expansion.Fields = fields
		}
		expansions[source] = expansion
	}
	if expansions != nil {
		next.Expansions = expansions
		changed = true
	}
	return next, changed, nil
}

// MapRowComparisonExpansions maps a row comparison's expansions. Reuse the
// constructor's copy-on-change ownership mapping for analysis-only
// expansion associations; executable pairs are mapped by their existing owners.
func MapRowComparisonExpansions(
	expansions map[int]CompositeExpansionBinding,
	child func(expr.Expr) (expr.Expr, bool, error),
) (map[int]CompositeExpansionBinding, bool, error) {
	row, changed, err := MapRowAnalysis(RowExpr{Expansions: expansions}, child)
	return row.Expansions, changed, err
}

// MapScalarArrayChildren maps the operands of an ANY/ALL comparison. Copy
// only changed list storage; the analyzed tree remains immutable.
func MapScalarArrayChildren(n ScalarArrayComparisonExpr, child func(expr.Expr) (expr.Expr, bool, error)) (ScalarArrayComparisonExpr, bool, error) {
	left, changed, err := child(n.Left)
	if err != nil {
		return n, false, err
	}
	n.Left = left
	if n.Array != nil {
		array, replaced, err := child(n.Array)
		if err != nil {
			return n, false, err
		}
		n.Array = array
		changed = changed || replaced
	}
	var items []expr.Expr
	for i, old := range n.Items {
		next, replaced, err := child(old)
		if err != nil {
			return n, false, err
		}
		if replaced && items == nil {
			items = append([]expr.Expr(nil), n.Items...)
		}
		if items != nil {
			items[i] = next
		}
		changed = changed || replaced
	}
	if items != nil {
		n.Items = items
	}
	return n, changed, nil
}

// MapLexicalChildren maps the lexical children of a core node. It calls child for
// the slots ExpressionChildren visits, in the same order, passing a nil slot where
// the walker passes it, and returns the node itself when no child changed.
// Otherwise it returns a copy with the new children; a slice is copied only when
// one of its elements changed, so an unchanged slice stays shared.
//
// info, when not nil, makes the mapper always rebuild the node, store info(old) as
// the copy's own Info and report a change.
//
// The first error stops the mapping and returns the original node with that error.
// Every other node is returned as it is: leaves, call nodes (their callers use
// expr.Map or expr.MapSubstituted) and the core nodes each mapper treats in its own
// way: CaseExpr, SubqueryExpr, AssignmentValueExpr, DomainValueExpr,
// EarthCheckExpr, GroupingExpr, MergeActionExpr, UpdateOutputExpr,
// ReturningColumnExpr, ReturningWholeRowExpr and InstalledTextExpr.
func MapLexicalChildren(
	node expr.Expr,
	info func(expr.Info) expr.Info,
	child func(expr.Expr) (expr.Expr, bool, error),
) (expr.Expr, bool, error) {
	switch e := node.(type) {
	case SelectedOperatorExpr:
		changed, err := mapSlots(child, &e.Provider)
		if keepOriginal(changed, err, info, &e.Info) {
			return node, false, err
		}
		return e, true, nil
	case ViewQualificationExpr:
		changed, err := mapList(child, &e.Predicates)
		if err == nil {
			var replaced bool
			replaced, err = mapSlots(child, &e.User)
			changed = changed || replaced
		}
		if keepOriginal(changed, err, info, &e.Info) {
			return node, false, err
		}
		return e, true, nil
	case RowExpr:
		mapped, changed, err := MapRow(e, child)
		if keepOriginal(changed, err, info, &mapped.Info) {
			return node, false, err
		}
		return mapped, true, nil
	case FieldExpr:
		changed, err := mapSlots(child, &e.Base)
		if keepOriginal(changed, err, info, &e.Info) {
			return node, false, err
		}
		return e, true, nil
	case ArrayExpr:
		changed, err := mapList(child, &e.Elements)
		if keepOriginal(changed, err, info, &e.Info) {
			return node, false, err
		}
		return e, true, nil
	case SubscriptExpr:
		mapped, changed, err := MapSubscript(e, child)
		if keepOriginal(changed, err, info, &mapped.Info) {
			return node, false, err
		}
		return mapped, true, nil
	case CoercionExpr:
		changed, err := mapSlots(child, &e.Child)
		if keepOriginal(changed, err, info, &e.Info) {
			return node, false, err
		}
		return e, true, nil
	case CollationExpr:
		changed, err := mapSlots(child, &e.Child)
		if keepOriginal(changed, err, info, &e.Info) {
			return node, false, err
		}
		return e, true, nil
	case ArithmeticExpr:
		changed, err := mapSlots(child, &e.Left, &e.Right)
		if keepOriginal(changed, err, info, &e.Info) {
			return node, false, err
		}
		return e, true, nil
	case BitwiseExpr:
		changed, err := mapSlots(child, &e.Left, &e.Right)
		if keepOriginal(changed, err, info, &e.Info) {
			return node, false, err
		}
		return e, true, nil
	case RowComparisonExpr:
		changed, err := mapComparisonPairs(child, &e.Comparisons)
		if keepOriginal(changed, err, info, &e.Info) {
			return node, false, err
		}
		return e, true, nil
	case ScalarArrayComparisonExpr:
		mapped, changed, err := MapScalarArrayChildren(e, child)
		if keepOriginal(changed, err, info, &mapped.Info) {
			return node, false, err
		}
		return mapped, true, nil
	case ComparisonExpr:
		changed, err := mapSlots(child, &e.Left, &e.Right)
		if keepOriginal(changed, err, info, &e.Info) {
			return node, false, err
		}
		return e, true, nil
	case LikeExpr:
		changed, err := mapSlots(child, &e.Left, &e.Right)
		if keepOriginal(changed, err, info, &e.Info) {
			return node, false, err
		}
		return e, true, nil
	case LogicalExpr:
		changed, err := mapSlots(child, &e.Left, &e.Right)
		if keepOriginal(changed, err, info, &e.Info) {
			return node, false, err
		}
		return e, true, nil
	case DistinctExpr:
		changed, err := mapSlots(child, &e.Left, &e.Right)
		if keepOriginal(changed, err, info, &e.Info) {
			return node, false, err
		}
		return e, true, nil
	case NullTestExpr:
		changed, err := mapSlots(child, &e.Child)
		if keepOriginal(changed, err, info, &e.Info) {
			return node, false, err
		}
		return e, true, nil
	case TruthTestExpr:
		changed, err := mapSlots(child, &e.Child)
		if keepOriginal(changed, err, info, &e.Info) {
			return node, false, err
		}
		return e, true, nil
	case ConditionalExpr:
		changed, err := mapList(child, &e.Args)
		if keepOriginal(changed, err, info, &e.Info) {
			return node, false, err
		}
		return e, true, nil
	case ExtensionPathsExpr:
		changed, err := mapSlots(child, &e.Arg)
		if keepOriginal(changed, err, info, &e.Info) {
			return node, false, err
		}
		return e, true, nil
	}
	return node, false, nil
}

// MapCase maps the children of a CASE expression in the order ExpressionChildren
// visits them, and copies the arms at the first change.
func MapCase(e CaseExpr, child func(expr.Expr) (expr.Expr, bool, error)) (expr.Expr, bool, error) {
	changed, err := mapSlots(child, &e.Test)
	if err != nil {
		return nil, false, err
	}
	var arms []CaseBranch
	for i, arm := range e.Arms {
		replaced, err := mapSlots(child, &arm.Test, &arm.Condition, &arm.Result)
		if err != nil {
			return nil, false, err
		}
		if replaced {
			if arms == nil {
				arms = append([]CaseBranch(nil), e.Arms...)
			}
			arms[i] = arm
		}
	}
	replaced, err := mapSlots(child, &e.Otherwise)
	if err != nil {
		return nil, false, err
	}
	if arms != nil {
		e.Arms = arms
	}
	return e, changed || replaced || arms != nil, nil
}

// mapSlots maps each slot in order, nil slots included, and stops at the first
// error.
func mapSlots(child func(expr.Expr) (expr.Expr, bool, error), slots ...*expr.Expr) (bool, error) {
	changed := false
	for _, slot := range slots {
		next, replaced, err := child(*slot)
		if err != nil {
			return false, err
		}
		if replaced {
			*slot = next
			changed = true
		}
	}
	return changed, nil
}

// mapList maps each element of *list in order and replaces *list with a copy at
// the first change.
func mapList(child func(expr.Expr) (expr.Expr, bool, error), list *[]expr.Expr) (bool, error) {
	var mapped []expr.Expr
	for i, old := range *list {
		next, replaced, err := child(old)
		if err != nil {
			return false, err
		}
		if replaced {
			if mapped == nil {
				mapped = append([]expr.Expr(nil), *list...)
			}
			mapped[i] = next
		}
	}
	if mapped == nil {
		return false, nil
	}
	*list = mapped
	return true, nil
}

// mapComparisonPairs maps the left and right operand of each row comparison pair
// and replaces *pairs with a copy at the first change.
func mapComparisonPairs(child func(expr.Expr) (expr.Expr, bool, error), pairs *[]ComparisonExpr) (bool, error) {
	var mapped []ComparisonExpr
	for i, pair := range *pairs {
		changed, err := mapSlots(child, &pair.Left, &pair.Right)
		if err != nil {
			return false, err
		}
		if changed {
			if mapped == nil {
				mapped = append([]ComparisonExpr(nil), *pairs...)
			}
			mapped[i] = pair
		}
	}
	if mapped == nil {
		return false, nil
	}
	*pairs = mapped
	return true, nil
}

// keepOriginal reports whether MapLexicalChildren returns the node it was given:
// after an error, or when no child changed and there is no info edit. Otherwise it
// applies the info edit to *own.
func keepOriginal(changed bool, err error, info func(expr.Info) expr.Info, own *expr.Info) bool {
	if err != nil || !changed && info == nil {
		return true
	}
	if info != nil {
		*own = info(*own)
	}
	return false
}
