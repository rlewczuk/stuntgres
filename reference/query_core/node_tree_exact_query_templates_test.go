package reference_test

import (
	"fmt"
	"strings"

	"stuntgres/reference/fixture"
)

// Full-field expectation for the window_frame inventory case, grounded in
// REL_18_6 Query/WindowClause/WindowFunc declarations and the oracle's
// payload. The frame offset is an implicit int4-to-int8 FuncExpr,
// not a folded int8 Const; the ORDER BY target is newly added, unnamed and junk.
func nteWindowFramePayload(relation int64) string {
	v := func(n int) string { return fixture.NodeTreeVar(1, n, 23, 0) }
	window := "{WINDOWFUNC :winfnoid 2108 :wintype 20 :wincollid 0 :inputcollid 0 :args (" + v(1) + ") :aggfilter <> :runCondition <> :winref 1 :winstar false :winagg true :location -1}"
	targets := "({TARGETENTRY :expr " + window + " :resno 1 :resname v :ressortgroupref 0 :resorigtbl 0 :resorigcol 0 :resjunk false} {TARGETENTRY :expr " + v(2) + " :resno 2 :resname <> :ressortgroupref 1 :resorigtbl 0 :resorigcol 0 :resjunk true})"
	offset := strings.Replace(fixture.NodeTreeFunction(481, 20, 0, 0, fixture.NodeTreeIntOne), ":funcformat 0", ":funcformat 2", 1)
	clause := "({WINDOWCLAUSE :name <> :refname <> :partitionClause <> :orderClause ({SORTGROUPCLAUSE :tleSortGroupRef 1 :eqop 96 :sortop 97 :reverse_sort false :nulls_first false :hashable true}) :frameOptions 3093 :startOffset " + offset + " :endOffset <> :startInRangeFunc 0 :endInRangeFunc 0 :inRangeColl 0 :inRangeAsc false :inRangeNullsFirst false :winref 1 :copiedOrder false})"
	return fmt.Sprintf("({QUERY :commandType 1 :querySource 0 :canSetTag true :utilityStmt <> :resultRelation 0 :hasAggs false :hasWindowFuncs true :hasTargetSRFs false :hasSubLinks false :hasDistinctOn false :hasRecursive false :hasModifyingCTE false :hasForUpdate false :hasRowSecurity false :hasGroupRTE false :isReturn false :cteList <> :rtable ({RANGETBLENTRY :alias <> :eref {ALIAS :aliasname nte_source :colnames (\"a\" \"b\")} :rtekind 0 :relid %d :inh true :relkind r :rellockmode 1 :perminfoindex 1 :tablesample <> :lateral false :inFromCl true :securityQuals <>}) :rteperminfos ({RTEPERMISSIONINFO :relid %d :inh true :requiredPerms 2 :checkAsUser 0 :selectedCols (b 8 9) :insertedCols (b) :updatedCols (b)}) :jointree {FROMEXPR :fromlist ({RANGETBLREF :rtindex 1}) :quals <>} :mergeActionList <> :mergeTargetRelation 0 :mergeJoinCondition <> :targetList %s :override 0 :onConflict <> :returningOldAlias <> :returningNewAlias <> :returningList <> :groupClause <> :groupDistinct false :groupingSets <> :havingQual <> :windowClause %s :distinctClause <> :sortClause <> :limitOffset <> :limitCount <> :limitOption 0 :rowMarks <> :setOperations <> :constraintDeps <> :withCheckOptions <> :stmt_location -1 :stmt_len -1})", relation, relation, targets, clause)
}

// These complete images are independent source-derived expectations,
// not promoted fragment inventory or native output.
// REL_18_6 primnodes.h defines Aggref/TargetEntry; parse_agg.c preserves junk
// ORDER BY arguments and preplanning aggno/aggtransno=-1. pg_proc.dat fixes
// count(any)=2147 and array_agg(anynonarray)=2335.
func nteAggregateQueryPayload(relation int64, ordered bool) string {
	v := func(n int) string { return fixture.NodeTreeVar(1, n, 23, 0) }
	target := func(expression string, number, sort int, junk bool) string {
		return fmt.Sprintf("{TARGETENTRY :expr %s :resno %d :resname <> :ressortgroupref %d :resorigtbl 0 :resorigcol 0 :resjunk %t}", expression, number, sort, junk)
	}
	sort := "({SORTGROUPCLAUSE :tleSortGroupRef 1 :eqop 96 :sortop 97 :reverse_sort false :nulls_first false :hashable true})"
	oid, result, selected := 2147, 20, "(b 8)"
	args, order, distinct, filter := "("+target(v(1), 1, 1, false)+")", "<>", sort, "<>"
	if ordered {
		oid, result, selected = 2335, 1007, "(b 8 9)"
		args = "(" + target(v(1), 1, 0, false) + " " + target(v(2), 2, 1, true) + ")"
		order, distinct = sort, "<>"
		filter = fixture.NodeTreeIntOp(521, 16, v(1), fixture.NodeTreeIntDatum(23, 4, "0 0 0 0 0 0 0 0"))
	}
	aggregate := fmt.Sprintf("{AGGREF :aggfnoid %d :aggtype %d :aggcollid 0 :inputcollid 0 :aggtranstype 0 :aggargtypes (o 23) :aggdirectargs <> :args %s :aggorder %s :aggdistinct %s :aggfilter %s :aggstar false :aggvariadic false :aggkind n :aggpresorted false :agglevelsup 0 :aggsplit 0 :aggno -1 :aggtransno -1 :location -1}", oid, result, args, order, distinct, filter)
	query := fixture.NodeTreeReturn(aggregate)
	query = strings.Replace(query, ":isReturn true", ":isReturn false", 1)
	query = strings.Replace(query, ":hasAggs false", ":hasAggs true", 1)
	// Only the outer TLE is named v; aggregate argument TLEs remain unnamed.
	outerTail := " :resno 1 :resname <> :ressortgroupref 0 :resorigtbl 0 :resorigcol 0 :resjunk false})"
	query = strings.Replace(query, aggregate+outerTail, aggregate+strings.Replace(outerTail, ":resname <>", ":resname v", 1), 1)
	rtable := fmt.Sprintf("({RANGETBLENTRY :alias <> :eref {ALIAS :aliasname nte_source :colnames (\"a\" \"b\")} :rtekind 0 :relid %d :inh true :relkind r :rellockmode 1 :perminfoindex 1 :tablesample <> :lateral false :inFromCl true :securityQuals <>})", relation)
	permissions := fmt.Sprintf("({RTEPERMISSIONINFO :relid %d :inh true :requiredPerms 2 :checkAsUser 0 :selectedCols %s :insertedCols (b) :updatedCols (b)})", relation, selected)
	query = strings.Replace(query, ":rtable <>", ":rtable "+rtable, 1)
	query = strings.Replace(query, ":rteperminfos <>", ":rteperminfos "+permissions, 1)
	query = strings.Replace(query, ":fromlist <>", ":fromlist ({RANGETBLREF :rtindex 1})", 1)
	return "(" + query + ")"
}

