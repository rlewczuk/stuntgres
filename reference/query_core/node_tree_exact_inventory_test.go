package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

// Every admitted branch below has a complete independent released image.
func TestReferenceNodeTreeExactRepresentationQueryInventory(t *testing.T) {
	for _, tc := range []struct {
		name, query string
	}{
		{"values", "SELECT v FROM (VALUES(1),(2)) s(v)"},
		{"derived", "SELECT a FROM (SELECT a FROM nte_source) s"},
		{"join", "SELECT s.a,t.a AS b FROM nte_source s LEFT JOIN nte_source t ON s.a=t.a"},
		{"lateral", "SELECT s.a,t.b FROM nte_source s CROSS JOIN LATERAL generate_series(1,s.a) t(b)"},
		{"cte", "WITH c AS MATERIALIZED(SELECT a FROM nte_source) SELECT a FROM c"},
		{"recursive", "WITH RECURSIVE r(n) AS(SELECT 1 UNION ALL SELECT n+1 FROM r WHERE n<2) SELECT n FROM r"},
		{"search", "WITH RECURSIVE r(n) AS(SELECT 1 UNION ALL SELECT n+1 FROM r WHERE n<2) SEARCH DEPTH FIRST BY n SET ordering SELECT n FROM r"},
		{"cycle", "WITH RECURSIVE r(n) AS(SELECT 1 UNION ALL SELECT n FROM r) CYCLE n SET cyc USING path SELECT n FROM r"},
		{"union", "SELECT a FROM nte_source UNION SELECT b FROM nte_source"},
		{"intersect", "SELECT a FROM nte_source INTERSECT ALL SELECT b FROM nte_source"},
		{"except", "SELECT a FROM nte_source EXCEPT SELECT b FROM nte_source"},
		{"grouping", "SELECT a,GROUPING(a) AS g,count(*) AS n FROM nte_source GROUP BY GROUPING SETS((a),())"},
		{"ordered_aggregate", "SELECT array_agg(a ORDER BY b) FILTER(WHERE a>0) AS v FROM nte_source"},
		{"distinct_aggregate", "SELECT count(DISTINCT a) AS v FROM nte_source"},
		{"window_frame", "SELECT sum(a) OVER(ORDER BY b ROWS BETWEEN 1 PRECEDING AND CURRENT ROW) AS v FROM nte_source"},
		{"with_ties", "SELECT a FROM nte_source ORDER BY a FETCH FIRST 1 ROW WITH TIES"},
		{"sublinks", "SELECT a FROM nte_source s WHERE EXISTS(SELECT 1 FROM nte_source t WHERE t.b=s.a) AND a=ANY(SELECT b FROM nte_source) AND a>ALL(SELECT b FROM nte_source)"},
		{"scalar_subquery", "SELECT (SELECT a FROM nte_source LIMIT 1) AS v"},
		{"function_from", "SELECT n FROM generate_series(1,2) WITH ORDINALITY AS g(n,o)"},
		{"whole_row", "SELECT s AS v,s.tableoid AS relation FROM nte_source s"},
		{"xml_table", "SELECT x.v FROM XMLTABLE('/r/v' PASSING '<r><v>1</v></r>' COLUMNS v integer PATH '.') x"},
		{"json_table", "SELECT j.v FROM JSON_TABLE('[1]','$[*]' COLUMNS(v integer PATH '$')) j"},
		{"json_array_query", "SELECT JSON_ARRAY(SELECT a FROM nte_source) AS v"},
		{"json_aggregate", "SELECT JSON_ARRAYAGG(a ORDER BY b) AS v FROM nte_source"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					for _, query := range []string{"CREATE TABLE nte_source(a integer,b integer)", "CREATE VIEW nte_inventory AS " + tc.query} {
						fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec(query, 0))
					}
					const acquisition = "SELECT ev_action FROM pg_rewrite WHERE ev_class='nte_inventory'::regclass AND rulename='_RETURN'"
					var relation, rowType int64
					if err := b.DB.QueryRowContext(p.Ctx, "SELECT oid,reltype FROM pg_class WHERE oid='nte_source'::regclass").Scan(&relation, &rowType); err != nil {
						t.Fatal(err)
					}
					if relation <= 0 || rowType <= 0 {
						t.Fatal("actual source identities", relation, rowType)
					}
					payload, complete := nteRelationalInventoryPayload(tc.name, relation, rowType)
					switch tc.name {
					case "window_frame":
						payload, complete = nteWindowFramePayload(relation), true
					case "ordered_aggregate", "distinct_aggregate":
						payload, complete = nteAggregateQueryPayload(relation, tc.name == "ordered_aggregate"), true
					case "with_ties":
						payload, complete = nteWithTiesPayload(relation), true
					case "recursive", "search", "cycle":
						payload, complete = nteRecursiveInventoryPayload(tc.name), true
					case "grouping":
						payload, complete = nteGroupingInventoryPayload(relation), true
					case "sublinks":
						payload, complete = nteSublinksInventoryPayload(relation), true
					case "json_table":
						payload, complete = nteJSONTableInventoryPayload(), true
					}
					if !complete {
						t.Fatal("missing complete Query template", tc.name)
					}
					fixture.NodeTreeRoutes(t, p, b, acquisition, payload, nil, "")
					fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Select("SELECT count(*) AS n FROM nte_source", []string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))
				})
			}
		})
	}
}

