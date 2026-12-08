package analyze

import (
	"fmt"
	"slices"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

type queryReleaseJoin struct {
	kind                                 int64
	natural                              bool
	left, right, using, usingAlias, qual *sqltype.NodeTreePayload
	index                                int
}

func (j *queryReleaseJoin) freeze(alias *sqltype.NodeTreePayload) (*sqltype.NodeTreePayload, error) {
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeJoinExpr,
		sqltype.NodeTreeInt(j.kind), sqltype.NodeTreeBool(j.natural), sqltype.NodeTreeChild(j.left), sqltype.NodeTreeChild(j.right),
		sqltype.NodeTreeChild(j.using), sqltype.NodeTreeChild(j.usingAlias), sqltype.NodeTreeChild(j.qual),
		sqltype.NodeTreeChild(alias), sqltype.NodeTreeInt(int64(j.index)))
}
func releaseJoinKind(kind parser.JoinKind) int64 {
	switch kind {
	case parser.JoinLeft:
		return 1
	case parser.JoinFull:
		return 2
	case parser.JoinRight:
		return 3
	default:
		return 0
	}
}

func (b *Binder) captureReleaseJoin(raw *parser.JoinReference, join *plan.JoinNode, ns *QueryNamespace, inputs [2][]QueryColumn, keys []parser.Identifier, equalities []expr.Expr) error {
	s := b.releaseState()
	if raw.Comma {
		s.fromItems[raw] = append(append([]*sqltype.NodeTreePayload(nil), s.fromItems[raw.Left]...), s.fromItems[raw.Right]...)
		return nil
	}
	index := len(s.rtable) + 1
	nulling := func(c QueryColumn) QueryVar {
		v := c.ReleaseVar
		nullable := c.Slot < join.LeftWidth+join.RightWidth && (raw.Kind == parser.JoinFull ||
			raw.Kind == parser.JoinLeft && c.Slot >= join.LeftWidth || raw.Kind == parser.JoinRight && c.Slot < join.LeftWidth)
		if nullable {
			v.NullingRels = append(append([]uint32(nil), v.NullingRels...), uint32(index))
		}
		return v
	}
	for i, c := range ns.Columns {
		ns.Columns[i].ReleaseVar = nulling(c)
	}
	for i := range ns.Qualifiers {
		for j, c := range ns.Qualifiers[i].Columns {
			ns.Qualifiers[i].Columns[j].ReleaseVar = nulling(c)
		}
	}
	rte := &queryReleaseRTE{kind: sqltype.NodeTreeJoinRTE, name: "unnamed_join", columns: releaseColumnNames(ns.Columns), inFrom: true, joinType: releaseJoinKind(raw.Kind), joinMerged: int64(len(keys))}
	aliases := make([]*sqltype.NodeTreePayload, len(ns.Columns))
	for i, c := range ns.Columns {
		var err error
		if c.ReleaseVar.VarNo != 0 {
			aliases[i], err = s.columnVar(c.ReleaseVar, c.Descriptor.Usage)
		} else if c.Slot >= join.LeftWidth+join.RightWidth && i < len(keys) {
			l, _ := usingQueryColumn(inputs[0], keys[i].Text, "left")
			r, _ := usingQueryColumn(inputs[1], keys[i].Text, "right")
			aliases[i], err = b.releaseJoinMerge(join.Merges[c.Slot-join.LeftWidth-join.RightWidth], l, r, nulling(l), nulling(r))
			att := i + 1
			ns.Columns[i].ReleaseVar = QueryVar{VarNo: index, AttNo: att, VarNoSyn: index, AttNoSyn: att}
		}
		if err != nil {
			return err
		}
		if aliases[i] == nil {
			return fmt.Errorf("stuntgres: missing analyzed JOIN output %d", i+1)
		}
	}
	for i := range ns.Qualifiers {
		q := &ns.Qualifiers[i]
		if raw.UsingAlias != nil && q.Name == raw.UsingAlias.Text && q.ExcludeColumnDiagnostics {
			q.ReleaseVarNo, q.Columns = index, ns.Columns[:len(keys)]
		}
	}
	var err error
	rte.joinVars, err = sqltype.NewNodeTreeList(aliases...)
	if err != nil {
		return err
	}
	rte.joinLeft = s.releaseJoinColumns(raw.Left, inputs[0], keys)
	rte.joinRight = s.releaseJoinColumns(raw.Right, inputs[1], keys)
	using := make([]string, len(keys))
	for i, key := range keys {
		using[i] = key.Text
	}
	if raw.UsingAlias != nil {
		rte.joinUsingAlias, err = releaseAlias(raw.UsingAlias.Text, using)
		if err != nil {
			return err
		}
	}
	usingList, err := releaseStrings(using)
	if err != nil {
		return err
	}
	qual, err := b.releaseJoinQual(join.Predicate, equalities)
	if err != nil {
		return err
	}
	left, right := s.fromItems[raw.Left], s.fromItems[raw.Right]
	if len(left) != 1 || len(right) != 1 {
		return fmt.Errorf("stuntgres: missing analyzed JOIN operand")
	}
	rte.join = &queryReleaseJoin{kind: rte.joinType, natural: raw.Natural, left: left[0], right: right[0], using: usingList, usingAlias: rte.joinUsingAlias, qual: qual, index: index}
	node, err := rte.join.freeze(nil)
	if err != nil {
		return err
	}
	s.rtable = append(s.rtable, rte)
	s.indexes[raw], s.fromItems[raw] = index, []*sqltype.NodeTreePayload{node}
	return nil
}

