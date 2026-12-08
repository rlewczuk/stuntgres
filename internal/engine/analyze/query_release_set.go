package analyze

import (
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// A syntactically nested set without local clauses is part of the parent's
// SetOperationStmt, not a subquery RTE. Keep this binder-private topology until
// the parent assigns its own left-to-right range-table coordinates.
type queryReleaseSet struct {
	op                                int64
	all                               bool
	left, right                       *queryReleaseSet
	query                             *sqltype.NodeTreePayload
	names                             []string
	types, mods, collations, grouping *sqltype.NodeTreePayload
}

func (s *queryReleaseSet) freeze(state *queryReleaseState) (*sqltype.NodeTreePayload, int, error) {
	if s.op == 0 {
		if s.query == nil {
			return nil, 0, fmt.Errorf("stuntgres: missing analyzed set operand")
		}
		index := len(state.rtable) + 1
		alias := fmt.Sprintf("*SELECT* %d", index)
		state.appendRTE(&queryReleaseRTE{kind: sqltype.NodeTreeSubqueryRTE, name: alias, alias: alias, columns: s.names, subquery: s.query}, nil)
		ref, err := releaseRangeRef(index)
		return ref, index, err
	}
	left, first, err := s.left.freeze(state)
	if err != nil {
		return nil, 0, err
	}
	right, _, err := s.right.freeze(state)
	if err != nil {
		return nil, 0, err
	}
	node, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeSetOperationStmt,
		sqltype.NodeTreeInt(s.op), sqltype.NodeTreeBool(s.all), sqltype.NodeTreeChild(left), sqltype.NodeTreeChild(right), sqltype.NodeTreeChild(s.types), sqltype.NodeTreeChild(s.mods), sqltype.NodeTreeChild(s.collations), sqltype.NodeTreeChild(s.grouping))
	return node, first, err
}

func (b *Binder) captureSetQuery(raw *parser.Select, n *plan.SetNode, query, left, right *plan.Query, leftNames []string, projection []expr.Expr, order []plan.SortKey, bounds *plan.LimitNode, definitions []*plan.CTEDefinition) error {
	state := b.releaseState()
	operand := func(query *plan.Query, names []string) *queryReleaseSet {
		if set := state.sets[query]; set != nil {
			delete(state.sets, query)
			return set
		}
		if names == nil {
			schema := query.Root.Schema()
			names = make([]string, len(schema))
			for i, column := range schema {
				names[i] = column.Name
			}
		}
		return &queryReleaseSet{query: query.ReleaseTree, names: names}
	}
	set := &queryReleaseSet{all: n.All, left: operand(left, leftNames), right: operand(right, nil)}
	switch n.Operation {
	case "union":
		set.op = 1
	case "intersect":
		set.op = 2
	case "except":
		set.op = 3
	default:
		return fmt.Errorf("stuntgres: invalid analyzed set operator %q", n.Operation)
	}
	width := len(n.QuerySchema)
	types := make([]*sqltype.Descriptor, width)
	mods := make([]int32, width)
	collations := make([]uint32, width)
	var groups []*sqltype.NodeTreePayload
	for i, column := range n.QuerySchema {
		types[i], mods[i], collations[i] = column.Usage.Type, column.Usage.Typmod, column.Usage.Collation.ID
		if n.Grouping != nil {
			group, err := b.releaseSortGroup(projection[i], 0, false, false)
			if err != nil {
				return err
			}
			groups = append(groups, group)
		}
	}
	var err error
	set.types, err = sqltype.NewNodeTreeTypeList(types...)
	if err != nil {
		return err
	}
	set.mods, set.collations = sqltype.NewNodeTreeIntList(mods...), sqltype.NewNodeTreeOidList(collations...)
	set.grouping, err = sqltype.NewNodeTreeList(groups...)
	if err != nil {
		return err
	}
	q := sqltype.NodeTreeQueryFields{CommandType: 1, CanSetTag: !b.cte.releaseBodies[raw], HasRecursive: raw.WithRecursive, HasModifyingCTE: parser.HasModifyingCTE(raw)}
	var first int
	q.SetOperations, first, err = set.freeze(state)
	if err != nil {
		return err
	}
	firstNames := state.rtable[first-1].columns
	targets := make([]releaseTarget, width)
	for i, column := range n.QuerySchema {
		att := i + 1
		root, err := QueryVarTree(QueryVar{VarNo: first, AttNo: att, VarNoSyn: first, AttNoSyn: att}, 0, column.Usage)
		if err != nil {
			return err
		}
		targets[i] = releaseTarget{expression: projection[i], root: root, name: firstNames[i]}
	}
	q.SortClause, targets, err = b.releaseSortClause(order, targets)
	if err != nil {
		return err
	}
	if state.failure != nil {
		return state.failure
	}
	if state.unpublishable != nil {
		return state.unpublishable
	}
	q.TargetList, err = freezeReleaseTargets(targets)
	if err != nil {
		return err
	}
	q.RTable, q.RTEPermInfos, err = state.freezeRangeTable()
	if err != nil {
		return err
	}
	q.JoinTree, err = releaseFromExpr(nil, nil)
	if err != nil {
		return err
	}
	q.CTEList, err = b.releaseCTEs(definitions)
	if err != nil {
		return err
	}
	if err := b.releaseQueryBounds(&q, bounds); err != nil {
		return err
	}
	query.ReleaseTree, err = q.Freeze()
	if err != nil {
		return err
	}
	if raw.With == nil && raw.Order == nil && raw.Bounds == nil && !b.cte.releaseBodies[raw] {
		if parent := b.parentReleaseState(); parent != nil {
			if parent.sets == nil {
				parent.sets = make(map[*plan.Query]*queryReleaseSet)
			}
			parent.sets[query] = set
		}
	}
	return nil
}
