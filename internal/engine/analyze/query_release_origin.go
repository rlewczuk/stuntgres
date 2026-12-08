package analyze

import (
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

func (b *Binder) releaseColumnOrigin(column plan.ColumnExpr) ids.ObjectAddress {
	namespace, state := b.Query.Namespace, b.Query.Release
	if column.Frame != b.Query.FrameID() {
		for i := len(b.Query.Scopes) - 1; i >= 0; i-- {
			scope := &b.Query.Scopes[i]
			if scope.frame == column.Frame {
				namespace, state = scope.namespace, scope.release
				break
			}
		}
	}
	if namespace == nil || state == nil {
		return ids.ObjectAddress{}
	}
	find := func(columns []QueryColumn) ids.ObjectAddress {
		for _, c := range columns {
			if c.Slot == column.Slot {
				v := c.ReleaseVar
				if v.VarNo < 1 || v.VarNo > len(state.rtable) {
					continue
				}
				if origin := releaseRTEOrigin(state.rtable[v.VarNo-1], v.AttNo); origin.ObjectID != 0 {
					return origin
				}
			}
		}
		return ids.ObjectAddress{}
	}
	if origin := find(namespace.Columns); origin.ObjectID != 0 {
		return origin
	}
	for _, qualifier := range namespace.Qualifiers {
		if origin := find(qualifier.Columns); origin.ObjectID != 0 {
			return origin
		}
	}
	return ids.ObjectAddress{}
}

func releaseRTEOrigin(rte *queryReleaseRTE, attribute int) ids.ObjectAddress {
	if rte.relation != nil {
		return ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: rte.ref.Address.ObjectID, SubID: int32(attribute)}
	}
	query, returning := rte.subquery, false
	if definition := rte.cte; definition != nil && !rte.selfReference {
		if definition.Query != nil {
			query = definition.Query.ReleaseTree
		}
		if mutation, ok := MutationBinding(definition); ok {
			query, returning = mutation.ReleaseTree, true
		}
	}
	if query == nil || attribute <= 0 {
		return ids.ObjectAddress{}
	}
	oid, att := sqltype.NodeTreeQueryTargetOrigin(query, attribute-1, returning)
	if oid == 0 {
		return ids.ObjectAddress{}
	}
	return ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: ids.OID(oid), SubID: att}
}
