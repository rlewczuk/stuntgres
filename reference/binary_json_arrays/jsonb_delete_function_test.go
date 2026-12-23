package reference_test

import (
	"database/sql"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

const jsonbDeleteDoc = `'{"a":1,"b":2,"c":3}'::jsonb`

// jsonbDeleteLabelledDoc separates the text[] key '{a}' from the text key.
const jsonbDeleteLabelledDoc = `'{"a":1,"{a}":2,"b":3}'::jsonb`

func jsonbDeleteFunctionCalls(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	doc := jsonbDeleteDoc
	for _, tc := range []struct {
		call string
		want any
	}{
		{`jsonb_delete(` + doc + `,'a')`, `{"b": 2, "c": 3}`},
		{`jsonb_delete(` + doc + `,'a'::varchar)`, `{"b": 2, "c": 3}`},
		{`jsonb_delete(` + doc + `,'b'::name)`, `{"a": 1, "c": 3}`},
		{`jsonb_delete('[1,2]'::jsonb,1::int2)`, `[1]`},
		{`jsonb_delete('[1,2]'::jsonb,0)`, `[2]`},
		{`jsonb_delete(` + doc + `,'a','b')`, `{"c": 3}`},
		{`jsonb_delete(` + doc + `,'a'::varchar,'b'::name)`, `{"c": 3}`},
		{`jsonb_delete(` + doc + `,'a',NULL)`, `{"b": 2, "c": 3}`},
		{`jsonb_delete(` + doc + `,NULL,NULL)`, `{"a": 1, "b": 2, "c": 3}`},
		{`jsonb_delete(` + doc + `,'a','a','b','c','d')`, `{}`},
		{`jsonb_delete(` + doc + `,VARIADIC ARRAY['a','b'])`, `{"c": 3}`},
		{`jsonb_delete(` + doc + `,VARIADIC ARRAY['a',NULL]::varchar[])`, `{"b": 2, "c": 3}`},
		{`jsonb_delete(` + doc + `,VARIADIC '{}'::text[])`, `{"a": 1, "b": 2, "c": 3}`},
		{`jsonb_delete(` + doc + `,VARIADIC 'a'::text)`, `{"b": 2, "c": 3}`},
		{`jsonb_delete('{"{a}":1,"a":2}',VARIADIC '{a}')`, `{"a": 2}`},
		{`jsonb_delete('[1,2]'::jsonb,VARIADIC 0)`, `[2]`},
		{`jsonb_delete(from_json => ` + doc + `,VARIADIC path_elems => '{a}'::text[])`, `{"b": 2, "c": 3}`},
		{`jsonb_delete(` + doc + `,VARIADIC path_elems => '{b}'::text[])`, `{"a": 1, "c": 3}`},
		// Only the text[] declaration has input names, so a labelled unknown
		// key is an array literal.
		{`jsonb_delete(` + jsonbDeleteLabelledDoc + `,VARIADIC path_elems => '{a}')`, `{"b": 3, "{a}": 2}`},
		{`jsonb_delete(from_json => ` + jsonbDeleteLabelledDoc + `,VARIADIC path_elems => '{a}')`, `{"b": 3, "{a}": 2}`},
		{`jsonb_delete(` + doc + `,VARIADIC path_elems => NULL)`, nil},
		{`pg_catalog.jsonb_delete(` + doc + `,'a','c')`, `{"b": 2}`},
		{`jsonb_delete('["a","b",1]','a','b')`, `[1]`},
		{`jsonb_delete(` + doc + `,NULL)`, nil},
		{`jsonb_delete(` + doc + `,VARIADIC NULL::text[])`, nil},
		{`jsonb_delete(NULL::jsonb,NULL,NULL)`, nil},
		{`jsonb_delete(NULL::jsonb,'a')`, nil},
		{`jsonb_delete(NULL::jsonb,VARIADIC ARRAY['a'])`, nil},
		{`jsonb_delete(NULL::jsonb,0)`, nil},
	} {
		t.Run(tc.call, func(t *testing.T) {
			jsonTypeBoth(t, p, b, c, jsonbConcatDeleteSelect("SELECT "+tc.call+" AS v", tc.want))
		})
	}
	for _, tc := range []struct {
		q    string
		want any
		args []any
	}{
		{`SELECT jsonb_delete($1,$2::text) AS v`, `{"b": 2}`, []any{`{"a":1,"b":2}`, "a"}},
		{`SELECT jsonb_delete($1::jsonb,$2) AS v`, `{"b": 2}`, []any{`{"a":1,"b":2}`, "a"}},
		{`SELECT jsonb_delete($1::jsonb,$2,$3) AS v`, `{}`, []any{`{"a":1,"b":2}`, "a", "b"}},
		{`SELECT jsonb_delete($1::jsonb,$2,$3) AS v`, `{"b": 2}`, []any{`{"a":1,"b":2}`, "a", nil}},
		{`SELECT jsonb_delete($1::jsonb,VARIADIC $2::text[]) AS v`, `{}`, []any{`{"a":1,"b":2}`, `{a,b}`}},
		{`SELECT jsonb_delete($1::jsonb,VARIADIC $2::text[]) AS v`, nil, []any{`{}`, nil}},
		{`SELECT jsonb_delete($1::jsonb,VARIADIC path_elems => $2) AS v`, `{"b": 3, "{a}": 2}`, []any{`{"a":1,"{a}":2,"b":3}`, `{a}`}},
	} {
		jsonTypeBoth(t, p, b, c, jsonbConcatDeleteSelect(tc.q, tc.want, tc.args...))
	}
	jsonTypeRun(t, p, b, c, fixture.Exec(`PREPARE jbdf_labelled AS SELECT jsonb_delete(`+jsonbDeleteLabelledDoc+`,VARIADIC path_elems => $1) AS v`, 0))
	jsonTypeRun(t, p, b, c, jsonbConcatDeleteSelect(`EXECUTE jbdf_labelled('{a}')`, `{"b": 3, "{a}": 2}`))
	jsonTypeRun(t, p, b, c, fixture.Select(`SELECT parameter_types::text AS v FROM pg_prepared_statements WHERE name='jbdf_labelled'`, []string{"v"}, []string{"TEXT"}, [][]any{{`{text[]}`}}))
	jsonTypeRun(t, p, b, c, fixture.Exec(`DEALLOCATE jbdf_labelled`, 0))
	jsonTypeRun(t, p, b, c, fixture.Exec(`CREATE TABLE jbdf_rows(j jsonb,x text,y varchar)`, 0))
	jsonTypeRun(t, p, b, c, fixture.Exec(`INSERT INTO jbdf_rows VALUES('{"a":1,"b":2}','a',NULL),('{"a":1,"b":2}',NULL,'b'),(NULL,'a','b')`, 3))
	jsonTypeBoth(t, p, b, c, fixture.Select(`SELECT jsonb_delete(j,x,y) AS v,jsonb_delete(j,x) AS w,count(*) AS n FROM jbdf_rows GROUP BY jsonb_delete(j,x,y),jsonb_delete(j,x) ORDER BY 1,2`, []string{"v", "w", "n"}, []string{"JSONB", "JSONB", "INT8"}, [][]any{{`{"a": 1}`, nil, int64(1)}, {`{"b": 2}`, `{"b": 2}`, int64(1)}, {nil, nil, int64(1)}}))
}

func jsonbDeleteFunctionErrors(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	doc := jsonbDeleteDoc
	for _, tc := range []struct{ call, signature string }{
		{`jsonb_delete(` + doc + `,path_elems => '{a}'::text[])`, "jsonb_delete(jsonb, path_elems => text[])"},
		{`jsonb_delete(from_json => ` + doc + `,path_elems => '{a}'::text[])`, "jsonb_delete(from_json => jsonb, path_elems => text[])"},
		{`jsonb_delete(` + doc + `,path_elems => 'a')`, "jsonb_delete(jsonb, path_elems => unknown)"},
		{`jsonb_delete(` + doc + `,VARIADIC keys => '{a}'::text[])`, "jsonb_delete(jsonb, keys => text[])"},
		{`jsonb_delete(` + doc + `)`, "jsonb_delete(jsonb)"},
		{`jsonb_delete(` + doc + `,'{a}'::text[])`, "jsonb_delete(jsonb, text[])"},
		{`jsonb_delete(` + doc + `,1,2)`, "jsonb_delete(jsonb, integer, integer)"},
		{`jsonb_delete(` + doc + `,1::bigint)`, "jsonb_delete(jsonb, bigint)"},
		{`jsonb_delete(` + doc + `,'x',VARIADIC '{a}'::text[])`, "jsonb_delete(jsonb, unknown, text[])"},
		{`jsonb_delete(` + doc + `,VARIADIC ARRAY[1])`, "jsonb_delete(jsonb, integer[])"},
		{`jsonb_delete('{}'::json,'a')`, "jsonb_delete(json, unknown)"},
		{`jsonb_delete(` + doc + `,VARIADIC path_elems => 'a'::text)`, "jsonb_delete(jsonb, path_elems => text)"},
		{`jsonb_delete('[1,2]'::jsonb,VARIADIC path_elems => 0)`, "jsonb_delete(jsonb, path_elems => integer)"},
	} {
		t.Run(tc.call, func(t *testing.T) {
			jsonTypeAnalysisError(t, p, b, c, jsonTypeSignature("SELECT "+tc.call, tc.signature, 8))
		})
	}
	for _, tc := range []struct{ call, message string }{
		{`jsonb_delete('1'::jsonb,VARIADIC '{}'::text[])`, "cannot delete from scalar"},
		{`jsonb_delete('1'::jsonb,'a','b')`, "cannot delete from scalar"},
		{`jsonb_delete('"a"'::jsonb,'a')`, "cannot delete from scalar"},
		{`jsonb_delete(` + doc + `,0)`, "cannot delete from object using integer index"},
	} {
		jsonTypeBoth(t, p, b, c, jsonTypeError("SELECT "+tc.call, "22023", tc.message, 0))
	}
	jsonTypeBoth(t, p, b, c, jsonTypeError(`SELECT jsonb_delete(`+doc+`,VARIADIC ARRAY[['a'],['b']])`, "2202E", "wrong number of array subscripts", 0))
	t.Run("labelled_literal", func(t *testing.T) {
		q := "SELECT jsonb_delete(" + doc + ",VARIADIC path_elems => 'a')"
		s := jsonTypeError(q, "22P02", `malformed array literal: "a"`, strings.Index(q, "'a')")+1)
		s.Diagnostic.Detail = `Array value must start with "{" or dimension information.`
		jsonTypeAnalysisError(t, p, b, c, s)
	})
	t.Run("argument_limit", func(t *testing.T) {
		q := "SELECT jsonb_delete('{}'" + strings.Repeat(",'a'", 100) + ")"
		jsonTypeAnalysisError(t, p, b, c, jsonTypeError(q, "54023", "cannot pass more than 100 arguments to a function", 8))
	})
}

func TestReferenceJSONBDeleteFunctionCalls(t *testing.T) {
	jsonbConcatDeleteScenario(t, jsonbDeleteFunctionCalls)
}

func TestReferenceJSONBDeleteFunctionDiagnostics(t *testing.T) {
	jsonbConcatDeleteScenario(t, jsonbDeleteFunctionErrors)
}

// A user function of the same name and a user cast move selection to the
// catalog competition, which must admit the same calls.
func TestReferenceJSONBDeleteFunctionSelectedByCatalog(t *testing.T) {
	jsonbConcatDeleteScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		check := func(t *testing.T) {
			doc := jsonbDeleteDoc
			for _, tc := range []struct {
				call string
				want any
			}{
				{`jsonb_delete(` + doc + `,'a')`, `{"b": 2, "c": 3}`},
				{`jsonb_delete(` + doc + `,'a','b')`, `{"c": 3}`},
				{`jsonb_delete('[1,2]'::jsonb,0)`, `[2]`},
				{`jsonb_delete('[1,2]'::jsonb,VARIADIC 0)`, `[2]`},
				{`jsonb_delete(` + doc + `,VARIADIC 'a'::text)`, `{"b": 2, "c": 3}`},
				{`jsonb_delete(` + doc + `,VARIADIC ARRAY['a','b'])`, `{"c": 3}`},
				{`jsonb_delete(from_json => ` + doc + `,VARIADIC path_elems => '{a}'::text[])`, `{"b": 2, "c": 3}`},
				{`jsonb_delete(` + doc + `,NULL,NULL)`, `{"a": 1, "b": 2, "c": 3}`},
				{`jsonb_delete(` + doc + `,NULL)`, nil},
				{`jsonb_delete(` + jsonbDeleteLabelledDoc + `,VARIADIC path_elems => '{a}')`, `{"b": 3, "{a}": 2}`},
			} {
				jsonTypeBoth(t, p, b, c, jsonbConcatDeleteSelect("SELECT "+tc.call+" AS v", tc.want))
			}
			jsonTypeAnalysisError(t, p, b, c, jsonTypeSignature(`SELECT jsonb_delete(`+doc+`,path_elems => 'a')`, "jsonb_delete(jsonb, path_elems => unknown)", 8))
			jsonTypeAnalysisError(t, p, b, c, jsonTypeSignature(`SELECT jsonb_delete(`+doc+`,VARIADIC path_elems => 'a'::text)`, "jsonb_delete(jsonb, path_elems => text)", 8))
		}
		jsonTypeRun(t, p, b, c, fixture.Exec(`CREATE FUNCTION jsonb_delete(d int,k text) RETURNS int LANGUAGE sql AS $$ SELECT d $$`, 0))
		jsonTypeBoth(t, p, b, c, fixture.Select(`SELECT jsonb_delete(7,'a') AS v`, []string{"v"}, []string{"INT4"}, [][]any{{int64(7)}}))
		check(t)
		jsonTypeRun(t, p, b, c, fixture.Exec(`DROP FUNCTION jsonb_delete(int,text)`, 0))
		jsonTypeRun(t, p, b, c, fixture.Exec(`CREATE TYPE jbdf_key AS ENUM ('a')`, 0))
		jsonTypeRun(t, p, b, c, fixture.Exec(`CREATE CAST (jbdf_key AS text) WITH INOUT AS IMPLICIT`, 0))
		jsonTypeBoth(t, p, b, c, jsonbConcatDeleteSelect(`SELECT jsonb_delete(`+jsonbDeleteDoc+`,'a'::jbdf_key) AS v`, `{"b": 2, "c": 3}`))
		check(t)
	})
}

