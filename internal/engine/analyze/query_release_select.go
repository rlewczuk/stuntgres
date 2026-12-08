package analyze

import (
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

type releaseTarget struct {
	expression     expr.Expr
	root           *sqltype.NodeTreePayload
	number         int64
	explicitNumber bool
	name           string
	origin         uint32
	attribute      int64
	sortRef        uint64
	junk           bool
}

func freezeReleaseTargets(targets []releaseTarget) (*sqltype.NodeTreePayload, error) {
	nodes := make([]*sqltype.NodeTreePayload, len(targets))
	for i, target := range targets {
		root := target.root
		if root == nil {
			root = releaseExpression(target.expression)
		}
		if root == nil {
			return nil, fmt.Errorf("stuntgres: missing analyzed target metadata for %T", target.expression)
		}
		name := sqltype.NodeTreeNullToken()
		if target.name != "" {
			name = sqltype.NodeTreeToken(target.name)
		}
		number := int64(i + 1)
		if target.explicitNumber {
			number = target.number
		}
		var err error
		nodes[i], err = sqltype.NewNodeTreeNode(sqltype.NodeTreeTargetEntry, sqltype.NodeTreeChild(root), sqltype.NodeTreeInt(number), name, sqltype.NodeTreeUint(target.sortRef), sqltype.NodeTreeUint(uint64(target.origin)), sqltype.NodeTreeInt(target.attribute), sqltype.NodeTreeBool(target.junk))
		if err != nil {
			return nil, err
		}
	}
	return sqltype.NewNodeTreeList(nodes...)
}

func (b *Binder) releaseTarget(expression expr.Expr, name string) releaseTarget {
	target := releaseTarget{expression: expression, name: name}
	var origin ids.ObjectAddress
	switch column := expression.(type) {
	case plan.ColumnExpr:
		origin = column.Origin.Address
		if origin.ObjectID == 0 {
			origin = b.releaseColumnOrigin(column)
		}
	case plan.ReturningColumnExpr:
		origin = column.Origin.Address
	case plan.FieldExpr:
		if row, ok := column.Base.(plan.RowExpr); ok && row.WholeNames != nil {
			if _, isVar := column.ReleaseTree.VarCoordinates(); isVar {
				source := b.releaseTarget(row.Fields[column.Index], name)
				origin = ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: ids.OID(source.origin), SubID: int32(source.attribute)}
			}
		}
	case plan.SystemAttributeExpr:
		origin = column.Owner.Address
		origin.SubID = column.SubID
	case plan.RowExpr:
		if column.RuleSide != 0 && b.Target.RuleNamespace != nil {
			origin = b.Target.RuleNamespace.Ref.Address
		} else if column.ReturningWhole && b.Target.Relation != nil {
			origin = b.Target.Relation.Address()
		} else if column.WholeName != "" && column.ResultUsage().Type.ID() != 2249 {
			for _, field := range column.Fields {
				if c, ok := field.(plan.ColumnExpr); ok && c.Origin.Address.ObjectID != 0 {
					origin = c.Origin.Address
					origin.SubID = 0
					break
				}
			}
		}
	}
	target.origin, target.attribute = uint32(origin.ObjectID), int64(origin.SubID)
	return target
}

// A contextual set operand or INSERT producer can still have UNKNOWN targets.
// Retain only its pre-lowering fields until that consuming boundary decides
// which analyzed target type to publish. The executable query never owns this
// binder-private record.
type pendingReleaseSelect struct {
	fields  sqltype.NodeTreeQueryFields
	targets []releaseTarget
	grouped *sqltype.NodeTreeGroupedSubstitution // Nil without GROUP BY.
	failure error
}

func (p pendingReleaseSelect) freeze() (*sqltype.NodeTreePayload, error) {
	if p.failure != nil {
		return nil, p.failure
	}
	var err error
	p.fields.TargetList, err = freezeReleaseTargets(p.targets)
	if err != nil {
		return nil, err
	}
	return p.fields.Freeze()
}

func (b *Binder) publishReleaseSelect(query *plan.Query, capture *pendingReleaseSelect, contextual bool) error {
	if !contextual {
		var err error
		query.ReleaseTree, err = capture.freeze()
		return err
	}
	for _, target := range capture.targets {
		if _, unknown := target.expression.(plan.UnknownOutput); unknown {
			parent := b.parentReleaseState()
			if parent == nil {
				return fmt.Errorf("stuntgres: contextual analyzed SELECT has no consuming scope")
			}
			if parent.pending == nil {
				parent.pending = make(map[*plan.Query]pendingReleaseSelect)
			}
			parent.pending[query] = *capture
			return nil
		}
	}
	var err error
	query.ReleaseTree, err = capture.freeze()
	return err
}

