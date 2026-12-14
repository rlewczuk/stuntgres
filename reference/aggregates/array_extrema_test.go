package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

// Arrays are ordinary extrema inputs in PostgreSQL: the polymorphic result is
// the argument's array type and ordering is array_cmp, whose per-element
// comparison is demanded only when two non-NULL inputs meet.
func TestReferenceArrayExtrema(t *testing.T) {
	extremaReference(t, func(t *testing.T, p *fixture.Pair, conn *sql.Conn, recorder *fixture.Recorder, pg bool) {
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, conn, recorder, s) }
		for _, tc := range []struct{ call, column, typ, value, name string }{
			{"max(ARRAY['a'::text])", "max", "_TEXT", "{a}", "text[]"},
			{"max(ARRAY['a'::name])", "max", "_NAME", "{a}", "name[]"},
			{"max(ARRAY[1,2])", "max", "_INT4", "{1,2}", "integer[]"},
			{"min(ARRAY['a'::name])", "min", "_NAME", "{a}", "name[]"},
		} {
			query := "SELECT " + tc.call + ",pg_typeof(" + tc.call + ")::text"
			extremaBoth(t, p, conn, recorder, fixture.Select(query, []string{tc.column, "pg_typeof"},
				[]string{tc.typ, "TEXT"}, [][]any{{tc.value, tc.name}}))
		}

		run(fixture.Exec("CREATE TABLE extrema_array_name (id integer, g integer, v name[])", 0))
		run(fixture.Exec("INSERT INTO extrema_array_name VALUES (1,1,'{b,a}'),(2,1,'{a,z}'),(3,2,'{c}'),(4,2,NULL),(5,3,'{}'),(6,3,'{c,NULL}')", 6))
		extremaBoth(t, p, conn, recorder, fixture.Select(
			"SELECT max(v),min(v),pg_typeof(max(v))::text,pg_typeof(min(v))::text FROM extrema_array_name",
			[]string{"max", "min", "pg_typeof", "pg_typeof"},
			[]string{"_NAME", "_NAME", "TEXT", "TEXT"},
			[][]any{{"{c,NULL}", "{}", "name[]", "name[]"}}))
		extremaBoth(t, p, conn, recorder, fixture.Select(
			"SELECT max(v),min(v),pg_typeof(max(v))::text FROM extrema_array_name WHERE FALSE",
			[]string{"max", "min", "pg_typeof"}, []string{"_NAME", "_NAME", "TEXT"},
			[][]any{{nil, nil, "name[]"}}))
		extremaBoth(t, p, conn, recorder, fixture.Select(
			"SELECT g,max(v),min(v) FROM extrema_array_name GROUP BY g ORDER BY g",
			[]string{"g", "max", "min"}, []string{"INT4", "_NAME", "_NAME"}, [][]any{
				{int64(1), "{b,a}", "{a,z}"},
				{int64(2), "{c}", "{c}"},
				{int64(3), "{c,NULL}", "{}"},
			}))
		extremaBoth(t, p, conn, recorder, fixture.Select(
			`SELECT id,min(v) OVER (ORDER BY id ROWS BETWEEN 1 PRECEDING AND CURRENT ROW) AS lo,
       max(v) OVER (ORDER BY id ROWS BETWEEN 1 PRECEDING AND CURRENT ROW) AS hi
FROM extrema_array_name ORDER BY id`,
			[]string{"id", "lo", "hi"}, []string{"INT4", "_NAME", "_NAME"}, [][]any{
				{int64(1), "{b,a}", "{b,a}"},
				{int64(2), "{a,z}", "{b,a}"},
				{int64(3), "{a,z}", "{c}"},
				{int64(4), "{c}", "{c}"},
				{int64(5), "{}", "{}"},
				{int64(6), "{}", "{c,NULL}"},
			}))

		run(fixture.Exec("CREATE TABLE extrema_array_num (id integer, v integer[])", 0))
		run(fixture.Exec("INSERT INTO extrema_array_num VALUES (1,'{3,1}'),(2,'{2,9}'),(3,'{2,2,0}')", 3))
		extremaBoth(t, p, conn, recorder, fixture.Select(
			"SELECT max(v),min(v),pg_typeof(max(v))::text FROM extrema_array_num",
			[]string{"max", "min", "pg_typeof"}, []string{"_INT4", "_INT4", "TEXT"},
			[][]any{{"{3,1}", "{2,2,0}", "integer[]"}}))
		run(fixture.Exec("CREATE TABLE extrema_array_text (id integer, v text[])", 0))
		run(fixture.Exec("INSERT INTO extrema_array_text VALUES (1,'{b}'),(2,'{a,c}'),(3,NULL)", 3))
		extremaBoth(t, p, conn, recorder, fixture.Select(
			"SELECT max(v),min(v),pg_typeof(min(v))::text FROM extrema_array_text",
			[]string{"max", "min", "pg_typeof"}, []string{"_TEXT", "_TEXT", "TEXT"},
			[][]any{{"{b}", "{a,c}", "text[]"}}))

		extremaBoth(t, p, conn, recorder, fixture.Select(
			"SELECT max(ARRAY[1,NULL]),min(ARRAY[1,NULL]),max(ARRAY[NULL,1]),min(ARRAY[NULL,1]),max('{}'::int[]),min('{}'::int[])",
			[]string{"max", "min", "max", "min", "max", "min"},
			[]string{"_INT4", "_INT4", "_INT4", "_INT4", "_INT4", "_INT4"},
			[][]any{{"{1,NULL}", "{1,NULL}", "{NULL,1}", "{NULL,1}", "{}", "{}"}}))
		extremaBoth(t, p, conn, recorder, fixture.Select(
			"SELECT max(v),min(v),pg_typeof(max(v))::text FROM (VALUES (ARRAY[[1,2],[3,4]]),(ARRAY[[1,1],[5,6]])) t(v)",
			[]string{"max", "min", "pg_typeof"}, []string{"_INT4", "_INT4", "TEXT"},
			[][]any{{"{{1,2},{3,4}}", "{{1,1},{5,6}}", "integer[]"}}))

		run(fixture.Exec("CREATE DOMAIN extrema_array_domain AS name[]", 0))
		extremaBoth(t, p, conn, recorder, fixture.Select(
			"SELECT max(v),min(v),pg_typeof(max(v))::text FROM (VALUES ('{a}'::extrema_array_domain),('{b}'::extrema_array_domain)) t(v)",
			[]string{"max", "min", "pg_typeof"}, []string{"_NAME", "_NAME", "TEXT"},
			[][]any{{"{b}", "{a}", "name[]"}}))

		extremaBoth(t, p, conn, recorder, fixture.Select(
			"SELECT max(v),min(v),pg_typeof(max(v))::text FROM (VALUES (ARRAY['{}'::json])) t(v)",
			[]string{"max", "min", "pg_typeof"}, []string{"_JSON", "_JSON", "TEXT"},
			[][]any{{`{"{}"}`, `{"{}"}`, "json[]"}}))
		t.Run("json_two_rows", func(t *testing.T) {
			extremaDiagnostic(t, p, conn, recorder,
				"SELECT max(v) FROM (VALUES (ARRAY['{}'::json]),(ARRAY['[]'::json])) t(v)",
				fixture.ControlsReferenceDiagnostic("42883", "could not identify a comparison function for type json"), "execute")
		})

		extremaBoth(t, p, conn, recorder, fixture.Select(
			"SELECT oid::bigint AS oid,oid::regprocedure::text AS signature,proname,proargtypes::text AS proargtypes,prorettype::bigint AS prorettype,prokind::text AS prokind,proisstrict,provolatile::text AS provolatile,proparallel::text AS proparallel,prosrc FROM pg_catalog.pg_proc WHERE oid IN (2050,2051) ORDER BY 1",
			[]string{"oid", "signature", "proname", "proargtypes", "prorettype", "prokind", "proisstrict", "provolatile", "proparallel", "prosrc"},
			[]string{"INT8", "TEXT", "NAME", "TEXT", "INT8", "TEXT", "BOOL", "TEXT", "TEXT", "TEXT"}, [][]any{
				{int64(2050), "max(anyarray)", "max", "2277", int64(2277), "a", false, "i", "s", "aggregate_dummy"},
				{int64(2051), "min(anyarray)", "min", "2277", int64(2277), "a", false, "i", "s", "aggregate_dummy"},
			}))
		extremaBoth(t, p, conn, recorder, fixture.Select(
			`SELECT aggfnoid::oid::bigint AS aggfnoid,aggtransfn::oid::bigint AS trans_oid,aggcombinefn::oid::bigint AS combine_oid,
       aggtransfn,aggcombinefn,aggtranstype::bigint AS aggtranstype,aggtranstype::regtype::text AS transtype,
       aggsortop::bigint AS aggsortop,aggkind,agginitval
FROM pg_catalog.pg_aggregate WHERE aggfnoid::oid IN (2050,2051) ORDER BY 1`,
			[]string{"aggfnoid", "trans_oid", "combine_oid", "aggtransfn", "aggcombinefn", "aggtranstype", "transtype", "aggsortop", "aggkind", "agginitval"},
			[]string{"INT8", "INT8", "INT8", "REGPROC", "REGPROC", "INT8", "TEXT", "INT8", "CHAR", "TEXT"}, [][]any{
				{int64(2050), int64(515), int64(515), "array_larger", "array_larger", int64(2277), "anyarray", int64(1073), "n", nil},
				{int64(2051), int64(516), int64(516), "array_smaller", "array_smaller", int64(2277), "anyarray", int64(1072), "n", nil},
			}))
	})
}