// jsonbDeleteFunctionStored creates stored consumers of each call form and
// returns the reads that must keep their results across replay.
func jsonbDeleteFunctionStored(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) []fixture.Step {
	for _, q := range []string{
		`CREATE TABLE jbdf_store(id int,j jsonb DEFAULT jsonb_delete('{"a":1,"b":2,"c":3}'::jsonb,'c'),k text[] DEFAULT '{a}',g jsonb GENERATED ALWAYS AS (jsonb_delete(j,VARIADIC k)) STORED,e jsonb GENERATED ALWAYS AS (jsonb_delete(j,'b','x')) STORED,CONSTRAINT jbdf_valid CHECK (jsonb_delete(j,'a','b') = '{}'::jsonb))`,
		`CREATE INDEX jbdf_index ON jbdf_store((jsonb_delete(j,'a','x')))`,
		`CREATE VIEW jbdf_view AS SELECT id,jsonb_delete(j,'a') AS t,jsonb_delete('[1,2]'::jsonb,id) AS i,jsonb_delete(j,VARIADIC k) AS v FROM jbdf_store`,
		`CREATE VIEW jbdf_expanded AS SELECT id,jsonb_delete(j,'a','x') AS v FROM jbdf_store`,
		`CREATE FUNCTION jbdf_sql(d jsonb,k text) RETURNS jsonb LANGUAGE sql AS $$ SELECT jsonb_delete(d,k,'x') $$`,
		`CREATE FUNCTION jbdf_pl(d jsonb,k text[]) RETURNS jsonb LANGUAGE plpgsql AS $$ DECLARE r jsonb; BEGIN r := jsonb_delete(d,VARIADIC k); RETURN jsonb_delete(r,'c'); END $$`,
	} {
		jsonTypeRun(t, p, b, c, fixture.Exec(q, 0))
	}
	jsonTypeRun(t, p, b, c, fixture.Exec(`INSERT INTO jbdf_store(id) VALUES(1)`, 1))
	jsonTypeRun(t, p, b, c, fixture.Exec(`INSERT INTO jbdf_store(id,j,k) VALUES(2,'{"a":1,"b":2}','{b,a}')`, 1))
	checks := []fixture.Step{
		jsonbExtractStoredMetadata(fixture.Select(`SELECT id,t,i,v FROM jbdf_view ORDER BY id`, []string{"id", "t", "i", "v"}, []string{"INT4", "JSONB", "JSONB", "JSONB"}, [][]any{{int64(1), `{"b": 2}`, `[1]`, `{"b": 2}`}, {int64(2), `{"b": 2}`, `[1, 2]`, `{}`}}), b.PG, true),
		jsonbExtractStoredMetadata(fixture.Select(`SELECT v FROM jbdf_expanded ORDER BY id`, []string{"v"}, []string{"JSONB"}, [][]any{{`{"b": 2}`}, {`{"b": 2}`}}), b.PG, true),
		jsonbExtractStoredMetadata(fixture.Select(`SELECT g,e FROM jbdf_store WHERE jsonb_delete(j,'a','x') = '{"b":2}' ORDER BY id`, []string{"g", "e"}, []string{"JSONB", "JSONB"}, [][]any{{`{"b": 2}`, `{"a": 1}`}, {`{}`, `{"a": 1}`}}), b.PG, true),
		fixture.Select(`SELECT jbdf_sql('{"a":1,"b":2}','a') AS s,jbdf_pl('{"a":1,"b":2,"c":3}','{a}') AS l`, []string{"s", "l"}, []string{"JSONB", "JSONB"}, [][]any{{`{"b": 2}`, `{"b": 2}`}}),
	}
	for _, check := range checks {
		jsonTypeBoth(t, p, b, c, check)
	}
	// Replay names view sources, so only the fresh definition is asserted.
	jsonTypeBoth(t, p, b, c, fixture.Select(`SELECT pg_get_viewdef('jbdf_view') AS v`, []string{"v"}, []string{"TEXT"}, [][]any{{" SELECT id,\n    jsonb_delete(j, 'a'::text) AS t,\n    jsonb_delete('[1, 2]'::jsonb, id) AS i,\n    jsonb_delete(j, VARIADIC k) AS v\n   FROM jbdf_store;"}}))
	violation := fixture.ControlsReferenceDiagnostic("23514", `new row for relation "jbdf_store" violates check constraint "jbdf_valid"`)
	violation.Detail = `Failing row contains (3, {"z": 1}, {a}, {"z": 1}, {"z": 1}).`
	violation.Schema, violation.Table, violation.Constraint = "public", "jbdf_store", "jbdf_valid"
	rejected := fixture.ErrorDiagnostic(`INSERT INTO jbdf_store(id,j) VALUES(3,'{"z":1}')`, violation)
	rejected.ErrorStage = "execute"
	jsonTypeBoth(t, p, b, c, rejected)
	return append(checks, rejected)
}

func TestReferenceJSONBDeleteFunctionStored(t *testing.T) {
	jsonbConcatDeleteScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		jsonbDeleteReplay(t, p, b, c, jsonbDeleteFunctionStored(t, p, b, c))
	})
}
