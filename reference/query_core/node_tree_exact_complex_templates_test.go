package reference_test

import (
	"fmt"
	"strings"

	"stuntgres/reference/fixture"
)

// REL_18_6 parsenodes.h CommonTableExpr and outfuncs.c RTE_CTE; parser
// parse_relation.c:2360-2465 appends search/cycle columns to both self and outer
// RTEs, but not to CommonTableExpr.ctecol* or the stored UNION target list.
// The complete templates were checked against PostgreSQL 18.6, never native output.
func nteInventoryCTERTE(name, names, types, mods, collations string, levels int, self bool) string {
	return fmt.Sprintf("{RANGETBLENTRY :alias <> :eref {ALIAS :aliasname %s :colnames %s} :rtekind 6 :ctename %s :ctelevelsup %d :self_reference %t :coltypes %s :coltypmods %s :colcollations %s :lateral false :inFromCl true :securityQuals <>}", name, names, name, levels, self, types, mods, collations)
}

func nteRecursiveInventoryPayload(name string) string {
	v := fixture.NodeTreeVar(1, 1, 23, 0)
	one, two := fixture.NodeTreeIntOne, fixture.NodeTreeIntDatum(23, 4, "2 0 0 0 0 0 0 0")
	names, types, mods, collations := "(\"n\")", "(o 23)", "(i -1)", "(o 0)"
	search, cycle := "<>", "<>"
	if name == "search" {
		names, types, mods, collations = "(\"n\" \"ordering\")", "(o 23 2287)", "(i -1 -1)", "(o 0 0)"
		search = "{CTESEARCHCLAUSE :search_col_list (\"n\") :search_breadth_first false :search_seq_column ordering :location -1}"
	}
	if name == "cycle" {
		names, types, mods, collations = "(\"n\" \"cyc\" \"path\")", "(o 23 16 2287)", "(i -1 -1 -1)", "(o 0 0 0)"
		cycle = "{CTECYCLECLAUSE :cycle_col_list (\"n\") :cycle_mark_column cyc :cycle_mark_value " + fixture.NodeTreeIntDatum(16, 1, "1 0 0 0 0 0 0 0") + " :cycle_mark_default " + fixture.NodeTreeIntDatum(16, 1, "0 0 0 0 0 0 0 0") + " :cycle_path_column path :location -1 :cycle_mark_type 16 :cycle_mark_typmod -1 :cycle_mark_collation 0 :cycle_mark_neop 85}"
	}
	first := nteInventorySelect("("+nteInventoryTarget(one, 1, "?column?", 0, 0)+")", "<>", "<>", "<>")
	expression, targetName := fixture.NodeTreeIntOp(551, 23, v, one), "?column?"
	qual := "{OPEXPR :opno 97 :opfuncid 66 :opresulttype 16 :opretset false :opcollid 0 :inputcollid 0 :args (" + v + " " + two + ") :location -1}"
	if name == "cycle" {
		expression, targetName, qual = v, "n", "<>"
	}
	self := nteInventoryCTERTE("r", names, types, mods, collations, 2, true)
	second := nteInventorySelect("("+nteInventoryTarget(expression, 1, targetName, 0, 0)+")", "("+self+")", "<>", "({RANGETBLREF :rtindex 1})", ":quals <>", ":quals "+qual)
	leaf := func(query, alias, column string) string {
		rte := nteInventorySubqueryRTE(query, alias, "(\""+column+"\")", "<>")
		return strings.Replace(rte, ":perminfoindex 0 :lateral false :inFromCl true", ":perminfoindex 0 :lateral false :inFromCl false", 1)
	}
	rtable := "(" + leaf(first, "*SELECT*\\ 1", "?column?") + " " + leaf(second, "*SELECT*\\ 2", targetName) + ")"
	set := "{SETOPERATIONSTMT :op 1 :all true :larg {RANGETBLREF :rtindex 1} :rarg {RANGETBLREF :rtindex 2} :colTypes (o 23) :colTypmods (i -1) :colCollations (o 0) :groupClauses <>}"
	child := nteInventorySelect("("+nteInventoryTarget(v, 1, "?column?", 0, 0)+")", rtable, "<>", "<>", ":canSetTag true", ":canSetTag false", ":setOperations <>", ":setOperations "+set)
	cte := "({COMMONTABLEEXPR :ctename r :aliascolnames (\"n\") :ctematerialized 0 :ctequery " + child + " :search_clause " + search + " :cycle_clause " + cycle + " :location -1 :cterecursive true :cterefcount 1 :ctecolnames (\"n\") :ctecoltypes (o 23) :ctecoltypmods (i -1) :ctecolcollations (o 0)})"
	outer := nteInventoryCTERTE("r", names, types, mods, collations, 0, false)
	return "(" + nteInventorySelect("("+nteInventoryTarget(v, 1, "n", 0, 0)+")", "("+outer+")", "<>", "({RANGETBLREF :rtindex 1})", ":hasRecursive false", ":hasRecursive true", ":cteList <>", ":cteList "+cte) + ")"
}

