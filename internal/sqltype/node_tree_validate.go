package sqltype

import "math"

func nodeTreeAbsentValue(p *NodeTreePayload) bool { return p == nil || p.form == nodeTreeAbsent }
func nodeTreeListValue(p *NodeTreePayload) bool {
	return nodeTreeAbsentValue(p) || p.form == nodeTreeList
}
func nodeTreeListLength(p *NodeTreePayload) int {
	if nodeTreeAbsentValue(p) {
		return 0
	}
	return len(p.children)
}
func nodeTreeTag(p *NodeTreePayload, kind NodeTreeKind) bool {
	return p != nil && p.form == nodeTreeRecord && p.kind == kind
}

func validateNodeTreeFields(kind NodeTreeKind, fields []NodeTreeField) error {
	for _, field := range fields {
		if field.kind == nodeTreeUnsigned && field.number > math.MaxUint32 {
			return errNodeTreeShape
		}
		if field.kind == nodeTreeInteger && (int64(field.number) < math.MinInt32 || int64(field.number) > math.MaxInt32) {
			return errNodeTreeShape
		}
	}
	// Child semantics are checked in addition to scalar wire kinds. An ordinary
	// node cannot masquerade as an ordered list or bitmap with the same bytes.
	schema := &nodeTreeSchemas[kind]
	for i, name := range schema.fields {
		if fields[i].kind != nodeTreeChild {
			continue
		}
		p := fields[i].node
		switch name {
		case "varnullingrels", "selectedCols", "insertedCols", "updatedCols", "funcparams", "notnulls":
			if p == nil || p.form != nodeTreeBitmap {
				return errNodeTreeShape
			}
		case "opnos", "opfamilies", "inputcollids", "aggargtypes", "coltypes", "colcollations", "ctecoltypes", "ctecolcollations", "funccoltypes", "funccolcollations", "colTypes", "colCollations", "constraintDeps":
			if !nodeTreeAbsentValue(p) && p.form != nodeTreeOidList {
				return errNodeTreeShape
			}
		case "refs", "cols", "fieldnums", "joinleftcols", "joinrightcols", "coltypmods", "ctecoltypmods", "funccoltypmods", "colTypmods", "updateColnos":
			if !nodeTreeAbsentValue(p) && p.form != nodeTreeIntList {
				return errNodeTreeShape
			}
		case "args", "elements", "newvals", "named_args", "arg_names", "operName", "fromlist", "usingClause", "colnames", "functions", "values_lists", "groupexprs", "securityQuals", "joinaliasvars", "aggdirectargs", "aggorder", "aggdistinct", "runCondition", "passing_names", "passing_values", "targetList", "returningList", "groupClause", "groupingSets", "windowClause", "distinctClause", "sortClause", "rowMarks", "rtable", "rteperminfos", "cteList", "mergeActionList", "withCheckOptions", "listdatums", "lowerdatums", "upperdatums", "partitionClause", "orderClause", "ctecolnames", "aliascolnames", "search_col_list", "cycle_col_list", "groupClauses", "funccolnames", "ns_uris", "ns_names", "colexprs", "coldefexprs", "colvalexprs", "passingvalexprs", "arbiterElems", "onConflictSet", "exclRelTlist":
			if !nodeTreeListValue(p) {
				return errNodeTreeShape
			}
		}
	}
	switch kind {
	case NodeTreeSQLValueFunction:
		if fields[0].number > 14 || fields[1].number == 0 {
			return errNodeTreeShape
		}
	case NodeTreeParam:
		if fields[0].number > 3 || int64(fields[1].number) < 0 || fields[2].number == 0 || fields[0].number != 1 && fields[1].number == 0 {
			return errNodeTreeShape
		}
	case NodeTreeVar:
		if int64(fields[0].number) <= 0 || fields[2].number == 0 || fields[7].number > 2 {
			return errNodeTreeShape
		}
	case NodeTreeFuncExpr:
		if fields[0].number == 0 || fields[1].number == 0 || fields[4].number > 3 {
			return errNodeTreeShape
		}
	case NodeTreeBoolExpr:
		n := nodeTreeListLength(fields[1].node)
		if fields[0].number == 2 && n != 1 || fields[0].number != 2 && n < 2 {
			return errNodeTreeShape
		}
	case NodeTreeSubLink:
		if fields[0].number > 6 || !nodeTreeTag(fields[4].node, NodeTreeQuery) {
			return errNodeTreeShape
		}
	case NodeTreeQuery:
		command := fields[0].number
		if command < 1 || command > 7 || command == 6 || !nodeTreeAbsentValue(fields[3].node) || !nodeTreeTag(fields[19].node, NodeTreeFromExpr) {
			return errNodeTreeShape
		}
	case NodeTreeRelationRTE, NodeTreeSubqueryRTE, NodeTreeJoinRTE, NodeTreeFunctionRTE, NodeTreeTableFuncRTE, NodeTreeValuesRTE, NodeTreeCTERTE, NodeTreeGroupRTE:
		rteKind := int64(kind - NodeTreeRelationRTE)
		if kind == NodeTreeGroupRTE {
			rteKind = 9
		}
		if int64(fields[2].number) != rteKind || !nodeTreeTag(fields[1].node, NodeTreeAlias) {
			return errNodeTreeShape
		}
	case NodeTreePartitionBoundSpec:
		strategy := byte(fields[0].number)
		modulus, remainder := int64(fields[2].number), int64(fields[3].number)
		list, lower, upper := fields[4].node, fields[5].node, fields[6].node
		values, lo, hi := nodeTreeListLength(list), nodeTreeListLength(lower), nodeTreeListLength(upper)
		if fields[1].number != 0 {
			if strategy != 'l' && strategy != 'r' || modulus != 0 || remainder != 0 || values+lo+hi != 0 {
				return errNodeTreeShape
			}
			break
		}
		switch strategy {
		case 'h':
			if modulus <= 0 || remainder < 0 || remainder >= modulus || values+lo+hi != 0 {
				return errNodeTreeShape
			}
		case 'l':
			if modulus != 0 || remainder != 0 || values == 0 || lo+hi != 0 {
				return errNodeTreeShape
			}
			for _, datum := range list.children {
				if datum == nil || datum.form != nodeTreeConst {
					return errNodeTreeShape
				}
			}
		case 'r':
			if modulus != 0 || remainder != 0 || values != 0 || lo == 0 || lo != hi {
				return errNodeTreeShape
			}
			for i, datum := range lower.children {
				if !nodeTreeTag(datum, NodeTreePartitionRangeDatum) || !nodeTreeTag(upper.children[i], NodeTreePartitionRangeDatum) {
					return errNodeTreeShape
				}
			}
		default:
			return errNodeTreeShape
		}
	case NodeTreePartitionRangeDatum:
		n := int64(fields[0].number)
		if n < -1 || n > 1 || n == 0 && (fields[1].node == nil || fields[1].node.form != nodeTreeConst) || n != 0 && !nodeTreeAbsentValue(fields[1].node) {
			return errNodeTreeShape
		}
	}
	return nil
}