func (b *Binder) releaseJoinQual(predicate expr.Expr, equalities []expr.Expr) (*sqltype.NodeTreePayload, error) {
	if len(equalities) < 2 {
		return b.releaseQueryScalar(predicate)
	}
	items := make([]*sqltype.NodeTreePayload, len(equalities))
	for i, equality := range equalities {
		var err error
		items[i], err = b.releaseQueryScalar(equality)
		if err != nil {
			return nil, err
		}
	}
	list, err := sqltype.NewNodeTreeList(items...)
	if err != nil {
		return nil, err
	}
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeBoolExpr, sqltype.NodeTreeBoolOperator(0), sqltype.NodeTreeChild(list), sqltype.NodeTreeLocation())
}

func (s *queryReleaseState) releaseJoinColumns(item parser.FromItem, columns []QueryColumn, keys []parser.Identifier) []int32 {
	numbers := make([]int32, 0, len(columns))
	used := make([]int32, 0, len(keys))
	appendColumn := func(i int) {
		number := int32(i + 1)
		if rti := s.indexes[item]; rti != 0 && s.rtable[rti-1].relation != nil {
			number = int32(columns[i].ReleaseVar.AttNo)
		}
		numbers = append(numbers, number)
	}
	for _, key := range keys {
		for i, c := range columns {
			if c.Descriptor.Name == key.Text {
				appendColumn(i)
				used = append(used, int32(i))
				break
			}
		}
	}
	for i := range columns {
		if !slices.Contains(used, int32(i)) {
			appendColumn(i)
		}
	}
	return numbers
}

func (b *Binder) releaseJoinMerge(merge expr.Expr, l, r QueryColumn, left, right QueryVar) (*sqltype.NodeTreePayload, error) {
	if coalesce, ok := merge.(plan.ConditionalExpr); ok && coalesce.Kind == parser.Coalesce {
		children := make([]*sqltype.NodeTreePayload, 2)
		for i, c := range [2]QueryColumn{l, r} {
			v, err := b.releaseState().columnVar([2]QueryVar{left, right}[i], c.Descriptor.Usage)
			if err != nil {
				return nil, err
			}
			children[i], err = b.releaseAssignmentCoercion(coalesce.Args[i], c.Descriptor.Usage, v)
			if err != nil {
				return nil, err
			}
		}
		list, err := sqltype.NewNodeTreeList(children...)
		if err != nil {
			return nil, err
		}
		u := merge.ResultUsage()
		return sqltype.NewNodeTreeNode(sqltype.NodeTreeCoalesceExpr, sqltype.NodeTreeType(u.Type), sqltype.NodeTreeUint(uint64(u.Collation.ID)), sqltype.NodeTreeChild(list), sqltype.NodeTreeLocation())
	}
	for e := merge; e != nil; {
		switch n := e.(type) {
		case plan.CoercionExpr:
			e = n.Child
		case plan.DatumCastExpr:
			e = n.Child
		case plan.ColumnExpr:
			source, v := l, left
			if n.Slot == r.Slot {
				source, v = r, right
			}
			root, err := b.releaseState().columnVar(v, source.Descriptor.Usage)
			if err != nil {
				return nil, err
			}
			return b.releaseAssignmentCoercion(merge, source.Descriptor.Usage, root)
		default:
			return nil, fmt.Errorf("stuntgres: missing analyzed JOIN merge input for %T", e)
		}
	}
	return nil, fmt.Errorf("stuntgres: missing analyzed JOIN merge input")
}