// parse_agg.c substitutes a nullable GROUP RTE Var only for the projected key;
// GROUPINGFUNC retains its original argument and preplanning refs/cols state.
func nteGroupingInventoryPayload(relation int64) string {
	v := fixture.NodeTreeVar(1, 1, 23, 0)
	groupVar := strings.Replace(fixture.NodeTreeVar(2, 1, 23, 0), ":varnullingrels (b)", ":varnullingrels (b 2)", 1)
	group := "{RANGETBLENTRY :alias <> :eref {ALIAS :aliasname *GROUP* :colnames (\"a\")} :rtekind 9 :groupexprs (" + v + ") :lateral false :inFromCl false :securityQuals <>}"
	key := strings.Replace(nteInventoryTarget(groupVar, 1, "a", relation, 1), ":ressortgroupref 0", ":ressortgroupref 1", 1)
	grouping := "{GROUPINGFUNC :args (" + v + ") :refs (i 1) :cols <> :agglevelsup 0 :location -1}"
	count := "{AGGREF :aggfnoid 2803 :aggtype 20 :aggcollid 0 :inputcollid 0 :aggtranstype 0 :aggargtypes <> :aggdirectargs <> :args <> :aggorder <> :aggdistinct <> :aggfilter <> :aggstar true :aggvariadic false :aggkind n :aggpresorted false :agglevelsup 0 :aggsplit 0 :aggno -1 :aggtransno -1 :location -1}"
	targets := "(" + key + " " + nteInventoryTarget(grouping, 2, "g", 0, 0) + " " + nteInventoryTarget(count, 3, "n", 0, 0) + ")"
	sort := "({SORTGROUPCLAUSE :tleSortGroupRef 1 :eqop 96 :sortop 97 :reverse_sort false :nulls_first false :hashable true})"
	sets := "({GROUPINGSET :kind 4 :content ({GROUPINGSET :kind 1 :content (i 1) :location -1} {GROUPINGSET :kind 0 :content <> :location -1}) :location -1})"
	return "(" + nteInventorySelect(targets, "("+nteInventoryRelation(relation, "", 1)+" "+group+")", "("+nteInventoryPermission(relation, "(b 8)")+")", "({RANGETBLREF :rtindex 1})", ":hasAggs false", ":hasAggs true", ":hasGroupRTE false", ":hasGroupRTE true", ":groupClause <>", ":groupClause "+sort, ":groupingSets <>", ":groupingSets "+sets) + ")"
}

// parse_expr.c's SubLink analysis retains PARAM_SUBLINK kind2 and the original
// operator name; a correlated Var is levelsup1, not a second local RTE index.
func nteSublinksInventoryPayload(relation int64) string {
	v := fixture.NodeTreeVar(1, 1, 23, 0)
	outerVar := strings.Replace(v, ":varlevelsup 0", ":varlevelsup 1", 1)
	equality := fixture.NodeTreeIntOp(96, 16, fixture.NodeTreeVar(1, 2, 23, 0), outerVar)
	existsQuery := nteInventorySelect("("+nteInventoryTarget(fixture.NodeTreeIntOne, 1, "?column?", 0, 0)+")", "("+nteInventoryRelation(relation, "t", 1)+")", "("+nteInventoryPermission(relation, "(b 9)")+")", "({RANGETBLREF :rtindex 1})", ":quals <>", ":quals "+equality)
	sublink := func(kind int, test, operator, query string) string {
		return fmt.Sprintf("{SUBLINK :subLinkType %d :subLinkId 0 :testexpr %s :operName %s :subselect %s :location -1}", kind, test, operator, query)
	}
	param := "{PARAM :paramkind 2 :paramid 1 :paramtype 23 :paramtypmod -1 :paramcollid 0 :location -1}"
	child := nteInventorySourceSelect(relation, 2, "b")
	qual := "{BOOLEXPR :boolop and :args (" + sublink(0, "<>", "<>", existsQuery) + " " + sublink(2, fixture.NodeTreeIntOp(96, 16, v, param), "(\"=\")", child) + " " + sublink(1, fixture.NodeTreeIntOp(521, 16, v, param), "(\">\")", child) + ") :location -1}"
	return "(" + nteInventorySelect("("+nteInventoryTarget(v, 1, "a", relation, 1)+")", "("+nteInventoryRelation(relation, "s", 1)+")", "("+nteInventoryPermission(relation, "(b 8)")+")", "({RANGETBLREF :rtindex 1})", ":hasSubLinks false", ":hasSubLinks true", ":quals <>", ":quals "+qual) + ")"
}

