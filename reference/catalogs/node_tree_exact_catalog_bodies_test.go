package reference_test

import (
	"fmt"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

func nteDescriptionBody(owner int64) string {
	classColumns := []string{"oid", "relname", "relnamespace", "reltype", "reloftype", "relowner", "relam", "relfilenode", "reltablespace", "relpages", "reltuples", "relallvisible", "relallfrozen", "reltoastrelid", "relhasindex", "relisshared", "relpersistence", "relkind", "relnatts", "relchecks", "relhasrules", "relhastriggers", "relhassubclass", "relrowsecurity", "relforcerowsecurity", "relispopulated", "relreplident", "relispartition", "relrewrite", "relfrozenxid", "relminmxid", "relacl", "reloptions", "relpartbound"}
	v := func(n int, typ, coll int64) string { return fixture.NodeTreeVar(1, n, typ, coll) }
	param := func(n int, typ, coll int64) string { return fixture.NodeTreeParameter(n, typ, coll) }
	relation, attr, name, selected := int64(2609), 4, "pg_description", "(b 8 9 10 11)"
	columns := []string{"objoid", "classoid", "objsubid", "description"}
	if owner == 1348 {
		selected = "(b 8 10 11)"
	}
	if owner == 1993 {
		relation, attr, name, selected, columns = 2396, 3, "pg_shdescription", "(b 8 9 10)", []string{"objoid", "classoid", "description"}
	}
	clauses := []string{nteOperator(607, 184, 16, 0, 0, v(1, 26, 0), param(1, 26, 0))}
	sublinks := owner == 1215 || owner == 1993
	if sublinks {
		pgcatalog := nteRelabel(fixture.NodeTreeIntDatum(4089, 4, "11 0 0 0 0 0 0 0"), 26, 0, 2)
		qual := nteBoolAnd(nteOperator(93, 62, 16, 0, 950, v(2, 19, 950), param(2, 19, 950)), nteOperator(607, 184, 16, 0, 0, v(3, 26, 0), pgcatalog))
		query := nteSelectQuery(nteList(nteRelationRTE(1259, "pg_class", "", classColumns, 1, true, true)), nteList(ntePermission(1259, true, "(b 8 9 10)")), nteList(nteReference(1)), qual, []string{nteTarget(v(1, 26, 0), 1, "oid", 1259, 1, 0, false)}, false)
		clauses = append(clauses, nteOperator(607, 184, 16, 0, 0, v(2, 26, 0), nteSubLink(4, query)))
	} else if owner == 1216 {
		pgclass := nteRelabel(fixture.NodeTreeIntDatum(2205, 4, "-21 4 0 0 0 0 0 0"), 26, 0, 2)
		clauses = append(clauses, nteOperator(607, 184, 16, 0, 0, v(2, 26, 0), pgclass))
	}
	if owner != 1993 {
		right := fixture.NodeTreeIntDatum(23, 4, "0 0 0 0 0 0 0 0")
		if owner == 1216 {
			right = param(2, 23, 0)
		}
		clauses = append(clauses, nteOperator(96, 65, 16, 0, 0, v(3, 23, 0), right))
	}
	query := nteSelectQuery(nteList(nteRelationRTE(relation, name, "", columns, 1, true, true)), nteList(ntePermission(relation, true, selected)), nteList(nteReference(1)), nteBoolAnd(clauses...), []string{nteTarget(v(attr, 25, 950), 1, "description", relation, attr, 0, false)}, sublinks)
	return "((" + query + "))"
}

func nteDebugBody(explicit bool) string {
	v := func(r, a int, typ, coll int64) string { return fixture.NodeTreeVar(r, a, typ, coll) }
	setFunction := func(oid, result, input int64, args ...string) string {
		return strings.Replace(fixture.NodeTreeFunction(oid, result, 0, input, args...), ":funcretset false", ":funcretset true", 1)
	}
	if !explicit {
		columns := []string{"alias", "description", "token", "dictionaries", "dictionary", "lexemes"}
		types, collations := []int64{25, 25, 25, 3770, 3769, 1009}, []int64{100, 100, 100, 0, 0, 100}
		targets := make([]string, 6)
		for i := range targets {
			targets[i] = nteTarget(v(1, i+1, types[i], collations[i]), i+1, columns[i], 0, 0, 0, false)
		}
		function := setFunction(6183, 2249, 100, fixture.NodeTreeFunction(3759, 3734, 0, 0), fixture.NodeTreeParameter(1, 25, 100))
		return "((" + nteSelectQuery(nteList(nteFunctionRTE("ts_debug", "", columns, function)), "<>", nteList(nteReference(1)), "<>", targets, false) + "))"
	}
	config := nteRelabel(fixture.NodeTreeParameter(1, 3734, 0), 26, 0, 2)
	parserQuery := nteSelectQuery(nteList(nteRelationRTE(3602, "pg_ts_config", "", []string{"oid", "cfgname", "cfgnamespace", "cfgowner", "cfgparser"}, 1, true, true)), nteList(ntePermission(3602, true, "(b 8 12)")), nteList(nteReference(1)), nteOperator(607, 184, 16, 0, 0, v(1, 1, 26, 0), config), []string{nteTarget(v(1, 5, 26, 0), 1, "cfgparser", 3602, 5, 0, false)}, false)
	parseRTE := nteFunctionRTE("", "parse", []string{"tokid", "token"}, setFunction(3715, 2249, 100, nteSubLink(4, parserQuery), fixture.NodeTreeParameter(2, 25, 100)))
	ttRTE := nteFunctionRTE("", "tt", []string{"tokid", "alias", "description"}, setFunction(3713, 2249, 0, nteSubLink(4, parserQuery)))
	mapQuery := func(kind int) string {
		rtable := nteList(nteRelationRTE(3603, "pg_ts_config_map", "m", []string{"mapcfg", "maptokentype", "mapseqno", "mapdict"}, 1, true, true))
		qualification := nteBoolAnd(nteOperator(607, 184, 16, 0, 0, v(1, 1, 26, 0), config), nteOperator(96, 65, 16, 0, 0, v(1, 2, 23, 0), nteVarLevel(1, 1, 23, 0, 1)))
		mapdict := nteRelabel(v(1, 4, 26, 0), 3769, 0, 1)
		lex := fixture.NodeTreeFunction(3723, 1009, 100, 100, nteRelabel(v(1, 4, 26, 0), 3769, 0, 2), nteVarLevel(1, 2, 25, 100, 1))
		first, name := mapdict, "mapdict"
		if kind == 2 {
			first, name = lex, "ts_lexize"
		}
		targets := []string{nteTarget(first, 1, name, 0, 0, 0, false)}
		var sort string
		if kind == 0 {
			targets = append(targets, nteTarget(v(1, 3, 23, 0), 2, "<>", 0, 0, 1, true))
			sort = "({SORTGROUPCLAUSE :tleSortGroupRef 1 :eqop 96 :sortop 97 :reverse_sort false :nulls_first false :hashable true})"
		} else {
			nullTest := "{NULLTEST :arg " + lex + " :nulltesttype 0 :argisrow false :location -1}"
			targets = append(targets, nteTarget(nullTest, 2, "<>", 0, 0, 1, true), nteTarget(v(1, 3, 23, 0), 3, "<>", 0, 0, 2, true))
			sort = "({SORTGROUPCLAUSE :tleSortGroupRef 1 :eqop 91 :sortop 58 :reverse_sort false :nulls_first false :hashable true} {SORTGROUPCLAUSE :tleSortGroupRef 2 :eqop 96 :sortop 97 :reverse_sort false :nulls_first false :hashable true})"
		}
		query := nteSelectQuery(rtable, nteList(ntePermission(3603, true, "(b 8 9 10 11)")), nteList(nteReference(1)), qualification, targets, false)
		query = strings.Replace(query, ":sortClause <>", ":sortClause "+sort, 1)
		if kind != 0 {
			limit := strings.Replace(fixture.NodeTreeFunction(481, 20, 0, 0, fixture.NodeTreeIntOne), ":funcformat 0", ":funcformat 2", 1)
			query = strings.Replace(query, ":limitCount <>", ":limitCount "+limit, 1)
		}
		return query
	}
	targets := []string{nteTarget(v(2, 2, 25, 100), 1, "alias", 0, 0, 0, false), nteTarget(v(2, 3, 25, 100), 2, "description", 0, 0, 0, false), nteTarget(v(1, 2, 25, 100), 3, "token", 0, 0, 0, false), nteTarget(nteSubLink(6, mapQuery(0)), 4, "dictionaries", 0, 0, 0, false), nteTarget(nteSubLink(4, mapQuery(1)), 5, "dictionary", 0, 0, 0, false), nteTarget(nteSubLink(4, mapQuery(2)), 6, "lexemes", 0, 0, 0, false)}
	qualification := nteOperator(96, 65, 16, 0, 0, v(2, 1, 23, 0), v(1, 1, 23, 0))
	return "((" + nteSelectQuery(nteList(parseRTE, ttRTE), "<>", nteList(nteReference(1), nteReference(2)), qualification, targets, true) + "))"
}

func TestReferenceNodeTreeExactRepresentationBuiltinQueries(t *testing.T) {
	for _, owner := range []int64{1215, 1216, 1348, 1993, 6183, 6184} {
		t.Run(fmt.Sprint(owner), func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					payload := ""
					if owner == 6183 || owner == 6184 {
						payload = nteDebugBody(owner == 6183)
					} else {
						payload = nteDescriptionBody(owner)
					}
					fixture.NodeTreeRoutes(t, p, b, fmt.Sprintf("SELECT prosqlbody FROM pg_proc WHERE oid=%d", owner), payload, nil, "")
				})
			}
		})
	}
}
