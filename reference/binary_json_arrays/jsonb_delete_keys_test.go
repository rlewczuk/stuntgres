package reference_test

import (
	"bytes"
	"database/sql"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func jsonbDeleteKeysValues(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	for _, q := range []string{"CREATE DOMAIN jbdk_keys AS text[]", "CREATE DOMAIN jbdk_doc AS jsonb"} {
		jsonTypeRun(t, p, b, c, fixture.Exec(q, 0))
	}
	for _, tc := range []struct {
		expression string
		want       any
	}{
		{`'{"a":1,"b":2,"c":3}'::jsonb - ARRAY['a','c',NULL]`, `{"b": 2}`},
		{`'{"a":1,"b":{"a":1}}'::jsonb - ARRAY['a']::varchar[]`, `{"b": {"a": 1}}`},
		{`'{"a":1,"b":2}'::jsonb - ARRAY['a']::name[]`, `{"b": 2}`},
		{`'{"a":1,"a  ":2}'::jsonb - ARRAY['a']::char(3)[]`, `{"a  ": 2}`},
		{`'{"a":1,"b":2}'::jsonb - '{b}'::jbdk_keys`, `{"a": 1}`},
		{`'{"a":1,"b":2}'::jbdk_doc - ARRAY['b']`, `{"a": 1}`},
		{`'{"a":1,"b":2}' - '{a}'::text[]`, `{"b": 2}`},
		{`'["a","b",1,null,"a"]'::jsonb - '{a}'::text[]`, `["b", 1, null]`},
		{`'["a",["a"],{"a":1},"NULL",null]'::jsonb - ARRAY['a',NULL]`, `[["a"], {"a": 1}, "NULL", null]`},
		{`'{"a":1,"b":2}'::jsonb - '[2:3]={a,b}'::text[]`, `{}`},
		{`'{"a":1}'::jsonb - '{}'::text[]`, `{"a": 1}`},
		{`'{"a":1}'::jsonb - ARRAY[NULL]::text[]`, `{"a": 1}`},
		{`'{}'::jsonb - ARRAY['a']`, `{}`},
		{`'[]'::jsonb - ARRAY['a']`, `[]`},
		{`'{"a":1}'::jsonb - '{a}'`, `{"a": 1}`},
		{`'{"{a}":1,"a":2}'::jsonb - '{a}'`, `{"a": 2}`},
		{`'{"a":1}'::jsonb - NULL::text[]`, nil},
		{`NULL::jsonb - ARRAY['a']`, nil},
		{`NULL::jsonb - '{}'::text[]`, nil},
		{`'{"a":1,"b":2}'::jsonb OPERATOR(pg_catalog.-) ARRAY['a']`, `{"b": 2}`},
	} {
		t.Run(tc.expression, func(t *testing.T) {
			jsonTypeBoth(t, p, b, c, jsonbConcatDeleteSelect("SELECT "+tc.expression+" AS v", tc.want))
		})
	}
	for _, tc := range []struct {
		q    string
		want any
		args []any
	}{
		{`SELECT $1::jsonb - $2::text[] AS v`, `{"b": 2}`, []any{`{"a":1,"b":2}`, `{a}`}},
		{`SELECT $1 - $2::text[] AS v`, `{"b": 2}`, []any{`{"a":1,"b":2}`, `{a}`}},
		{`SELECT $1::jsonb - $2 AS v`, `{"a": 1}`, []any{`{"a":1,"{a}":2}`, `{a}`}},
		{`SELECT $1::jsonb - $2::text[] AS v`, nil, []any{nil, `{a}`}},
		{`SELECT $1::jsonb - $2::text[] AS v`, nil, []any{`{}`, nil}},
	} {
		jsonTypeBoth(t, p, b, c, jsonbConcatDeleteSelect(tc.q, tc.want, tc.args...))
	}
}

func TestReferenceJSONBDeleteKeysValues(t *testing.T) {
	jsonbConcatDeleteScenario(t, jsonbDeleteKeysValues)
}

func TestReferenceJSONBDeleteKeysDiagnostics(t *testing.T) {
	jsonbConcatDeleteScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		for _, tc := range []struct{ expression, code, message string }{
			{`'"a"'::jsonb - ARRAY['a']`, "22023", "cannot delete from scalar"},
			{`'1'::jsonb - '{}'::text[]`, "22023", "cannot delete from scalar"},
			{`'null'::jsonb - ARRAY[NULL]::text[]`, "22023", "cannot delete from scalar"},
			{`'{"a":1}'::jsonb - ARRAY[['a'],['b']]`, "2202E", "wrong number of array subscripts"},
			{`'1'::jsonb - ARRAY[['a']]`, "2202E", "wrong number of array subscripts"},
		} {
			jsonTypeBoth(t, p, b, c, jsonTypeError("SELECT "+tc.expression+" AS v", tc.code, tc.message, 0))
		}
		for _, tc := range []struct {
			q, signature string
			position     int
		}{
			{`SELECT '{}'::jsonb - ARRAY[1] AS v`, "jsonb - integer[]", 20},
			{`SELECT '{}'::jsonb - '{}'::jsonb[] AS v`, "jsonb - jsonb[]", 20},
			{`SELECT '{}'::json - ARRAY['a'] AS v`, "json - text[]", 19},
			{`SELECT 'a'::text - ARRAY['a'] AS v`, "text - text[]", 18},
		} {
			s := jsonTypeError(tc.q, "42883", "operator does not exist: "+tc.signature, tc.position)
			s.Diagnostic.Hint = "No operator matches the given name and argument types. You might need to add explicit type casts."
			jsonTypeAnalysisError(t, p, b, c, s)
		}
	})
}

