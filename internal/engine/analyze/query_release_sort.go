package analyze

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

func (b *Binder) releaseSortGroup(expression expr.Expr, reference uint64, desc, nullsFirst bool) (*sqltype.NodeTreePayload, error) {
	op, sort, err := b.releaseSortOperators(expression.ResultUsage(), desc)
	if err != nil {
		return nil, err
	}
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeSortGroupClause, sqltype.NodeTreeUint(reference), sqltype.NodeTreeUint(uint64(op.Address().ObjectID)), sqltype.NodeTreeUint(uint64(sort)), sqltype.NodeTreeBool(desc), sqltype.NodeTreeBool(nullsFirst), sqltype.NodeTreeBool(op.Hash))
}

func (b *Binder) releaseSortOperators(usage sqltype.Usage, desc bool) (*catalog.Operator, ids.OID, error) {
	view := b.BindingCatalog()
	provider, _ := sqltype.BindOrdering(usage)
	class, ok := view.OperatorClass(ids.OID(provider.DefaultBtreeOpclass()))
	if !ok {
		selected, found, err := view.DefaultIndexClass(403, usage.Type)
		if err != nil {
			return nil, 0, err
		}
		if found {
			class, ok = view.OperatorClass(ids.OID(selected.OID()))
		}
	}
	var eq, sort ids.OID
	if base := usage.Type.BaseType(); !ok && (base.IsComposite() || base.ID() == 2249) {
		// Every row type sorts through the released record operators.
		eq, sort = 2988, 2990
		if desc {
			sort = 2991
		}
	}
	if ok {
		equality, found := view.FamilyOperator(class.Family, class.InputType, class.InputType, 3, 's')
		if found {
			eq = equality.Operator
		}
		strategy := int16(1)
		if desc {
			strategy = 5
		}
		ordering, found := view.FamilyOperator(class.Family, class.InputType, class.InputType, strategy, 's')
		if found {
			sort = ordering.Operator
		}
	}
	if eq == 0 {
		selected, found, err := view.DefaultIndexClass(405, usage.Type)
		if err != nil {
			return nil, 0, err
		}
		if found {
			equality, ok := view.FamilyOperator(ids.OID(selected.FamilyOID()), ids.OID(selected.InputOID()), ids.OID(selected.InputOID()), 1, 's')
			if ok {
				eq = equality.Operator
			}
		}
	}
	op, ok := view.Operator(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: eq})
	if !ok {
		// Analysis of the executable clause rejects this type; its diagnostic
		// comes first.
		s := b.releaseState()
		if s.unpublishable == nil {
			s.unpublishable = fmt.Errorf("stuntgres: missing captured sort equality operator for %s", usage.Type.DiagnosticName())
		}
		return &catalog.Operator{}, 0, nil
	}
	if hash := op.Hash && b.releaseHashable(usage.Type); hash != op.Hash {
		copy := *op
		copy.Hash = hash
		op = &copy
	}
	return op, sort, nil
}

// releaseHashable follows op_hashjoinable: equality of arrays and rows hashes
// only if their members do, and an anonymous row never does.
func (b *Binder) releaseHashable(typ *sqltype.Descriptor) bool {
	base := typ.BaseType()
	member := func(u sqltype.Usage) bool {
		if u.Type == nil {
			return false
		}
		op, _, err := b.releaseSortOperators(u, false)
		return err == nil && op.Hash
	}
	switch {
	case base.ID() == 2249:
		return false
	case base.IsArray():
		return member(base.Element().Usage())
	case base.IsComposite():
		for i := range base.CompositeLen() {
			if !member(base.CompositeMember(i).Usage) {
				return false
			}
		}
	}
	return true
}

func (b *Binder) releaseSortTarget(expression expr.Expr, ordinal int, targets []releaseTarget) (int, []releaseTarget) {
	index := ordinal - 1
	if index < 0 {
		for i := range targets {
			if b.SameGroupExpression(expression, targets[i].expression) {
				index = i
				break
			}
		}
	}
	if index < 0 {
		index = len(targets)
		targets = append(targets, releaseTarget{expression: expression, junk: true})
	}
	if targets[index].sortRef == 0 {
		var highest uint64
		for _, target := range targets {
			if target.sortRef > highest {
				highest = target.sortRef
			}
		}
		targets[index].sortRef = highest + 1
	}
	return index, targets
}

func (b *Binder) releaseSortClause(keys []plan.SortKey, targets []releaseTarget) (*sqltype.NodeTreePayload, []releaseTarget, error) {
	var clauses []*sqltype.NodeTreePayload
	seen := make(map[uint64]bool)
	for _, key := range keys {
		var index int
		index, targets = b.releaseSortTarget(key.Expression, key.OutputOrdinal, targets)
		ref := targets[index].sortRef
		if seen[ref] {
			continue
		}
		clause, err := b.releaseSortGroup(key.Expression, ref, key.Desc, key.NullsFirst)
		if err != nil {
			return nil, targets, err
		}
		clauses = append(clauses, clause)
		seen[ref] = true
	}
	list, err := sqltype.NewNodeTreeList(clauses...)
	return list, targets, err
}

func (b *Binder) releaseGroupClause(keys []expr.Expr, targets []releaseTarget, order ...plan.SortKey) (*sqltype.NodeTreePayload, []releaseTarget, error) {
	var clauses []*sqltype.NodeTreePayload
	for _, key := range keys {
		var index int
		index, targets = b.releaseSortTarget(key, 0, targets)
		var desc, nullsFirst bool
		for _, ordered := range order {
			if ordered.OutputOrdinal == index+1 || b.SameGroupExpression(key, ordered.Expression) {
				desc, nullsFirst = ordered.Desc, ordered.NullsFirst
				break
			}
		}
		clause, err := b.releaseSortGroup(key, targets[index].sortRef, desc, nullsFirst)
		if err != nil {
			return nil, targets, err
		}
		clauses = append(clauses, clause)
	}
	list, err := sqltype.NewNodeTreeList(clauses...)
	return list, targets, err
}

func (b *Binder) releaseDistinctClause(on []plan.SortKey, projection []expr.Expr, targets []releaseTarget, order []plan.SortKey) (*sqltype.NodeTreePayload, []releaseTarget, error) {
	keys := make([]plan.SortKey, 0, len(projection)+len(order))
	for _, ordered := range order {
		if len(on) == 0 {
			keys = append(keys, ordered)
			continue
		}
		for _, key := range on {
			if key.OutputOrdinal > 0 && key.OutputOrdinal == ordered.OutputOrdinal || b.SameGroupExpression(key.Expression, ordered.Expression) {
				keys = append(keys, ordered)
				break
			}
		}
	}
	if len(on) != 0 {
		keys = append(keys, on...)
	} else {
		for i, e := range projection {
			keys = append(keys, plan.SortKey{Expression: e, OutputOrdinal: i + 1})
		}
	}
	return b.releaseSortClause(keys, targets)
}
