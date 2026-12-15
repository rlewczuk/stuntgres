package analyze

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func releaseExpression(e expr.Expr) *sqltype.NodeTreePayload {
	return plan.ExpressionNodeTree(e)
}

func releaseColumnNames(columns []QueryColumn) []string {
	names := make([]string, len(columns))
	for i, column := range columns {
		names[i] = column.Descriptor.Name
	}
	return names
}

// captureReleaseFrom runs at the successful FROM decision boundary. It retains
// selected identities and namespace coordinates before a parent rebases slots.
func (b *Binder) captureReleaseFrom(raw parser.FromItem, root plan.Node, ns *QueryNamespace, definitions []parser.FunctionColumnDefinition) error {
	if !b.capturesReleaseQuery() || raw == nil {
		return nil
	}
	s := b.releaseState()
	if s.fromItems == nil {
		s.fromItems = make(map[parser.FromItem][]*sqltype.NodeTreePayload)
		s.indexes = make(map[parser.FromItem]int)
	}
	if alias, ok := raw.(*parser.AliasReference); ok {
		index := s.indexes[alias.Input]
		if index == 0 {
			return nil
		}
		rte := s.rtable[index-1]
		if alias.Name.Text == "" {
			s.indexes[raw], s.fromItems[raw] = index, s.fromItems[alias.Input]
			return nil
		}
		rte.name, rte.alias = alias.Name.Text, alias.Name.Text
		rte.columns = releaseColumnNames(ns.Columns)
		rte.aliasColumns = make([]string, 0, len(alias.Columns))
		for _, name := range alias.Columns {
			rte.aliasColumns = append(rte.aliasColumns, name.Text)
		}
		if rte.relation != nil {
			rte.columns = releaseRelationNames(rte.relation, rte.columns)
			if len(rte.aliasColumns) != 0 {
				last := int(rte.relation.Attributes[len(rte.aliasColumns)-1])
				rte.aliasColumns = rte.columns[:last]
			}
		}
		for i := range ns.Qualifiers {
			ns.Qualifiers[i].ReleaseVarNo = index
		}
		if rte.join != nil {
			name, err := releaseAlias(rte.alias, rte.aliasColumns)
			if err != nil {
				return err
			}
			node, err := rte.join.freeze(name)
			if err != nil {
				return err
			}
			for i := range ns.Columns {
				ns.Columns[i].ReleaseVar.VarNoSyn, ns.Columns[i].ReleaseVar.AttNoSyn = index, i+1
			}
			s.indexes[raw], s.fromItems[raw] = index, []*sqltype.NodeTreePayload{node}
			return nil
		}
		s.indexes[raw], s.fromItems[raw] = index, s.fromItems[alias.Input]
		return nil
	}
	if _, join := raw.(*parser.JoinReference); join {
		return nil
	} // Published with its analyzed inputs, before leaving BindFrom.
	rte := &queryReleaseRTE{columns: releaseColumnNames(ns.Columns), inFrom: true}
	switch n := raw.(type) {
	case *parser.TableReference:
		if named, ok := root.(*plan.NamedRelationScanNode); ok {
			// Freezing rejects a definition that reads a transition table, so its
			// query is never published. An entry without functions only keeps
			// the range-table numbering until that diagnostic.
			rte.kind, rte.name = sqltype.NodeTreeFunctionRTE, named.Name
			break
		}
		var cte *plan.CTEDefinition
		switch node := root.(type) {
		case *plan.DerivedNode:
			cte = node.CTE
		case *plan.WorktableScanNode:
			cte = node.CTE
		}
		if cte != nil {
			rte.kind, rte.name, rte.cteName, rte.cte = sqltype.NodeTreeCTERTE, cte.Name, cte.Name, cte
			rte.selfReference = cte.Recursive && cte.Query == nil
			if rte.selfReference {
				b.releaseCTESelf(cte)
			}
			rte.cteLevel = b.releaseCTELevel(b.cte.releaseOwners[cte])
		} else {
			q := ns.Qualifiers[0]
			rte.kind, rte.ref, rte.name, rte.table = sqltype.NodeTreeRelationRTE, q.Ref, q.Name, n
			relation, ok := b.authorityRelation(b.Query.Auth, q.Ref.Address)
			if !ok {
				return fmt.Errorf("stuntgres: missing analyzed relation %q", q.Name)
			}
			rte.relation = relation
			rte.columns = releaseRelationNames(rte.relation, rte.columns)
			rte.inh, rte.lockMode, rte.permission = !n.Only, 1, releaseSelectPerm
			if source, ok := root.(*plan.SourceNode); ok && source.Sample != nil {
				arguments, err := sqltype.NewNodeTreeList(releaseExpression(source.Sample.Argument))
				if err != nil {
					return err
				}
				var repeatable *sqltype.NodeTreePayload
				if source.Sample.Seed != nil {
					repeatable = releaseExpression(source.Sample.Seed)
				}
				rte.sample, err = sqltype.NewNodeTreeNode(sqltype.NodeTreeTableSampleClause,
					sqltype.NodeTreeUint(uint64(source.Sample.Handler.Address.ObjectID)), sqltype.NodeTreeChild(arguments), sqltype.NodeTreeChild(repeatable))
				if err != nil {
					return err
				}
			}
		}
	case *parser.DerivedQuery:
		rte.kind, rte.name, rte.subquery = sqltype.NodeTreeSubqueryRTE, "unnamed_subquery", root.(*plan.DerivedNode).Query.ReleaseTree
		rte.lateral = n.Lateral
	case *parser.ValuesQuery:
		_, derived := root.(*plan.DerivedNode)
		if _, ok := root.(*plan.ProjectNode); !ok && !derived {
			return fmt.Errorf("stuntgres: missing analyzed VALUES projection")
		}
		rte.lateral = n.Lateral
		rte.kind, rte.name = sqltype.NodeTreeSubqueryRTE, "unnamed_subquery"
		rte.subquery = s.valuesQueries[n]
		delete(s.valuesQueries, n)
	case *parser.FunctionTable, *parser.FunctionFrom:
		source := root.(*plan.FunctionFromNode)
		rte.kind, rte.ordinality, rte.name = sqltype.NodeTreeFunctionRTE, source.Ordinality, ns.Qualifiers[0].Name
		var calls []parser.FunctionExpr
		switch written := raw.(type) {
		case *parser.FunctionTable:
			rte.lateral, calls = written.Lateral, parser.NormalizedFunctionCalls(written)
		case *parser.FunctionFrom:
			rte.lateral, calls = written.Lateral, written.Calls
		}
		rte.lateral = rte.lateral || source.Correlated
		var err error
		rte.functions, err = b.releaseRangeFunctions(source, calls, definitions)
		if err != nil {
			return err
		}
	case *parser.XMLTable:
		source := root.(*plan.FunctionFromNode)
		rte.kind, rte.name, rte.lateral = sqltype.NodeTreeTableFuncRTE, ns.Qualifiers[0].Name, n.Lateral || source.Correlated
		var err error
		rte.tablefunc, err = b.releaseXMLTable(source.Calls[0].(functions.XMLTable), source.Schema())
		if err != nil {
			return err
		}
	case *parser.JSONTable:
		source := root.(*plan.FunctionFromNode)
		rte.kind, rte.name, rte.lateral = sqltype.NodeTreeTableFuncRTE, ns.Qualifiers[0].Name, n.Lateral || source.Correlated
		var err error
		rte.tablefunc, err = b.releaseJSONTable(source.Calls[0].(functions.JSONTable), source.Schema())
		if err != nil {
			return err
		}
	default:
		return nil
	}
	if rte.kind == sqltype.NodeTreeCTERTE {
		for _, column := range ns.Columns {
			rte.coltypes = append(rte.coltypes, column.Descriptor.Usage.Type)
			rte.coltypmods = append(rte.coltypmods, column.Descriptor.Usage.Typmod)
			rte.colcollations = append(rte.colcollations, column.Descriptor.Usage.Collation.ID)
		}
	}
	index := s.appendRTE(rte, ns.Columns)
	for i := range ns.Qualifiers {
		ns.Qualifiers[i].ReleaseVarNo = index
		for j := range ns.Qualifiers[i].Columns {
			if j < len(ns.Columns) {
				ns.Qualifiers[i].Columns[j].ReleaseVar = ns.Columns[j].ReleaseVar
			}
		}
	}
	reference, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeRangeTblRef, sqltype.NodeTreeInt(int64(index)))
	if err != nil {
		return err
	}
	s.indexes[raw], s.fromItems[raw] = index, []*sqltype.NodeTreePayload{reference}
	return nil
}

