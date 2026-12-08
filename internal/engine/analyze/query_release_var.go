package analyze

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/sqltype"
)

// QueryVarTree retains the exact resolved namespace coordinates. The supplied
// usage is the analyzed attribute usage, not its lowered executable projection.
func QueryVarTree(v QueryVar, levels uint64, usage sqltype.Usage) (*sqltype.NodeTreePayload, error) {
	if v.VarNo == 0 || usage.Type == nil {
		return nil, nil
	}
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeVar,
		sqltype.NodeTreeInt(int64(v.VarNo)), sqltype.NodeTreeInt(int64(v.AttNo)),
		sqltype.NodeTreeType(usage.Type), sqltype.NodeTreeInt(int64(usage.Typmod)), sqltype.NodeTreeUint(uint64(usage.Collation.ID)),
		sqltype.NodeTreeChild(sqltype.NewNodeTreeBitmap(v.NullingRels...)), sqltype.NodeTreeUint(levels), sqltype.NodeTreeInt(int64(v.ReturningType)),
		sqltype.NodeTreeUint(uint64(v.VarNoSyn)), sqltype.NodeTreeInt(int64(v.AttNoSyn)), sqltype.NodeTreeLocation())
}

// attributeUsage applies the collation of a catalog relation's attribute. It is
// a catalog fact; the executable carrier keeps the ordinary usage of its type.
func (r *queryReleaseRTE) attributeUsage(attribute int, usage sqltype.Usage) sqltype.Usage {
	if r.relation == nil {
		return usage
	}
	for i := range r.relation.ColumnMeta.CatalogAttributes {
		if r.relation.Attributes[i] == int32(attribute) {
			usage.Collation.ID = r.relation.ColumnMeta.CatalogAttributes[i].Collation
		}
	}
	return usage
}

// columnVar builds the Var of a local column that a join exposes.
func (s *queryReleaseState) columnVar(v QueryVar, usage sqltype.Usage) (*sqltype.NodeTreePayload, error) {
	if v.VarNo > 0 && v.VarNo <= len(s.rtable) {
		usage = s.rtable[v.VarNo-1].attributeUsage(v.AttNo, usage)
	}
	return QueryVarTree(v, 0, usage)
}

func (b *Binder) queryColumnRelease(c QueryColumn, frame uint32, info *expr.Info) {
	if !b.capturesReleaseScalar() {
		return
	}
	v, levels := b.QueryVarAt(c, frame)
	usage := info.Usage
	if rte := b.releaseColumnUse(v, frame); rte != nil {
		usage = rte.attributeUsage(v.AttNo, usage)
	}
	tree, err := QueryVarTree(v, levels, usage)
	if err != nil {
		b.releaseState().fail(err)
		return
	}
	info.ReleaseTree = tree
}
