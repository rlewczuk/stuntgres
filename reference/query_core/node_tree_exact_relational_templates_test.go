package reference_test

import (
	"fmt"
	"strings"

	"stuntgres/reference/fixture"
)

// Independent REL_18_6 expectations, not native output. Query fields follow
// parsenodes.h:115-255; kind-specific RTE fields follow outfuncs.c:501-596.
// parse_relation.c supplies VALUES/function/subquery aliases and permission
// placement; parse_target.c:330-420 supplies propagated target origins.
// Each complete instantiated literal's UTF8 length is the independent count.
func nteInventoryTarget(expression string, number int, name string, origin int64, attribute int) string {
	return fmt.Sprintf("{TARGETENTRY :expr %s :resno %d :resname %s :ressortgroupref 0 :resorigtbl %d :resorigcol %d :resjunk false}", expression, number, name, origin, attribute)
}

// Apply parent-field substitutions before attaching children. A first-match
// replacement on an expanded Query can otherwise mutate a nested leaf instead.
func nteInventorySelect(targets, rtable, permissions, from string, fields ...string) string {
	query := fixture.NodeTreeReturn(fixture.NodeTreeIntOne)
	query = strings.Replace(query, ":isReturn true", ":isReturn false", 1)
	query = strings.Replace(query, "("+nteInventoryTarget(fixture.NodeTreeIntOne, 1, "<>", 0, 0)+")", "@targets@", 1)
	query = strings.Replace(query, ":rtable <>", ":rtable @rtable@", 1)
	query = strings.Replace(query, ":rteperminfos <>", ":rteperminfos @permissions@", 1)
	query = strings.Replace(query, ":fromlist <>", ":fromlist @from@", 1)
	query = strings.NewReplacer(fields...).Replace(query)
	return strings.NewReplacer("@targets@", targets, "@rtable@", rtable, "@permissions@", permissions, "@from@", from).Replace(query)
}

func nteInventoryRelation(relation int64, alias string, permission int) string {
	node, name := "<>", "nte_source"
	if alias != "" {
		name = alias
		node = "{ALIAS :aliasname " + alias + " :colnames <>}"
	}
	return fmt.Sprintf("{RANGETBLENTRY :alias %s :eref {ALIAS :aliasname %s :colnames (\"a\" \"b\")} :rtekind 0 :relid %d :inh true :relkind r :rellockmode 1 :perminfoindex %d :tablesample <> :lateral false :inFromCl true :securityQuals <>}", node, name, relation, permission)
}

func nteInventoryPermission(relation int64, selected string) string {
	return fmt.Sprintf("{RTEPERMISSIONINFO :relid %d :inh true :requiredPerms 2 :checkAsUser 0 :selectedCols %s :insertedCols (b) :updatedCols (b)}", relation, selected)
}

// All current cases have a real alias, including generated *SELECT* aliases.
// outChar represents the unused subquery relkind as <>, not NUL or \0.
func nteInventorySubqueryRTE(query, alias, names, aliasNames string) string {
	if aliasNames == "" {
		aliasNames = "<>"
	}
	node := "{ALIAS :aliasname " + alias + " :colnames " + aliasNames + "}"
	return "{RANGETBLENTRY :alias " + node + " :eref {ALIAS :aliasname " + alias + " :colnames " + names + "} :rtekind 1 :subquery " + query + " :security_barrier false :relid 0 :inh false :relkind <> :rellockmode 0 :perminfoindex 0 :lateral false :inFromCl true :securityQuals <>}"
}

func nteInventorySourceSelect(relation int64, attribute int, name string) string {
	target := nteInventoryTarget(fixture.NodeTreeVar(1, attribute, 23, 0), 1, name, relation, attribute)
	selected := "(b 8)"
	if attribute == 2 {
		selected = "(b 9)"
	}
	return nteInventorySelect("("+target+")", "("+nteInventoryRelation(relation, "", 1)+")", "("+nteInventoryPermission(relation, selected)+")", "({RANGETBLREF :rtindex 1})")
}

