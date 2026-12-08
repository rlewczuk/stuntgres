package analyze

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func releaseValuesRTE(schema []catalog.Column, rows [][]*sqltype.NodeTreePayload) (*queryReleaseRTE, error) {
	var err error
	lists := make([]*sqltype.NodeTreePayload, len(rows))
	for i, row := range rows {
		lists[i], err = sqltype.NewNodeTreeList(row...)
		if err != nil {
			return nil, err
		}
	}
	values, err := sqltype.NewNodeTreeList(lists...)
	if err != nil {
		return nil, err
	}
	rte := &queryReleaseRTE{kind: sqltype.NodeTreeValuesRTE, name: "*VALUES*", inFrom: true, values: values}
	for _, column := range schema {
		rte.columns = append(rte.columns, column.Name)
		rte.coltypes = append(rte.coltypes, column.Usage.Type)
		rte.coltypmods = append(rte.coltypmods, column.Usage.Typmod)
		rte.colcollations = append(rte.colcollations, column.Usage.Collation.ID)
	}
	return rte, nil
}

func (b *Binder) prepareReleaseValues(namespace *QueryNamespace, rows [][]expr.Expr, projection []expr.Expr) (int, error) {
	nodes := make([][]*sqltype.NodeTreePayload, len(rows))
	s := b.releaseState()
	for i, row := range rows {
		nodes[i] = make([]*sqltype.NodeTreePayload, len(row))
		for j, cell := range row {
			nodes[i][j] = releaseExpression(cell)
			if nodes[i][j] == nil {
				return 0, fmt.Errorf("stuntgres: missing analyzed VALUES cell metadata for %T", cell)
			}
			s.hasSubLinks = s.hasSubLinks || releaseHasSubLinks(cell)
		}
	}
	rte, err := releaseValuesRTE(namespace.Frame, nodes)
	if err != nil {
		return 0, err
	}
	index := s.appendRTE(rte, namespace.Columns)
	for i, expression := range projection {
		column := expression.(plan.ColumnExpr)
		column.Info.ReleaseTree, err = QueryVarTree(namespace.Columns[i].ReleaseVar, 0, column.ResultUsage())
		if err != nil {
			return 0, err
		}
		projection[i] = column
	}
	return index, nil
}

func (b *Binder) captureValuesQuery(raw *parser.Select, names []string, projection []expr.Expr, index int, order []plan.SortKey, bounds *plan.LimitNode, definitions []*plan.CTEDefinition) (*sqltype.NodeTreePayload, error) {
	s := b.releaseState()
	if s.failure != nil {
		return nil, s.failure
	}
	q := sqltype.NodeTreeQueryFields{CommandType: 1, CanSetTag: !b.cte.releaseBodies[raw], HasSubLinks: s.hasSubLinks}
	if raw != nil {
		q.HasRecursive, q.HasModifyingCTE = raw.WithRecursive, parser.HasModifyingCTE(raw)
	}
	if err := b.releaseQueryBounds(&q, bounds); err != nil {
		return nil, err
	}
	targets := make([]releaseTarget, len(projection))
	for i, column := range projection {
		targets[i] = releaseTarget{expression: column, name: names[i]}
	}
	var err error
	q.SortClause, targets, err = b.releaseSortClause(order, targets)
	if err != nil {
		return nil, err
	}
	q.TargetList, err = freezeReleaseTargets(targets)
	if err != nil {
		return nil, err
	}
	q.RTable, q.RTEPermInfos, err = s.freezeRangeTable()
	if err != nil {
		return nil, err
	}
	ref, err := releaseRangeRef(index)
	if err != nil {
		return nil, err
	}
	q.JoinTree, err = releaseFromExpr([]*sqltype.NodeTreePayload{ref}, nil)
	if err != nil {
		return nil, err
	}
	q.CTEList, err = b.releaseCTEs(definitions)
	if err != nil {
		return nil, err
	}
	return q.Freeze()
}