func (b *Binder) resolveReleaseSelect(query *plan.Query, replacement []expr.Expr) error {
	s := b.releaseState()
	capture, ok := s.pending[query]
	if !ok {
		return nil
	}
	delete(s.pending, query)
	for i, target := range capture.targets {
		if unknown, ok := target.expression.(plan.UnknownOutput); ok {
			if replacement != nil {
				capture.targets[i].expression = replacement[i]
				continue
			}
			raw := unknown.Raw.(parser.LiteralExpr).Value
			root, err := sqltype.NewNodeTreeUnknownConst(b.Ctx, b.Type(sqltype.Unknown), raw.Text, raw.Kind == parser.NullValue)
			if err != nil {
				return err
			}
			capture.targets[i].root = root
		}
	}
	var err error
	query.ReleaseTree, err = capture.freeze()
	return err
}

func (b *Binder) captureSelectQuery(raw *parser.Select, projection []expr.Expr, names []string, keys []expr.Expr, order, distinctOn []plan.SortKey, having expr.Expr, bounds *plan.LimitNode, definitions []*plan.CTEDefinition) (*pendingReleaseSelect, error) {
	s := b.releaseState()
	if s.failure != nil {
		return nil, s.failure
	}
	q := sqltype.NodeTreeQueryFields{CommandType: 1, CanSetTag: true, LimitOption: 0, HasAggs: len(b.Grouping.Aggregates) != 0, HasWindowFuncs: len(b.Grouping.WindowCalls) != 0, HasTargetSRFs: b.Clause.QueryHasTargetSet, HasDistinctOn: len(distinctOn) != 0, HasRecursive: raw.WithRecursive, HasModifyingCTE: parser.HasModifyingCTE(raw), HasForUpdate: len(raw.Locking) != 0}
	q.CanSetTag, q.IsReturn = !b.cte.releaseBodies[raw], raw.RoutineReturn
	targets := make([]releaseTarget, len(projection))
	for i, expression := range projection {
		targets[i] = b.releaseTarget(expression, names[i])
		if raw.RoutineReturn {
			targets[i].name = ""
		}
		q.HasSubLinks = q.HasSubLinks || releaseHasSubLinks(expression)
	}
	q.HasSubLinks = q.HasSubLinks || s.hasSubLinks || releaseHasSubLinks(having)
	var err error
	q.SortClause, targets, err = b.releaseSortClause(order, targets)
	if err != nil {
		return nil, err
	}
	q.GroupClause, targets, err = b.releaseGroupClause(keys, targets, order...)
	if err != nil {
		return nil, err
	}
	if raw.Distinct != nil {
		q.DistinctClause, targets, err = b.releaseDistinctClause(distinctOn, projection, targets, order)
		if err != nil {
			return nil, err
		}
	}
	q.WindowClause, targets, err = b.releaseWindowClauses(targets)
	if err != nil {
		return nil, err
	}
	q.HavingQual, err = b.releaseQueryScalar(having)
	if err != nil {
		return nil, err
	}
	grouped, err := b.releaseGroupedTargets(&q, raw.GroupBy, keys, targets, having)
	if err != nil {
		return nil, err
	}
	q.RowMarks, err = b.releaseRowMarks(raw)
	if err != nil {
		return nil, err
	}
	q.RTable, q.RTEPermInfos, err = s.freezeRangeTable()
	if err != nil {
		return nil, err
	}
	from, err := b.releaseRuleFrom(s.fromItems[raw.From])
	if err != nil {
		return nil, err
	}
	q.JoinTree, err = releaseFromExpr(from, s.where)
	if err != nil {
		return nil, err
	}
	if err := b.releaseQueryBounds(&q, bounds); err != nil {
		return nil, err
	}
	q.CTEList, err = b.releaseCTEs(definitions)
	if err != nil {
		return nil, err
	}
	return &pendingReleaseSelect{fields: q, targets: targets, grouped: grouped, failure: s.unpublishable}, nil
}

func (b *Binder) releaseQueryBounds(q *sqltype.NodeTreeQueryFields, bounds *plan.LimitNode) error {
	if bounds == nil {
		return nil
	}
	var err error
	q.LimitOffset, err = b.releaseQueryScalar(bounds.Offset)
	if err != nil {
		return err
	}
	q.LimitCount, err = b.releaseQueryScalar(bounds.Count)
	if err != nil {
		return err
	}
	if bounds.WithTies {
		q.LimitOption = 1
	}
	q.HasSubLinks = q.HasSubLinks || releaseHasSubLinks(bounds.Offset) || releaseHasSubLinks(bounds.Count)
	return nil
}

func releaseRangeRef(index int) (*sqltype.NodeTreePayload, error) {
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeRangeTblRef, sqltype.NodeTreeInt(int64(index)))
}

func releaseFromExpr(items []*sqltype.NodeTreePayload, where *sqltype.NodeTreePayload) (*sqltype.NodeTreePayload, error) {
	list, err := sqltype.NewNodeTreeList(items...)
	if err != nil {
		return nil, err
	}
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeFromExpr, sqltype.NodeTreeChild(list), sqltype.NodeTreeChild(where))
}

func releaseHasSubLinks(expression expr.Expr) bool {
	found := false
	if expression == nil {
		return false
	}
	plan.WalkExpression(expression, func(e expr.Expr) {
		switch e.(type) {
		case plan.SubqueryExpr:
			found = true
		}
	})
	return found
}