// Every inventory row must resolve to a complete independently specified image.
func nteRelationalInventoryPayload(name string, relation, rowType int64) (string, bool) {
	v := func(r, a int) string { return fixture.NodeTreeVar(r, a, 23, 0) }
	one, two := fixture.NodeTreeIntOne, fixture.NodeTreeIntDatum(23, 4, "2 0 0 0 0 0 0 0")
	ref := "({RANGETBLREF :rtindex 1})"
	query := ""
	switch name {
	case "values":
		values := "{RANGETBLENTRY :alias <> :eref {ALIAS :aliasname *VALUES* :colnames (\"column1\")} :rtekind 5 :values_lists ((" + one + ") (" + two + ")) :coltypes (o 23) :coltypmods (i -1) :colcollations (o 0) :lateral false :inFromCl true :securityQuals <>}"
		child := nteInventorySelect("("+nteInventoryTarget(v(1, 1), 1, "column1", 0, 0)+")", "("+values+")", "<>", ref)
		rte := nteInventorySubqueryRTE(child, "s", "(\"v\")", "(\"v\")")
		query = nteInventorySelect("("+nteInventoryTarget(v(1, 1), 1, "v", 0, 0)+")", "("+rte+")", "<>", ref)
	case "derived":
		child := nteInventorySourceSelect(relation, 1, "a")
		rte := nteInventorySubqueryRTE(child, "s", "(\"a\")", "<>")
		query = nteInventorySelect("("+nteInventoryTarget(v(1, 1), 1, "a", relation, 1)+")", "("+rte+")", "<>", ref)
	case "join", "lateral":
		left := nteInventoryRelation(relation, "s", 1)
		right := nteInventoryRelation(relation, "t", 2)
		jointype, rightcols, names := 1, "(i 1 2)", "(\"a\" \"b\" \"a\" \"b\")"
		nullable := func(expression string) string {
			return strings.Replace(expression, ":varnullingrels (b)", ":varnullingrels (b 3)", 1)
		}
		rightTarget := nullable(v(2, 1))
		aliases := "(" + v(1, 1) + " " + v(1, 2) + " " + nullable(v(2, 1)) + " " + nullable(v(2, 2)) + ")"
		permissions := "(" + nteInventoryPermission(relation, "(b 8)") + " " + nteInventoryPermission(relation, "(b 8)") + ")"
		condition := fixture.NodeTreeIntOp(96, 16, v(1, 1), v(2, 1))
		origin := relation
		if name == "lateral" {
			jointype, rightcols, names = 0, "(i 1)", "(\"a\" \"b\" \"b\")"
			call := strings.Replace(fixture.NodeTreeFunction(1067, 23, 0, 0, one, v(1, 1)), ":funcretset false", ":funcretset true", 1)
			right = nteInventoryFunction(call, "t", "(\"b\")", true, false)
			rightTarget, origin, condition = v(2, 1), 0, "<>"
			aliases = "(" + v(1, 1) + " " + v(1, 2) + " " + v(2, 1) + ")"
			permissions = "(" + nteInventoryPermission(relation, "(b 8)") + ")"
		}
		join := fmt.Sprintf("{RANGETBLENTRY :alias <> :eref {ALIAS :aliasname unnamed_join :colnames %s} :rtekind 2 :jointype %d :joinmergedcols 0 :joinaliasvars %s :joinleftcols (i 1 2) :joinrightcols %s :join_using_alias <> :lateral false :inFromCl true :securityQuals <>}", names, jointype, aliases, rightcols)
		from := fmt.Sprintf("({JOINEXPR :jointype %d :isNatural false :larg {RANGETBLREF :rtindex 1} :rarg {RANGETBLREF :rtindex 2} :usingClause <> :join_using_alias <> :quals %s :alias <> :rtindex 3})", jointype, condition)
		targets := "(" + nteInventoryTarget(v(1, 1), 1, "a", relation, 1) + " " + nteInventoryTarget(rightTarget, 2, "b", origin, 1) + ")"
		if name == "lateral" {
			targets = "(" + nteInventoryTarget(v(1, 1), 1, "a", relation, 1) + " " + nteInventoryTarget(rightTarget, 2, "b", 0, 0) + ")"
		}
		query = nteInventorySelect(targets, "("+left+" "+right+" "+join+")", permissions, from)
	case "function_from":
		call := strings.Replace(fixture.NodeTreeFunction(1067, 23, 0, 0, one, two), ":funcretset false", ":funcretset true", 1)
		rte := nteInventoryFunction(call, "g", "(\"n\" \"o\")", false, true)
		query = nteInventorySelect("("+nteInventoryTarget(v(1, 1), 1, "n", 0, 0)+")", "("+rte+")", "<>", ref)
	case "whole_row":
		whole := fixture.NodeTreeVar(1, 0, rowType, 0)
		tableOID := fixture.NodeTreeVar(1, -6, 26, 0)
		targets := "(" + nteInventoryTarget(whole, 1, "v", relation, 0) + " " + nteInventoryTarget(tableOID, 2, "relation", relation, -6) + ")"
		query = nteInventorySelect(targets, "("+nteInventoryRelation(relation, "s", 1)+")", "("+nteInventoryPermission(relation, "(b 1 7)")+")", ref)
	case "scalar_subquery":
		child := nteInventorySourceSelect(relation, 1, "a")
		count := strings.Replace(fixture.NodeTreeFunction(481, 20, 0, 0, one), ":funcformat 0", ":funcformat 2", 1)
		child = strings.Replace(child, ":limitCount <>", ":limitCount "+count, 1)
		expression := "{SUBLINK :subLinkType 4 :subLinkId 0 :testexpr <> :operName <> :subselect " + child + " :location -1}"
		query = nteInventorySelect("("+nteInventoryTarget(expression, 1, "v", 0, 0)+")", "<>", "<>", "<>")
		query = strings.Replace(query, ":hasSubLinks false", ":hasSubLinks true", 1)
	case "cte":
		child := nteInventorySourceSelect(relation, 1, "a")
		child = strings.Replace(child, ":canSetTag true", ":canSetTag false", 1)
		cte := "({COMMONTABLEEXPR :ctename c :aliascolnames <> :ctematerialized 1 :ctequery " + child + " :search_clause <> :cycle_clause <> :location -1 :cterecursive false :cterefcount 1 :ctecolnames (\"a\") :ctecoltypes (o 23) :ctecoltypmods (i -1) :ctecolcollations (o 0)})"
		rte := "{RANGETBLENTRY :alias <> :eref {ALIAS :aliasname c :colnames (\"a\")} :rtekind 6 :ctename c :ctelevelsup 0 :self_reference false :coltypes (o 23) :coltypmods (i -1) :colcollations (o 0) :lateral false :inFromCl true :securityQuals <>}"
		query = nteInventorySelect("("+nteInventoryTarget(v(1, 1), 1, "a", relation, 1)+")", "("+rte+")", "<>", ref)
		query = strings.Replace(query, ":cteList <>", ":cteList "+cte, 1)
	case "union", "intersect", "except":
		left, right := nteInventorySourceSelect(relation, 1, "a"), nteInventorySourceSelect(relation, 2, "b")
		rtable := "(" + nteInventorySubqueryRTE(left, "*SELECT* 1", "(\"a\")", "") + " " + nteInventorySubqueryRTE(right, "*SELECT* 2", "(\"b\")", "") + ")"
		// outToken escapes the internal alias's embedded space.
		rtable = strings.ReplaceAll(strings.ReplaceAll(rtable, "aliasname *SELECT* 1", "aliasname *SELECT*\\ 1"), "aliasname *SELECT* 2", "aliasname *SELECT*\\ 2")
		// Set-operation leaves are not FROM-clause items (analyze.c:2160).
		// Match only their unused permission slot, not the child relation RTEs.
		rtable = strings.ReplaceAll(rtable, ":perminfoindex 0 :lateral false :inFromCl true", ":perminfoindex 0 :lateral false :inFromCl false")
		op, all := 1, false
		if name == "intersect" {
			op, all = 2, true
		}
		if name == "except" {
			op = 3
		}
		// INTERSECT ALL also retains duplicate-grouping equality metadata.
		groups := "({SORTGROUPCLAUSE :tleSortGroupRef 0 :eqop 96 :sortop 97 :reverse_sort false :nulls_first false :hashable true})"
		set := fmt.Sprintf("{SETOPERATIONSTMT :op %d :all %t :larg {RANGETBLREF :rtindex 1} :rarg {RANGETBLREF :rtindex 2} :colTypes (o 23) :colTypmods (i -1) :colCollations (o 0) :groupClauses %s}", op, all, groups)
		query = nteInventorySelect("("+nteInventoryTarget(v(1, 1), 1, "a", 0, 0)+")", rtable, "<>", "<>", ":setOperations <>", ":setOperations "+set)
	case "xml_table":
		// parse_clause.c:690-880 coerces UNKNOWN row/path to text and the
		// document to XML, preserving an explicit null default-list entry.
		document := "{CONST :consttype 142 :consttypmod -1 :constcollid 0 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 19 [ 76 0 0 0 60 114 62 60 118 62 49 60 47 118 62 60 47 114 62 ]}"
		row := "{CONST :consttype 25 :consttypmod -1 :constcollid 100 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 8 [ 32 0 0 0 47 114 47 118 ]}"
		path := "{CONST :consttype 25 :consttypmod -1 :constcollid 100 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 5 [ 20 0 0 0 46 ]}"
		table := "{TABLEFUNC :functype 0 :ns_uris <> :ns_names <> :docexpr " + document + " :rowexpr " + row + " :colnames (\"v\") :coltypes (o 23) :coltypmods (i -1) :colcollations (o 0) :colexprs (" + path + ") :coldefexprs (<>) :colvalexprs <> :passingvalexprs <> :notnulls (b) :plan <> :ordinalitycol -1 :location -1}"
		rte := "{RANGETBLENTRY :alias {ALIAS :aliasname x :colnames <>} :eref {ALIAS :aliasname x :colnames (\"v\")} :rtekind 4 :tablefunc " + table + " :lateral false :inFromCl true :securityQuals <>}"
		query = nteInventorySelect("("+nteInventoryTarget(v(1, 1), 1, "v", 0, 0)+")", "("+rte+")", "<>", ref)
	case "json_aggregate":
		expression := nteInventoryJSONArrayAggregate(v(1, 1), v(1, 2))
		query = nteInventorySelect("("+nteInventoryTarget(expression, 1, "v", 0, 0)+")", "("+nteInventoryRelation(relation, "", 1)+")", "("+nteInventoryPermission(relation, "(b 8 9)")+")", ref)
		query = strings.Replace(query, ":hasAggs false", ":hasAggs true", 1)
	case "json_array_query":
		// parse_expr.c:3771-3837 rewrites to an EXPR_SUBLINK containing
		// JSON_ARRAYAGG(q.a) over the original source query aliased q(a).
		child := nteInventorySourceSelect(relation, 1, "a")
		rte := nteInventorySubqueryRTE(child, "q", "(\"a\")", "(\"a\")")
		aggregate := nteInventoryJSONArrayAggregate(v(1, 1), "")
		middle := nteInventorySelect("("+nteInventoryTarget(aggregate, 1, "json_arrayagg", 0, 0)+")", "("+rte+")", "<>", ref)
		middle = strings.Replace(middle, ":hasAggs false", ":hasAggs true", 1)
		expression := "{SUBLINK :subLinkType 4 :subLinkId 0 :testexpr <> :operName <> :subselect " + middle + " :location -1}"
		query = nteInventorySelect("("+nteInventoryTarget(expression, 1, "v", 0, 0)+")", "<>", "<>", "<>")
		query = strings.Replace(query, ":hasSubLinks false", ":hasSubLinks true", 1)
	default:
		return "", false
	}
	return "(" + query + ")", true
}

