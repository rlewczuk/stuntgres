package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceInfoDomainArrays(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, backend := range p.Backends() {
		t.Run(backend.Name, func(t *testing.T) {
			conn, err := backend.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, conn, backend.Recorder, s) }
			run(fixture.Exec("SET TIME ZONE 'UTC'", 0))
			run(fixture.Exec("SET DateStyle='ISO, MDY'", 0))
			for _, tc := range []struct {
				domain, literal, arrayLiteral     string
				database, raw                     string
				aggregate, constructor, arrayCast string
			}{
				{"sql_identifier", "'a'", "{a,b}", "_SQL_IDENTIFIER", "_NAME", "{a}", "{a}", "{a,b}"},
				{"character_data", "'a'", "{a,b}", "_CHARACTER_DATA", "_VARCHAR", "{a}", "{a}", "{a,b}"},
				{"cardinal_number", "1", "{1,2}", "_CARDINAL_NUMBER", "_INT4", "{1}", "{1}", "{1,2}"},
				{"yes_or_no", "'YES'", "{YES,NO}", "_YES_OR_NO", "_VARCHAR", "{YES}", "{YES}", "{YES,NO}"},
				{"time_stamp", "'2020-01-01 00:00:00+00'", `{"2020-01-01 00:00:00+00"}`, "_TIME_STAMP", "_TIMESTAMPTZ", `{"2020-01-01 00:00:00+00"}`, `{"2020-01-01 00:00:00+00"}`, `{"2020-01-01 00:00:00+00"}`},
			} {
				metadata := tc.database
				if backend.PG {
					// The oracle keeps the companion OIDs; lib/pq's static
					// oid.TypeName cannot name the information_schema types.
					metadata = ""
				}
				for _, q := range []struct{ query, want string }{
					{"SELECT array_agg(" + tc.literal + "::information_schema." + tc.domain + ") AS a", tc.aggregate},
					{"SELECT ARRAY[" + tc.literal + "::information_schema." + tc.domain + "] AS a", tc.constructor},
					{"SELECT '" + tc.arrayLiteral + "'::information_schema." + tc.domain + "[] AS a", tc.arrayCast},
				} {
					s := fixture.ArrayReferenceSelect(q.query, []string{"a"}, []string{metadata}, []string{tc.raw}, [][]any{{q.want}}, backend.PG)
					run(s)
					run(fixture.Prepared(s))
				}
			}
			columnsMetadata := "_SQL_IDENTIFIER"
			if backend.PG {
				columnsMetadata = ""
			}
			const columnsQuery = "SELECT array_agg(column_name ORDER BY ordinal_position) AS a FROM information_schema.columns WHERE table_schema='information_schema' AND table_name='tables'"
			const columnsValue = "{table_catalog,table_schema,table_name,table_type,self_referencing_column_name,reference_generation,user_defined_type_catalog,user_defined_type_schema,user_defined_type_name,is_insertable_into,is_typed,commit_action}"
			columns := fixture.ArrayReferenceSelect(columnsQuery, []string{"a"}, []string{columnsMetadata}, []string{"_NAME"}, [][]any{{columnsValue}}, backend.PG)
			run(columns)
			run(fixture.Prepared(columns))
			const pgTypeQuery = "SELECT t.oid::text AS dom,t.typname::text AS domname,t.typarray::text AS arr,a.typelem::text AS elem,t.typtype::text AS domkind,t.typcategory::text AS domcat,a.typtype::text AS arrkind,a.typcategory::text AS arrcat FROM pg_type t JOIN pg_type a ON a.oid=t.typarray WHERE t.oid IN (13248,13246,13243,13256,13254) ORDER BY t.oid"
			pgTypes := fixture.Select(pgTypeQuery,
				[]string{"dom", "domname", "arr", "elem", "domkind", "domcat", "arrkind", "arrcat"},
				[]string{"TEXT", "TEXT", "TEXT", "TEXT", "TEXT", "TEXT", "TEXT", "TEXT"},
				[][]any{
					{"13243", "cardinal_number", "13242", "13243", "d", "N", "b", "A"},
					{"13246", "character_data", "13245", "13246", "d", "S", "b", "A"},
					{"13248", "sql_identifier", "13247", "13248", "d", "S", "b", "A"},
					{"13254", "time_stamp", "13253", "13254", "d", "D", "b", "A"},
					{"13256", "yes_or_no", "13255", "13256", "d", "S", "b", "A"},
				})
			run(pgTypes)
			run(fixture.Prepared(pgTypes))
		})
	}
}