// jsonbDeleteKeysStored creates every stored consumer of the operator and
// returns the reads that must keep their results across replay.
func jsonbDeleteKeysStored(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) []fixture.Step {
	for _, q := range []string{
		`CREATE TABLE jbdk_store(id int,j jsonb DEFAULT ('{"a":1,"b":2,"c":3}'::jsonb - ARRAY['c']),k text[] DEFAULT '{a}',g jsonb GENERATED ALWAYS AS (j - k) STORED,CONSTRAINT jbdk_valid CHECK ((j - k) <> '{}'::jsonb))`,
		`CREATE INDEX jbdk_index ON jbdk_store((j - ARRAY['a','x']))`,
		`CREATE VIEW jbdk_view AS SELECT id,j - k AS v,j - ARRAY['b',NULL] AS w FROM jbdk_store`,
		`CREATE FUNCTION jbdk_sql(d jsonb,k text[]) RETURNS jsonb LANGUAGE sql AS $$ SELECT d - k $$`,
		`CREATE FUNCTION jbdk_pl(d jsonb,k text[]) RETURNS jsonb LANGUAGE plpgsql AS $$ DECLARE r jsonb; BEGIN r := d - k; r := r - ARRAY['c']; RETURN r; END $$`,
	} {
		jsonTypeRun(t, p, b, c, fixture.Exec(q, 0))
	}
	jsonTypeRun(t, p, b, c, fixture.Exec(`INSERT INTO jbdk_store(id) VALUES(1)`, 1))
	jsonTypeRun(t, p, b, c, fixture.Exec(`INSERT INTO jbdk_store(id,j,k) VALUES(2,'{"a":1,"b":2,"c":3}','{b,c}')`, 1))
	jsonTypeRun(t, p, b, c, fixture.Exec(`UPDATE jbdk_store SET k='{c}' WHERE id=2`, 1))
	checks := []fixture.Step{
		jsonbExtractStoredMetadata(fixture.Select(`SELECT id,v,w FROM jbdk_view ORDER BY id`, []string{"id", "v", "w"}, []string{"INT4", "JSONB", "JSONB"}, [][]any{{int64(1), `{"b": 2}`, `{"a": 1}`}, {int64(2), `{"a": 1, "b": 2}`, `{"a": 1, "c": 3}`}}), b.PG, true),
		jsonbExtractStoredMetadata(fixture.Select(`SELECT g FROM jbdk_store WHERE j - ARRAY['a','x'] = '{"b":2}'`, []string{"g"}, []string{"JSONB"}, [][]any{{`{"b": 2}`}}), b.PG, true),
		fixture.Select(`SELECT jbdk_sql('{"a":1,"b":2}','{a}') AS s,jbdk_pl('{"a":1,"b":2,"c":3}','{a}') AS l`, []string{"s", "l"}, []string{"JSONB", "JSONB"}, [][]any{{`{"b": 2}`, `{"b": 2}`}}),
	}
	for _, check := range checks {
		jsonTypeBoth(t, p, b, c, check)
	}
	// Replay names view sources, so only the fresh definition is asserted.
	jsonTypeBoth(t, p, b, c, fixture.Select(`SELECT pg_get_viewdef('jbdk_view') AS v`, []string{"v"}, []string{"TEXT"}, [][]any{{" SELECT id,\n    (j - k) AS v,\n    (j - ARRAY['b'::text, NULL::text]) AS w\n   FROM jbdk_store;"}}))
	violation := fixture.ControlsReferenceDiagnostic("23514", `new row for relation "jbdk_store" violates check constraint "jbdk_valid"`)
	violation.Detail = `Failing row contains (3, {"a": 1}, {a}, {}).`
	violation.Schema, violation.Table, violation.Constraint = "public", "jbdk_store", "jbdk_valid"
	rejected := fixture.ErrorDiagnostic(`INSERT INTO jbdk_store(id,j) VALUES(3,'{"a":1}')`, violation)
	rejected.ErrorStage = "execute"
	jsonTypeBoth(t, p, b, c, rejected)
	return append(checks, rejected)
}