// FETCH WITH TIES retains the same complete Query/RTE/permission contract as
// ordinary SELECT plus a sort-group reference and implicit int8 count coercion.
// Source-derived from REL_18_6 parse_clause.c, Query and SortGroupClause fields.
func nteWithTiesPayload(relation int64) string {
	v := fixture.NodeTreeVar(1, 1, 23, 0)
	query := fixture.NodeTreeReturn(v)
	query = strings.Replace(query, ":isReturn true", ":isReturn false", 1)
	query = strings.Replace(query, ":resname <> :ressortgroupref 0 :resorigtbl 0 :resorigcol 0", fmt.Sprintf(":resname a :ressortgroupref 1 :resorigtbl %d :resorigcol 1", relation), 1)
	rtable := fmt.Sprintf("({RANGETBLENTRY :alias <> :eref {ALIAS :aliasname nte_source :colnames (\"a\" \"b\")} :rtekind 0 :relid %d :inh true :relkind r :rellockmode 1 :perminfoindex 1 :tablesample <> :lateral false :inFromCl true :securityQuals <>})", relation)
	permissions := fmt.Sprintf("({RTEPERMISSIONINFO :relid %d :inh true :requiredPerms 2 :checkAsUser 0 :selectedCols (b 8) :insertedCols (b) :updatedCols (b)})", relation)
	query = strings.Replace(query, ":rtable <>", ":rtable "+rtable, 1)
	query = strings.Replace(query, ":rteperminfos <>", ":rteperminfos "+permissions, 1)
	query = strings.Replace(query, ":fromlist <>", ":fromlist ({RANGETBLREF :rtindex 1})", 1)
	sort := "({SORTGROUPCLAUSE :tleSortGroupRef 1 :eqop 96 :sortop 97 :reverse_sort false :nulls_first false :hashable true})"
	query = strings.Replace(query, ":sortClause <>", ":sortClause "+sort, 1)
	count := strings.Replace(fixture.NodeTreeFunction(481, 20, 0, 0, fixture.NodeTreeIntOne), ":funcformat 0", ":funcformat 2", 1)
	query = strings.Replace(query, ":limitCount <>", ":limitCount "+count, 1)
	query = strings.Replace(query, ":limitOption 0", ":limitOption 1", 1)
	return "(" + query + ")"
}

// Stored user-range constructors resolve both the generated function and result
// type on the consuming server. The source relation has integer a and text s.
func nteRangeConstructorPayload(relation, result, constructor int64) string {
	expression := fixture.NodeTreeFunction(constructor, result, 0, 0, fixture.NodeTreeVar(1, 1, 23, 0), fixture.NodeTreeIntDatum(23, 4, "2 0 0 0 0 0 0 0"))
	query := fixture.NodeTreeReturn(expression)
	query = strings.Replace(query, ":isReturn true", ":isReturn false", 1)
	query = strings.Replace(query, ":resname <>", ":resname v", 1)
	rtable := fmt.Sprintf("({RANGETBLENTRY :alias <> :eref {ALIAS :aliasname nte_source :colnames (\"a\" \"s\")} :rtekind 0 :relid %d :inh true :relkind r :rellockmode 1 :perminfoindex 1 :tablesample <> :lateral false :inFromCl true :securityQuals <>})", relation)
	permissions := fmt.Sprintf("({RTEPERMISSIONINFO :relid %d :inh true :requiredPerms 2 :checkAsUser 0 :selectedCols (b 8) :insertedCols (b) :updatedCols (b)})", relation)
	query = strings.Replace(query, ":rtable <>", ":rtable "+rtable, 1)
	query = strings.Replace(query, ":rteperminfos <>", ":rteperminfos "+permissions, 1)
	query = strings.Replace(query, ":fromlist <>", ":fromlist ({RANGETBLREF :rtindex 1})", 1)
	return "(" + query + ")"
}