func TestReferenceNodeTreeExactRepresentationCommandInventory(t *testing.T) {
	for _, tc := range []struct {
		name, command string
	}{
		{"insert_values", "INSERT INTO nte_target(id,v) VALUES(1,DEFAULT) RETURNING id"},
		{"insert_select", "INSERT INTO nte_target(id,v) SELECT a,b FROM nte_source RETURNING id"},
		{"conflict_nothing", "INSERT INTO nte_target(id) VALUES(1) ON CONFLICT DO NOTHING RETURNING id"},
		{"conflict_update", "INSERT INTO nte_target(id,v) VALUES(1,1) ON CONFLICT(id) DO UPDATE SET v=excluded.v RETURNING id"},
		{"update_from", "UPDATE nte_target t SET v=s.b FROM nte_source s WHERE t.id=s.a RETURNING t.id"},
		{"tuple_assignment", "UPDATE nte_target SET(id,v)=(1,2) RETURNING id"},
		{"array_assignment", "UPDATE nte_target SET items[1]=2 RETURNING id"},
		{"slice_assignment", "UPDATE nte_target SET items[1:2]=ARRAY[1,2] RETURNING id"},
		{"delete_using", "DELETE FROM nte_target t USING nte_source s WHERE t.id=s.a RETURNING t.id"},
		{"returning_old_new", "UPDATE nte_target SET v=1 RETURNING WITH(OLD AS o,NEW AS n) n.id"},
		{"modifying_cte", "WITH changed AS(INSERT INTO nte_target(id) VALUES(1) RETURNING id) SELECT id FROM changed"},
		{"merge", "MERGE INTO nte_target t USING nte_source s ON t.id=s.a WHEN MATCHED AND s.b>0 THEN UPDATE SET v=s.b WHEN MATCHED THEN DELETE WHEN NOT MATCHED THEN INSERT(id,v) VALUES(s.a,s.b) RETURNING t.id"},
		{"merge_source", "MERGE INTO nte_target t USING nte_source s ON t.id=s.a WHEN MATCHED THEN DO NOTHING WHEN NOT MATCHED BY SOURCE THEN DELETE RETURNING t.id"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					for _, query := range []string{"CREATE TABLE nte_source(a integer,b integer)", "CREATE TABLE nte_target(id integer PRIMARY KEY,v integer DEFAULT 1,items integer[])", "CREATE FUNCTION nte_inventory() RETURNS integer BEGIN ATOMIC " + tc.command + "; END"} {
						fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec(query, 0))
					}
					var source, target, targetType int64
					if err := b.DB.QueryRowContext(p.Ctx, "SELECT 'nte_source'::regclass::oid").Scan(&source); err != nil {
						t.Fatal(err)
					}
					if err := b.DB.QueryRowContext(p.Ctx, "SELECT oid,reltype FROM pg_class WHERE oid='nte_target'::regclass").Scan(&target, &targetType); err != nil {
						t.Fatal(err)
					}
					if source <= 0 || target <= 0 || targetType <= 0 {
						t.Fatal("actual command identities", source, target, targetType)
					}
					const acquisition = "SELECT prosqlbody FROM pg_proc WHERE proname='nte_inventory'"
					payload := nteCommandInventoryPayload(tc.name, source, target, targetType)
					fixture.NodeTreeRoutes(t, p, b, acquisition, payload, nil, "")
					fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Select("SELECT count(*) AS n FROM nte_target", []string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))
				})
			}
		})
	}
}