func nteInventoryFunction(call, alias, names string, lateral, ordinal bool) string {
	return fmt.Sprintf("{RANGETBLENTRY :alias {ALIAS :aliasname %s :colnames %s} :eref {ALIAS :aliasname %s :colnames %s} :rtekind 3 :functions ({RANGETBLFUNCTION :funcexpr %s :funccolcount 1 :funccolnames <> :funccoltypes <> :funccoltypmods <> :funccolcollations <> :funcparams (b)}) :funcordinality %t :lateral %t :inFromCl true :securityQuals <>}", alias, names, alias, names, call, ordinal, lateral)
}

// parse_expr.c:3842-4019 and pg_proc.dat:9289 select json_agg_strict6276
// for the grammar's default ABSENT ON NULL. The wrapper has NIL args and an
// actual Aggref in func; ORDER BY arguments remain junk TargetEntries.
func nteInventoryJSONArrayAggregate(value, order string) string {
	args := "(" + nteInventoryTarget(value, 1, "<>", 0, 0)
	sort := "<>"
	if order != "" {
		junk := strings.Replace(nteInventoryTarget(order, 2, "<>", 0, 0), ":ressortgroupref 0", ":ressortgroupref 1", 1)
		junk = strings.Replace(junk, ":resjunk false", ":resjunk true", 1)
		args += " " + junk
		sort = "({SORTGROUPCLAUSE :tleSortGroupRef 1 :eqop 96 :sortop 97 :reverse_sort false :nulls_first false :hashable true})"
	}
	args += ")"
	aggregate := "{AGGREF :aggfnoid 6276 :aggtype 114 :aggcollid 0 :inputcollid 0 :aggtranstype 0 :aggargtypes (o 23) :aggdirectargs <> :args " + args + " :aggorder " + sort + " :aggdistinct <> :aggfilter <> :aggstar false :aggvariadic false :aggkind n :aggpresorted false :agglevelsup 0 :aggsplit 0 :aggno -1 :aggtransno -1 :location -1}"
	return "{JSONCONSTRUCTOREXPR :type 4 :args <> :func " + aggregate + " :coercion <> :returning {JSONRETURNING :format {JSONFORMAT :format_type 1 :encoding 0 :location -1} :typid 114 :typmod -1} :absent_on_null true :unique false :location -1}"
}