// jsonbDeleteReplay dumps the native database, restores it over itself and
// replays the emitted SQL on PostgreSQL.
func jsonbDeleteReplay(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, checks []fixture.Step) {
	if b.PG {
		return // PostgreSQL has no Dump/Restore API; the common SQL ran above.
	}
	var dump bytes.Buffer
	if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
		t.Fatal(err)
	}
	if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
		t.Fatal(err)
	}
	if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(dump.Bytes())); err != nil {
		t.Fatal(err)
	}
	for _, check := range checks {
		jsonTypeBoth(t, p, b, c, check)
	}
	if p.Postgres == nil {
		return
	}
	reset := func() {
		if _, err := p.Postgres.ExecContext(p.Ctx, `DROP SCHEMA public CASCADE; CREATE SCHEMA public`); err != nil {
			t.Fatal(err)
		}
	}
	reset()
	if _, err := p.Postgres.ExecContext(p.Ctx, dump.String()); err != nil {
		t.Fatal("emitted dump replay", err)
	}
	for _, check := range checks {
		if check.Diagnostic == nil {
			check = jsonEachWithMetadata(check, true)
		}
		fixture.RunStep(t, p.Ctx, p.Postgres, p.PostgresRecord, check)
	}
	reset()
}

func TestReferenceJSONBDeleteKeysStored(t *testing.T) {
	jsonbConcatDeleteScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		jsonbDeleteReplay(t, p, b, c, jsonbDeleteKeysStored(t, p, b, c))
	})
}

// hstore adds its own `-` operators, so the catalog selects the signature.
func TestReferenceJSONBDeleteKeysSelectedByCatalog(t *testing.T) {
	jsonbConcatDeleteScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		jsonTypeRun(t, p, b, c, fixture.Exec(`CREATE EXTENSION hstore`, 0))
		for _, tc := range []struct{ expression, want string }{
			{`'{"a":1,"b":2}'::jsonb - ARRAY['a']`, `{"b": 2}`},
			{`'{"a":1,"b":2}'::jsonb - ARRAY['a']::varchar[]`, `{"b": 2}`},
			{`'{"a":1,"b":2}'::jsonb - 'a'::text`, `{"b": 2}`},
		} {
			jsonTypeBoth(t, p, b, c, jsonbConcatDeleteSelect("SELECT "+tc.expression+" AS v", tc.want))
		}
	})
}
