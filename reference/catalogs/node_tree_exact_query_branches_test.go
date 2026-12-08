package reference_test

import (
	"fmt"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceNodeTreeExactRepresentationQueryBranches(t *testing.T) {
	for _, branch := range []string{"source", "filter", "sort", "distinct", "distinct_on", "limit", "aggregate", "window", "row_lock"} {
		t.Run(branch, func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					nodeTreeExec(t, p, b, "CREATE TABLE nte_query_source(a integer)")
					var relation int64
					if err := b.DB.QueryRowContext(p.Ctx, "SELECT 'nte_query_source'::regclass::oid").Scan(&relation); err != nil {
						t.Fatal(err)
					}
					v := fixture.NodeTreeVar(1, 1, 23, 0)
					projection, suffix, qual := "a", "", "<>"
					target := nteTarget(v, 1, "a", relation, 1, 0, false)
					selected := "(b 8)"
					sort := "({SORTGROUPCLAUSE :tleSortGroupRef 1 :eqop 96 :sortop 97 :reverse_sort false :nulls_first false :hashable true})"
					switch branch {
					case "filter":
						suffix, qual = " WHERE a>1", fixture.NodeTreeIntOp(521, 16, v, fixture.NodeTreeIntOne)
					case "sort":
						suffix = " ORDER BY a"
					case "distinct":
						projection = "DISTINCT a"
					case "distinct_on":
						projection, suffix = "DISTINCT ON(a) a", " ORDER BY a"
					case "limit":
						suffix = " LIMIT 1 OFFSET 0"
					case "aggregate":
						projection, selected = "count(*)", "(b)"
						aggregate := "{AGGREF :aggfnoid 2803 :aggtype 20 :aggcollid 0 :inputcollid 0 :aggtranstype 0 :aggargtypes <> :aggdirectargs <> :args <> :aggorder <> :aggdistinct <> :aggfilter <> :aggstar true :aggvariadic false :aggkind n :aggpresorted false :agglevelsup 0 :aggsplit 0 :aggno -1 :aggtransno -1 :location -1}"
						target = nteTarget(aggregate, 1, "count", 0, 0, 0, false)
					case "window":
						projection, selected = "row_number() OVER()", "(b)"
						window := "{WINDOWFUNC :winfnoid 3100 :wintype 20 :wincollid 0 :inputcollid 0 :args <> :aggfilter <> :runCondition <> :winref 1 :winstar false :winagg false :location -1}"
						target = nteTarget(window, 1, "row_number", 0, 0, 0, false)
					case "row_lock":
						suffix = " FOR UPDATE"
					}
					if branch == "sort" || branch == "distinct" || branch == "distinct_on" {
						target = nteTarget(v, 1, "a", relation, 1, 1, false)
					}
					query := nteSelectQuery(nteList(nteRelationRTE(relation, "nte_query_source", "", []string{"a"}, 1, true, true)), nteList(ntePermission(relation, true, selected)), nteList(nteReference(1)), qual, []string{target}, false)
					switch branch {
					case "sort":
						query = strings.Replace(query, ":sortClause <>", ":sortClause "+sort, 1)
					case "distinct":
						query = strings.Replace(query, ":distinctClause <>", ":distinctClause "+sort, 1)
					case "distinct_on":
						query = strings.Replace(query, ":hasDistinctOn false", ":hasDistinctOn true", 1)
						query = strings.Replace(query, ":distinctClause <>", ":distinctClause "+sort, 1)
						query = strings.Replace(query, ":sortClause <>", ":sortClause "+sort, 1)
					case "limit":
						implicit := func(child string) string {
							return strings.Replace(fixture.NodeTreeFunction(481, 20, 0, 0, child), ":funcformat 0", ":funcformat 2", 1)
						}
						query = strings.Replace(query, ":limitOffset <>", ":limitOffset "+implicit(fixture.NodeTreeIntDatum(23, 4, "0 0 0 0 0 0 0 0")), 1)
						query = strings.Replace(query, ":limitCount <>", ":limitCount "+implicit(fixture.NodeTreeIntOne), 1)
					case "aggregate":
						query = strings.Replace(query, ":hasAggs false", ":hasAggs true", 1)
					case "window":
						query = strings.Replace(query, ":hasWindowFuncs false", ":hasWindowFuncs true", 1)
						query = strings.Replace(query, ":windowClause <>", ":windowClause ({WINDOWCLAUSE :name <> :refname <> :partitionClause <> :orderClause <> :frameOptions 1058 :startOffset <> :endOffset <> :startInRangeFunc 0 :endInRangeFunc 0 :inRangeColl 0 :inRangeAsc false :inRangeNullsFirst false :winref 1 :copiedOrder false})", 1)
					case "row_lock":
						query = strings.Replace(query, ":hasForUpdate false", ":hasForUpdate true", 1)
						query = strings.Replace(query, ":requiredPerms 2", ":requiredPerms 6", 1)
						query = strings.Replace(query, ":rellockmode 1", ":rellockmode 2", 1)
						query = strings.Replace(query, ":rowMarks <>", ":rowMarks ({ROWMARKCLAUSE :rti 1 :strength 4 :waitPolicy 0 :pushedDown false})", 1)
					}
					nodeTreeExec(t, p, b, "CREATE VIEW nte_query AS SELECT "+projection+" FROM nte_query_source"+suffix)
					fixture.NodeTreeRoutes(t, p, b, "SELECT ev_action FROM pg_rewrite WHERE ev_class='nte_query'::regclass", "("+query+")", nil, "")
					fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Select("SELECT count(*) AS n FROM nte_query_source", []string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))
					if relation <= 0 {
						t.Fatal(fmt.Sprint(relation))
					}
				})
			}
		})
	}
}
