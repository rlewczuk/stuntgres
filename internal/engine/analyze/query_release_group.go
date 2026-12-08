package analyze

import (
	"fmt"
	"slices"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func releaseGroupingSets(items []AnalyzedGroupItem, refs []int32) (*sqltype.NodeTreePayload, error) {
	var build func(AnalyzedGroupItem) (*sqltype.NodeTreePayload, error)
	build = func(item AnalyzedGroupItem) (*sqltype.NodeTreePayload, error) {
		kind := int64(0)
		var content *sqltype.NodeTreePayload
		switch item.Kind {
		case parser.GroupExpression:
			kind, content = 1, sqltype.NewNodeTreeIntList(refs[item.Key])
		case parser.GroupList:
			kind = 1
			indices := make([]int32, len(item.Items))
			for i, child := range item.Items {
				indices[i] = refs[child.Key]
			}
			content = sqltype.NewNodeTreeIntList(indices...)
		case parser.GroupRollup, parser.GroupCube, parser.GroupSets:
			kind = 2
			if item.Kind == parser.GroupCube {
				kind = 3
			}
			if item.Kind == parser.GroupSets {
				kind = 4
			}
			children := make([]*sqltype.NodeTreePayload, 0, len(item.Items))
			for _, child := range item.Items {
				node, err := build(child)
				if err != nil {
					return nil, err
				}
				children = append(children, node)
			}
			var err error
			content, err = sqltype.NewNodeTreeList(children...)
			if err != nil {
				return nil, err
			}
		}
		return sqltype.NewNodeTreeNode(sqltype.NodeTreeGroupingSet, sqltype.NodeTreeInt(kind), sqltype.NodeTreeChild(content), sqltype.NodeTreeLocation())
	}
	var sets []*sqltype.NodeTreePayload
	for _, item := range items {
		node, err := build(item)
		if err != nil {
			return nil, err
		}
		sets = append(sets, node)
	}
	return sqltype.NewNodeTreeList(sets...)
}

// releaseGroupedTargets completes the target list, GROUP BY and HAVING of a
// grouped or aggregated query.
func (b *Binder) releaseGroupedTargets(q *sqltype.NodeTreeQueryFields, raw *parser.GroupClause, keys []expr.Expr, targets []releaseTarget, having expr.Expr) (*sqltype.NodeTreeGroupedSubstitution, error) {
	if raw == nil && !q.HasAggs && having == nil {
		return nil, nil
	}
	state := b.releaseState()
	flatten := func(root *sqltype.NodeTreePayload) (*sqltype.NodeTreePayload, error) {
		return sqltype.FlattenNodeTreeJoinAliases(root, state.joinAlias)
	}
	var err error
	for i, target := range targets {
		if target.root == nil {
			target.root = releaseExpression(target.expression)
		}
		if targets[i].root, err = flatten(target.root); err != nil {
			return nil, err
		}
	}
	if q.HavingQual, err = flatten(q.HavingQual); err != nil {
		return nil, err
	}
	if raw == nil {
		return nil, nil
	}
	q.GroupDistinct = raw.Distinct
	refs := make([]int32, len(keys))
	var names []string
	var children []*sqltype.NodeTreePayload
	for i, key := range keys {
		for _, target := range targets {
			if b.SameGroupExpression(key, target.expression) {
				refs[i] = int32(target.sortRef)
				name := target.name
				if name == "" {
					name = "?column?"
				}
				names = append(names, name)
				break
			}
		}
		root := releaseExpression(key)
		if root == nil || refs[i] == 0 {
			return nil, fmt.Errorf("stuntgres: missing analyzed grouping key")
		}
		children = append(children, root)
	}
	sets := b.Grouping.GroupSets
	groupingSyntax := slices.ContainsFunc(state.groupItems, func(item AnalyzedGroupItem) bool {
		return item.Kind != parser.GroupExpression && item.Kind != parser.GroupList
	})
	if groupingSyntax && (len(sets) != 1 || len(keys) == 0) {
		q.GroupingSets, err = releaseGroupingSets(state.groupItems, refs)
		if err != nil {
			return nil, err
		}
	}
	replacement := make([]*sqltype.NodeTreePayload, len(keys))
	if len(keys) != 0 {
		list, err := sqltype.NewNodeTreeList(children...)
		if err != nil {
			return nil, err
		}
		rti := state.appendRTE(&queryReleaseRTE{kind: sqltype.NodeTreeGroupRTE, name: "*GROUP*", columns: names, groupExprs: list}, nil)
		q.HasGroupRTE = true
		for i, key := range keys {
			att := i + 1
			v := QueryVar{VarNo: rti, AttNo: att, VarNoSyn: rti, AttNoSyn: att}
			for _, set := range sets {
				if !slices.Contains(set, i) {
					v.NullingRels = []uint32{uint32(rti)}
					break
				}
			}
			replacement[i], err = QueryVarTree(v, 0, key.ResultUsage())
			if err != nil {
				return nil, err
			}
		}
	}
	// The GROUP entry keeps the aliases of its input; only matching looks through them.
	for i, root := range children {
		if children[i], err = flatten(root); err != nil {
			return nil, err
		}
	}
	grouped, err := sqltype.NewNodeTreeGroupedSubstitution(children, replacement, refs)
	if err != nil {
		return nil, err
	}
	for i := range targets {
		if targets[i].root, err = grouped.Apply(targets[i].root); err != nil {
			return nil, err
		}
	}
	if q.HavingQual, err = grouped.Apply(q.HavingQual); err != nil {
		return nil, err
	}
	q.HasAggs = q.HasAggs || grouped.Grouping()
	return grouped, nil
}

// joinAlias is the expression that a join's range-table entry gives a column.
func (s *queryReleaseState) joinAlias(varno, varattno int32) *sqltype.NodeTreePayload {
	if varno < 1 || int(varno) > len(s.rtable) || s.rtable[varno-1].kind != sqltype.NodeTreeJoinRTE {
		return nil
	}
	return s.rtable[varno-1].joinVars.ListChild(int(varattno) - 1)
}

// releaseConstraintDeps orders the proved primary keys as released analysis
// meets their dependent columns.
func (b *Binder) releaseConstraintDeps(proofs []plan.GroupDependency, ungrouped []int32) *sqltype.NodeTreePayload {
	position := func(proof plan.GroupDependency) int {
		for _, column := range b.Query.Namespace.Columns {
			if column.Leaf == proof.Occurrence {
				if at := slices.Index(ungrouped, int32(column.ReleaseVar.VarNo)); at >= 0 {
					return at
				}
			}
		}
		return len(ungrouped)
	}
	ordered := slices.Clone(proofs)
	slices.SortStableFunc(ordered, func(a, b plan.GroupDependency) int { return position(a) - position(b) })
	constraints := make([]uint32, len(ordered))
	for i, proof := range ordered {
		constraints[i] = uint32(proof.Constraint.ObjectID)
	}
	return sqltype.NewNodeTreeOidList(constraints...)
}
