package analyze

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/sqltype"
)

func releaseStrings(values []string) (*sqltype.NodeTreePayload, error) {
	children := make([]*sqltype.NodeTreePayload, len(values))
	for i, value := range values {
		var err error
		children[i], err = sqltype.NewNodeTreeString(value)
		if err != nil {
			return nil, err
		}
	}
	return sqltype.NewNodeTreeList(children...)
}

func releaseAlias(name string, columns []string) (*sqltype.NodeTreePayload, error) {
	if name == "" {
		return nil, nil
	}
	names, err := releaseStrings(columns)
	if err != nil {
		return nil, err
	}
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeAlias, sqltype.NodeTreeToken(name), sqltype.NodeTreeChild(names))
}

func releaseRelkind(relation *catalog.Relation) byte {
	if relation.CatalogView {
		return 'v'
	}
	switch relation.RelationKind {
	case catalog.SequenceRelation:
		return 'S'
	case catalog.ViewRelation:
		return 'v'
	case catalog.IndexRelation:
		return 'i'
	case catalog.CompositeRelation:
		return 'c'
	case catalog.MaterializedViewRelation:
		return 'm'
	case catalog.PartitionedRelation:
		return 'p'
	case catalog.ForeignRelation:
		return 'f'
	default:
		return 'r'
	}
}

func (r *queryReleaseRTE) freeze(permission uint64) (*sqltype.NodeTreePayload, error) {
	alias, err := releaseAlias(r.alias, r.aliasColumns)
	if err != nil {
		return nil, err
	}
	eref, err := releaseAlias(r.name, r.columns)
	if err != nil {
		return nil, err
	}
	types, err := sqltype.NewNodeTreeTypeList(r.coltypes...)
	if err != nil {
		return nil, err
	}
	fields := []sqltype.NodeTreeField{sqltype.NodeTreeChild(alias), sqltype.NodeTreeChild(eref)}
	n := sqltype.NodeTreeChild
	i := sqltype.NodeTreeInt
	u := sqltype.NodeTreeUint
	b := sqltype.NodeTreeBool
	var body []sqltype.NodeTreeField
	switch r.kind {
	case sqltype.NodeTreeRelationRTE:
		kind := releaseRelkind(r.relation)
		if r.composite {
			kind = 'c'
		}
		body = []sqltype.NodeTreeField{i(0), u(uint64(r.ref.Address.ObjectID)), b(r.inh), sqltype.NodeTreeChar(kind), i(r.lockMode), u(permission), n(r.sample)}
	case sqltype.NodeTreeSubqueryRTE:
		body = []sqltype.NodeTreeField{i(1), n(r.subquery), b(false), u(0), b(false), sqltype.NodeTreeChar(0), i(0), u(0)}
	case sqltype.NodeTreeJoinRTE:
		body = []sqltype.NodeTreeField{i(2), i(r.joinType), i(r.joinMerged), n(r.joinVars), n(sqltype.NewNodeTreeIntList(r.joinLeft...)), n(sqltype.NewNodeTreeIntList(r.joinRight...)), n(r.joinUsingAlias)}
	case sqltype.NodeTreeFunctionRTE:
		body = []sqltype.NodeTreeField{i(3), n(r.functions), b(r.ordinality)}
	case sqltype.NodeTreeTableFuncRTE:
		body = []sqltype.NodeTreeField{i(4), n(r.tablefunc)}
	case sqltype.NodeTreeValuesRTE:
		body = []sqltype.NodeTreeField{i(5), n(r.values), n(types), n(sqltype.NewNodeTreeIntList(r.coltypmods...)), n(sqltype.NewNodeTreeOidList(r.colcollations...))}
	case sqltype.NodeTreeCTERTE:
		body = []sqltype.NodeTreeField{i(6), sqltype.NodeTreeToken(r.cteName), u(r.cteLevel), b(r.selfReference), n(types), n(sqltype.NewNodeTreeIntList(r.coltypmods...)), n(sqltype.NewNodeTreeOidList(r.colcollations...))}
	case sqltype.NodeTreeGroupRTE:
		body = []sqltype.NodeTreeField{i(9), n(r.groupExprs)}
	}
	fields = append(fields, body...)
	fields = append(fields, b(r.lateral), b(r.inFrom), n(nil))
	return sqltype.NewNodeTreeNode(r.kind, fields...)
}

func (s *queryReleaseState) freezeRangeTable() (*sqltype.NodeTreePayload, *sqltype.NodeTreePayload, error) {
	rtable := make([]*sqltype.NodeTreePayload, len(s.rtable))
	var permissions []*sqltype.NodeTreePayload
	for index, rte := range s.rtable {
		permission := uint64(0)
		if rte.relation != nil {
			p, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeRTEPermissionInfo,
				sqltype.NodeTreeUint(uint64(rte.ref.Address.ObjectID)), sqltype.NodeTreeBool(rte.inh), sqltype.NodeTreeUint(rte.permission), sqltype.NodeTreeUint(0),
				sqltype.NodeTreeChild(sqltype.NewNodeTreeBitmap(rte.selected...)), sqltype.NodeTreeChild(sqltype.NewNodeTreeBitmap(rte.inserted...)), sqltype.NodeTreeChild(sqltype.NewNodeTreeBitmap(rte.updated...)))
			if err != nil {
				return nil, nil, err
			}
			permissions = append(permissions, p)
			permission = uint64(len(permissions))
		}
		var err error
		rtable[index], err = rte.freeze(permission)
		if err != nil {
			return nil, nil, err
		}
	}
	r, err := sqltype.NewNodeTreeList(rtable...)
	if err != nil {
		return nil, nil, err
	}
	p, err := sqltype.NewNodeTreeList(permissions...)
	return r, p, err
}