func releaseRelationNames(relation *catalog.Relation, visible []string) []string {
	if len(relation.ColumnMeta.Dropped) == 0 && visible != nil {
		return visible
	}
	width := int(relation.ColumnMeta.HighWater)
	for _, attr := range relation.Attributes {
		width = max(width, int(attr))
	}
	names := make([]string, width)
	for i, attr := range relation.Attributes {
		if visible != nil {
			names[attr-1] = visible[i]
		} else {
			names[attr-1] = relation.Columns[i].Name
		}
	}
	return names
}

func (b *Binder) releaseRangeFunctions(source *plan.FunctionFromNode, raw []parser.FunctionExpr, definitions []parser.FunctionColumnDefinition) (*sqltype.NodeTreePayload, error) {
	calls := make([]*sqltype.NodeTreePayload, len(source.Calls))
	for i, call := range source.Calls {
		root, err := b.releaseQueryScalar(call)
		if err != nil {
			return nil, err
		}
		var names, types, mods, collations *sqltype.NodeTreePayload
		descriptor := call.ResultUsage().Type.BaseType()
		width := 1
		if descriptor.IsComposite() {
			width = descriptor.CompositeLen()
		}
		explicit := definitions
		if len(raw[i].ColumnDefinitions) != 0 {
			explicit = raw[i].ColumnDefinitions
		}
		if len(explicit) != 0 {
			labels := make([]string, width)
			usages := make([]*sqltype.Descriptor, width)
			typmods := make([]int32, width)
			collids := make([]uint32, width)
			for j := range width {
				member := descriptor.CompositeMember(j)
				labels[j], usages[j], typmods[j], collids[j] = member.Name, member.Usage.Type, member.Usage.Typmod, member.Usage.Collation.ID
			}
			names, err = releaseStrings(labels)
			if err != nil {
				return nil, err
			}
			types, err = sqltype.NewNodeTreeTypeList(usages...)
			if err != nil {
				return nil, err
			}
			mods, collations = sqltype.NewNodeTreeIntList(typmods...), sqltype.NewNodeTreeOidList(collids...)
		}
		calls[i], err = sqltype.NewNodeTreeNode(sqltype.NodeTreeRangeTblFunction, sqltype.NodeTreeChild(root), sqltype.NodeTreeInt(int64(width)), sqltype.NodeTreeChild(names), sqltype.NodeTreeChild(types), sqltype.NodeTreeChild(mods), sqltype.NodeTreeChild(collations), sqltype.NodeTreeChild(sqltype.NewNodeTreeBitmap()))
		if err != nil {
			return nil, err
		}
	}
	return sqltype.NewNodeTreeList(calls...)
}
