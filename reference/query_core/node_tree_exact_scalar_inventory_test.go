package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceNodeTreeExactRepresentationExpressionInventory(t *testing.T) {
	for _, tc := range []struct {
		name, expression string
	}{
		{"identity_user", "CURRENT_USER"},
		{"identity_session", "SESSION_USER"},
		{"current_date", "CURRENT_DATE"},
		{"current_time", "CURRENT_TIME(2)"},
		{"local_time", "LOCALTIME(2)"},
		{"local_timestamp", "LOCALTIMESTAMP(2)"},
		{"field", "(ROW(1,'é')::nte_pair).a"},
		{"row_equal", "ROW(a,1)=ROW(1,a)"},
		{"row_not_equal", "ROW(a,1)<>ROW(1,a)"},
		{"not_distinct", "a IS NOT DISTINCT FROM 1"},
		{"between", "a BETWEEN 1 AND 2"},
		{"not_between", "a NOT BETWEEN 1 AND 2"},
		{"bitwise", "a&1"},
		{"like", "s LIKE 'é%'"},
		{"timezone", "TIMESTAMP '2000-01-01' AT TIME ZONE 'UTC'"},
		{"selected_user_routine", "nte_callee(a)"},
		{"range_constructor", "nte_span(a,2)"},
		{"empty_array", "ARRAY[]::integer[]"},
		{"multidimensional_array", "ARRAY[ARRAY[a,1],ARRAY[1,a]]"},
		{"json_predicate", "s IS JSON OBJECT WITH UNIQUE KEYS"},
		{"json_array", "JSON_ARRAY(a NULL ON NULL)"},
		{"json_object", "JSON_OBJECT('é':a ABSENT ON NULL WITH UNIQUE KEYS)"},
		{"dormant_effect", "CASE WHEN false THEN nextval('nte_dormant') ELSE 1 END"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					if tc.name == "range_constructor" {
						fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec("CREATE TYPE nte_span AS RANGE(SUBTYPE=int4)", 0))
					}
					for _, query := range []string{"CREATE TYPE nte_pair AS(a integer,b text)", "CREATE TABLE nte_source(a integer,s text)", "CREATE SEQUENCE nte_dormant START 101", "CREATE FUNCTION nte_callee(v integer) RETURNS integer RETURN v+1", "CREATE VIEW nte_inventory AS SELECT " + tc.expression + " AS v FROM nte_source"} {
						fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec(query, 0))
					}
					fixture.NodeTreeRoutes(t, p, b, "SELECT ev_action FROM pg_rewrite WHERE ev_class='nte_inventory'::regclass AND rulename='_RETURN'", nteScalarInventoryPayload(t, p, b, tc.name), nil, "")
					fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Select("SELECT nextval('nte_dormant') AS v", []string{"v"}, []string{"INT8"}, [][]any{{int64(101)}}))
				})
			}
		})
	}
}
