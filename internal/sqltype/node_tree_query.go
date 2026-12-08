package sqltype

import "slices"

// NodeTreeQueryFields is the analyzed Query field record. All child handles
// must already be checked producer metadata; no executable plan is accepted.
// Freeze copies the record into the closed, immutable payload model.
type NodeTreeQueryFields struct {
	CommandType, QuerySource                                           int64
	CanSetTag                                                          bool
	UtilityStmt                                                        *NodeTreePayload
	ResultRelation                                                     int64
	HasAggs, HasWindowFuncs, HasTargetSRFs, HasSubLinks                bool
	HasDistinctOn, HasRecursive, HasModifyingCTE                       bool
	HasForUpdate, HasRowSecurity, HasGroupRTE, IsReturn                bool
	CTEList, RTable, RTEPermInfos, JoinTree                            *NodeTreePayload
	MergeActionList                                                    *NodeTreePayload
	MergeTargetRelation                                                int64
	MergeJoinCondition, TargetList                                     *NodeTreePayload
	Override                                                           int64
	OnConflict                                                         *NodeTreePayload
	ReturningOldAlias, ReturningNewAlias                               string
	ReturningList, GroupClause                                         *NodeTreePayload
	GroupDistinct                                                      bool
	GroupingSets, HavingQual, WindowClause, DistinctClause, SortClause *NodeTreePayload
	LimitOffset, LimitCount                                            *NodeTreePayload
	LimitOption                                                        int64
	RowMarks, SetOperations, ConstraintDeps, WithCheckOptions          *NodeTreePayload
}

func (q NodeTreeQueryFields) Freeze() (*NodeTreePayload, error) {
	oldAlias, newAlias := NodeTreeNullToken(), NodeTreeNullToken()
	if q.ReturningOldAlias != "" {
		oldAlias = NodeTreeToken(q.ReturningOldAlias)
	}
	if q.ReturningNewAlias != "" {
		newAlias = NodeTreeToken(q.ReturningNewAlias)
	}
	return NewNodeTreeNode(NodeTreeQuery,
		NodeTreeInt(q.CommandType), NodeTreeInt(q.QuerySource), NodeTreeBool(q.CanSetTag), NodeTreeChild(q.UtilityStmt), NodeTreeInt(q.ResultRelation),
		NodeTreeBool(q.HasAggs), NodeTreeBool(q.HasWindowFuncs), NodeTreeBool(q.HasTargetSRFs), NodeTreeBool(q.HasSubLinks),
		NodeTreeBool(q.HasDistinctOn), NodeTreeBool(q.HasRecursive), NodeTreeBool(q.HasModifyingCTE), NodeTreeBool(q.HasForUpdate), NodeTreeBool(q.HasRowSecurity), NodeTreeBool(q.HasGroupRTE), NodeTreeBool(q.IsReturn),
		NodeTreeChild(q.CTEList), NodeTreeChild(q.RTable), NodeTreeChild(q.RTEPermInfos), NodeTreeChild(q.JoinTree), NodeTreeChild(q.MergeActionList), NodeTreeInt(q.MergeTargetRelation), NodeTreeChild(q.MergeJoinCondition), NodeTreeChild(q.TargetList), NodeTreeInt(q.Override), NodeTreeChild(q.OnConflict), oldAlias, newAlias, NodeTreeChild(q.ReturningList), NodeTreeChild(q.GroupClause), NodeTreeBool(q.GroupDistinct), NodeTreeChild(q.GroupingSets), NodeTreeChild(q.HavingQual), NodeTreeChild(q.WindowClause), NodeTreeChild(q.DistinctClause), NodeTreeChild(q.SortClause), NodeTreeChild(q.LimitOffset), NodeTreeChild(q.LimitCount), NodeTreeInt(q.LimitOption), NodeTreeChild(q.RowMarks), NodeTreeChild(q.SetOperations), NodeTreeChild(q.ConstraintDeps), NodeTreeChild(q.WithCheckOptions), NodeTreeLocation(), NodeTreeLocation())
}

// RenameNodeTreeTargets renames the leading visible outputs of an analyzed
// query. Unchanged backing is shared.
func RenameNodeTreeTargets(query *NodeTreePayload, names []string) (*NodeTreePayload, error) {
	if !nodeTreeTag(query, NodeTreeQuery) {
		return nil, errNodeTreeShape
	}
	const targetList, resname = 23, 2
	list := query.fields[targetList].node
	if list == nil || list.form != nodeTreeList {
		return nil, errNodeTreeShape
	}
	children := slices.Clone(list.children)
	next := 0
	for i, target := range children {
		if next == len(names) {
			break
		}
		if !nodeTreeTag(target, NodeTreeTargetEntry) {
			return nil, errNodeTreeShape
		}
		if target.fields[6].number != 0 {
			continue
		}
		fields := slices.Clone(target.fields)
		fields[resname] = NodeTreeToken(names[next])
		renamed, err := NewNodeTreeNode(NodeTreeTargetEntry, fields...)
		if err != nil {
			return nil, err
		}
		children[i] = renamed
		next++
	}
	targets, err := NewNodeTreeList(children...)
	if err != nil {
		return nil, err
	}
	fields := slices.Clone(query.fields)
	fields[targetList] = NodeTreeChild(targets)
	return NewNodeTreeNode(NodeTreeQuery, fields...)
}

// NodeTreeQueryTargetOrigin returns the original catalog coordinates of an
// analyzed visible output. Index is zero-based and does not count resjunk.
func NodeTreeQueryTargetOrigin(query *NodeTreePayload, index int, returning bool) (oid uint32, attnum int32) {
	if !nodeTreeTag(query, NodeTreeQuery) || index < 0 {
		return 0, 0
	}
	const targetList, returningList = 23, 28
	at := targetList
	if returning {
		at = returningList
	}
	list := query.fields[at].node
	if list == nil || list.form != nodeTreeList {
		return 0, 0
	}
	for _, target := range list.children {
		if !nodeTreeTag(target, NodeTreeTargetEntry) || target.fields[6].number != 0 {
			continue
		}
		if index == 0 {
			return uint32(target.fields[4].number), int32(target.fields[5].number)
		}
		index--
	}
	return 0, 0
}
