package core_test

import (
	"context"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqltype"
)

func infoDomainArrayValue(t *testing.T, e *core.Engine, op *session.Operation, query string) (sqltype.ID, string) {
	t.Helper()
	result := enginetest.RoleExecute(t, e, op, query)
	if result.Rows == nil || len(result.Rows.Schema()) != 1 {
		t.Fatalf("%s: missing or wrong-width result", query)
	}
	values := make([]sqltype.Value, 1)
	present, err := result.Rows.Next(context.Background(), values)
	if err != nil || !present {
		t.Fatalf("%s: missing row: %v", query, err)
	}
	text, err := values[0].Type().OutputWithEnvironment(context.Background(), values[0], result.Rows.OutputEnvironment())
	if err != nil {
		t.Fatalf("%s: output: %v", query, err)
	}
	return result.Rows.Schema()[0].Usage.Type.ID(), text
}

func TestInfoDomainArrayValues(t *testing.T) {
	e := engine.New()
	op, done := enginetest.RoleOperation(t, e, "postgres")
	defer done()
	enginetest.RoleExecute(t, e, op, "SET TIME ZONE 'UTC'")
	for _, tc := range []struct {
		name, literal, arrayLiteral       string
		aggregate, constructor, arrayCast string
		element                           sqltype.ID
	}{
		{"sql_identifier", "'a'", "{a,b}", "{a}", "{a}", "{a,b}", 13247},
		{"character_data", "'a'", "{a,b}", "{a}", "{a}", "{a,b}", 13245},
		{"cardinal_number", "1", "{1,2}", "{1}", "{1}", "{1,2}", 13242},
		{"yes_or_no", "'YES'", "{YES,NO}", "{YES}", "{YES}", "{YES,NO}", 13255},
		{"time_stamp", "'2020-01-01 00:00:00+00'", `{"2020-01-01 00:00:00+00"}`, `{"2020-01-01 00:00:00+00"}`, `{"2020-01-01 00:00:00+00"}`, `{"2020-01-01 00:00:00+00"}`, 13253},
	} {
		for _, query := range []struct{ sql, want string }{
			{"SELECT array_agg(" + tc.literal + "::information_schema." + tc.name + ") AS a", tc.aggregate},
			{"SELECT ARRAY[" + tc.literal + "::information_schema." + tc.name + "] AS a", tc.constructor},
			{"SELECT '" + tc.arrayLiteral + "'::information_schema." + tc.name + "[] AS a", tc.arrayCast},
		} {
			id, text := infoDomainArrayValue(t, e, op, query.sql)
			if id != tc.element || text != query.want {
				t.Fatalf("%s: got %d %q want %d %q", query.sql, id, text, tc.element, query.want)
			}
		}
	}
	const columns = "SELECT array_agg(column_name ORDER BY ordinal_position) AS a FROM information_schema.columns WHERE table_schema='information_schema' AND table_name='tables'"
	const columnsValue = "{table_catalog,table_schema,table_name,table_type,self_referencing_column_name,reference_generation,user_defined_type_catalog,user_defined_type_schema,user_defined_type_name,is_insertable_into,is_typed,commit_action}"
	if id, text := infoDomainArrayValue(t, e, op, columns); id != 13247 || text != columnsValue {
		t.Fatalf("columns aggregate: got %d %q", id, text)
	}
}