// TableFunc/JsonExpr/JsonTablePathScan declarations define every field below;
// parse_jsontable.c constructs the top dummy JSON_TABLE_OP and per-column
// JSON_VALUE_OP. JSONPath physical data is independently root27 -> anyArray21,
// next-offset8, lax-version0x80000001; "$" has only root27/next0.
func nteJSONTableInventoryPayload() string {
	format := "{JSONFORMAT :format_type 0 :encoding 0 :location -1}"
	path := "{CONST :consttype 4072 :consttypmod -1 :constcollid 0 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 24 [ 96 0 0 0 1 0 0 -128 27 0 0 0 8 0 0 0 21 0 0 0 0 0 0 0 ]}"
	columnPath := "{CONST :consttype 4072 :consttypmod -1 :constcollid 0 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 16 [ 64 0 0 0 1 0 0 -128 27 0 0 0 0 0 0 0 ]}"
	text := "{CONST :consttype 25 :consttypmod -1 :constcollid 100 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 7 [ 28 0 0 0 91 49 93 ]}"
	formatted := "{JSONVALUEEXPR :raw_expr " + text + " :formatted_expr {COERCEVIAIO :arg " + text + " :resulttype 3802 :resultcollid 0 :coerceformat 1 :location -1} :format " + format + "}"
	empty := "{CONST :consttype 3802 :consttypmod -1 :constcollid 0 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 8 [ 32 0 0 0 0 0 0 64 ]}"
	document := "{JSONEXPR :op 3 :column_name <> :formatted_expr " + formatted + " :format " + format + " :path_spec " + path + " :returning {JSONRETURNING :format " + format + " :typid 3802 :typmod -1} :passing_names <> :passing_values <> :on_empty <> :on_error {JSONBEHAVIOR :btype 6 :expr " + empty + " :coerce false :location -1} :use_io_coercion false :use_json_coercion false :wrapper 0 :omit_quotes false :collation 0 :location -1}"
	null := "{JSONBEHAVIOR :btype 0 :expr " + fixture.NodeTreeNull(23, 4, true, 0) + " :coerce false :location -1}"
	column := "{JSONEXPR :op 2 :column_name v :formatted_expr {CASETESTEXPR :typeId 3802 :typeMod -1 :collation 0} :format " + format + " :path_spec " + columnPath + " :returning {JSONRETURNING :format " + format + " :typid 23 :typmod -1} :passing_names <> :passing_values <> :on_empty " + null + " :on_error " + null + " :use_io_coercion true :use_json_coercion false :wrapper 0 :omit_quotes true :collation 0 :location -1}"
	plan := "{JSONTABLEPATHSCAN :path {JSONTABLEPATH :value " + path + " :name json_table_path_0} :errorOnError false :child <> :colMin 0 :colMax 0}"
	table := "{TABLEFUNC :functype 1 :ns_uris <> :ns_names <> :docexpr " + document + " :rowexpr <> :colnames (\"v\") :coltypes (o 23) :coltypmods (i -1) :colcollations (o 0) :colexprs <> :coldefexprs <> :colvalexprs (" + column + ") :passingvalexprs <> :notnulls (b) :plan " + plan + " :ordinalitycol -1 :location -1}"
	rte := "{RANGETBLENTRY :alias {ALIAS :aliasname j :colnames <>} :eref {ALIAS :aliasname j :colnames (\"v\")} :rtekind 4 :tablefunc " + table + " :lateral false :inFromCl true :securityQuals <>}"
	return "(" + nteInventorySelect("("+nteInventoryTarget(fixture.NodeTreeVar(1, 1, 23, 0), 1, "v", 0, 0)+")", "("+rte+")", "<>", "({RANGETBLREF :rtindex 1})") + ")"
}
