package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func builtinWindowJSONSetup(t *testing.T, p *fixture.Pair, b fixture.Backend) {
	t.Helper()
	fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec("CREATE TABLE wf(id int, g int, k int, a int)", 0))
	fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec("INSERT INTO wf VALUES (1,1,1,2),(2,1,1,2),(3,1,2,NULL),(4,1,3,8),(5,2,1,4)", 5))
}

const builtinWindowJSONFrames = `
	FROM wf WINDOW
		w AS (PARTITION BY g ORDER BY k),
		w_part AS (PARTITION BY g),
		w_rows AS (PARTITION BY g ORDER BY id ROWS 1 PRECEDING),
		w_excl AS (PARTITION BY g ORDER BY id ROWS 1 PRECEDING EXCLUDE CURRENT ROW),
		w_prev AS (PARTITION BY g ORDER BY id ROWS BETWEEN 1 PRECEDING AND 1 PRECEDING),
		w_range AS (PARTITION BY g ORDER BY k RANGE BETWEEN 1 PRECEDING AND CURRENT ROW),
		w_groups AS (PARTITION BY g ORDER BY k GROUPS BETWEEN 1 PRECEDING AND CURRENT ROW),
		w_gap_range AS (PARTITION BY g ORDER BY CASE WHEN k=3 THEN 4 ELSE k END RANGE BETWEEN 1 PRECEDING AND CURRENT ROW),
		w_gap_groups AS (PARTITION BY g ORDER BY CASE WHEN k=3 THEN 4 ELSE k END GROUPS BETWEEN 1 PRECEDING AND CURRENT ROW)
	ORDER BY id`

func builtinWindowJSONReplay(t *testing.T, p *fixture.Pair, b fixture.Backend, first fixture.Step, later ...fixture.Step) {
	t.Helper()
	jsonArrayAggregateRoutes(t, p, b, first)
	t.Run("held", func(t *testing.T) {
		held := fixture.IdentityHeld(t, p.Ctx, b.DB, first.Query)
		fixture.RunStep(t, p.Ctx, held, b.Recorder, first)
		for _, s := range later {
			fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
		}
	})
}

func TestReferenceBuiltinWindowJSONArray(t *testing.T) {
	jsonArrayAggregateScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		builtinWindowJSONSetup(t, p, b)
		t.Run("full-singleton", func(t *testing.T) {
			jsonWindowAggregateRoutes(t, p, b, jsonArrayAggregateSelect("SELECT json_agg(a) OVER () AS v FROM wf WHERE id=4", "JSON", "[8]"))
		})
		t.Run("frames", func(t *testing.T) {
			const q = `SELECT id, json_agg(g) OVER w_part AS partitioned,
				jsonb_agg(a) OVER w AS peers, json_agg(a) OVER w_rows AS sliding,
				json_agg_strict(a) OVER w_rows AS strict_sliding, jsonb_agg(a) OVER w_excl AS excluded,
				jsonb_agg_strict(a) OVER w_excl AS strict_excluded, jsonb_agg(a) OVER w_prev AS preceding` + builtinWindowJSONFrames
			jsonArrayAggregateRoutes(t, p, b, fixture.Select(q,
				[]string{"id", "partitioned", "peers", "sliding", "strict_sliding", "excluded", "strict_excluded", "preceding"},
				[]string{"INT4", "JSON", "JSONB", "JSON", "JSON", "JSONB", "JSONB", "JSONB"}, [][]any{
					{int64(1), "[1, 1, 1, 1]", "[2, 2]", "[2]", "[2]", nil, nil, nil},
					{int64(2), "[1, 1, 1, 1]", "[2, 2]", "[2, 2]", "[2, 2]", "[2]", "[2]", "[2]"},
					{int64(3), "[1, 1, 1, 1]", "[2, 2, null]", "[2, null]", "[2]", "[2]", "[2]", "[2]"},
					{int64(4), "[1, 1, 1, 1]", "[2, 2, null, 8]", "[null, 8]", "[8]", "[null]", "[]", "[null]"},
					{int64(5), "[2]", "[4]", "[4]", "[4]", nil, nil, nil},
				}))
		})
		t.Run("range-and-groups", func(t *testing.T) {
			const q = `SELECT id, jsonb_agg(a) OVER w_range AS bounded_range, jsonb_agg(a) OVER w_groups AS bounded_groups,
				jsonb_agg(a) OVER w_gap_range AS gap_range, jsonb_agg(a) OVER w_gap_groups AS gap_groups` + builtinWindowJSONFrames
			jsonArrayAggregateRoutes(t, p, b, fixture.Select(q,
				[]string{"id", "bounded_range", "bounded_groups", "gap_range", "gap_groups"},
				[]string{"INT4", "JSONB", "JSONB", "JSONB", "JSONB"}, [][]any{
					{int64(1), "[2, 2]", "[2, 2]", "[2, 2]", "[2, 2]"},
					{int64(2), "[2, 2]", "[2, 2]", "[2, 2]", "[2, 2]"},
					{int64(3), "[2, 2, null]", "[2, 2, null]", "[2, 2, null]", "[2, 2, null]"},
					{int64(4), "[null, 8]", "[null, 8]", "[8]", "[null, 8]"},
					{int64(5), "[4]", "[4]", "[4]", "[4]"},
				}))
		})
		t.Run("parameters", func(t *testing.T) {
			const q = `SELECT id, json_agg(CASE WHEN id >= $1::int4 THEN a END) OVER w_rows AS v,
				json_agg_strict(CASE WHEN id >= $1::int4 THEN a END) OVER w_rows AS s` + builtinWindowJSONFrames
			step := func(arg any, rows [][]any) fixture.Step {
				return fixture.Select(q, []string{"id", "v", "s"}, []string{"INT4", "JSON", "JSON"}, rows, arg)
			}
			builtinWindowJSONReplay(t, p, b,
				step(1, [][]any{{int64(1), "[2]", "[2]"}, {int64(2), "[2, 2]", "[2, 2]"}, {int64(3), "[2, null]", "[2]"}, {int64(4), "[null, 8]", "[8]"}, {int64(5), "[4]", "[4]"}}),
				step(4, [][]any{{int64(1), "[null]", "[]"}, {int64(2), "[null, null]", "[]"}, {int64(3), "[null, null]", "[]"}, {int64(4), "[null, 8]", "[8]"}, {int64(5), "[4]", "[4]"}}),
				step(nil, [][]any{{int64(1), "[null]", "[]"}, {int64(2), "[null, null]", "[]"}, {int64(3), "[null, null]", "[]"}, {int64(4), "[null, null]", "[]"}, {int64(5), "[null]", "[]"}}),
			)
		})
		t.Run("bytea-output-on-held-statement", func(t *testing.T) {
			conn := fixture.IdentityConnection(t, p.Ctx, b.DB)
			const q = "SELECT json_agg($1::bytea) OVER () AS v"
			held := fixture.IdentityHeld(t, p.Ctx, conn, q)
			for _, tc := range []struct{ setting, want string }{
				{"hex", `["\\x4142"]`}, {"escape", `["AB"]`}, {"hex", `["\\x4142"]`},
			} {
				fixture.RunStep(t, p.Ctx, conn, b.Recorder, fixture.Exec("SET bytea_output='"+tc.setting+"'", 0))
				fixture.RunStep(t, p.Ctx, held, b.Recorder, jsonArrayAggregateSelect(q, "JSON", tc.want, []byte("AB")))
			}
		})
	})
}

func TestReferenceBuiltinWindowJSONObject(t *testing.T) {
	jsonObjectAggregateScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		builtinWindowJSONSetup(t, p, b)
		t.Run("frames", func(t *testing.T) {
			// Distinct keys make JSONB's unordered partition results deterministic.
			const q = `SELECT id, jsonb_object_agg(id,a) OVER () AS whole, jsonb_object_agg(id,a) OVER w_part AS partitioned,
				jsonb_object_agg(id,a) OVER w AS peers, jsonb_object_agg(id,a) OVER w_rows AS sliding,
				jsonb_object_agg(id,a) OVER w_excl AS excluded, jsonb_object_agg_strict(id,a) OVER w_prev AS preceding` + builtinWindowJSONFrames
			const whole = `{"1": 2, "2": 2, "3": null, "4": 8, "5": 4}`
			const part = `{"1": 2, "2": 2, "3": null, "4": 8}`
			jsonArrayAggregateRoutes(t, p, b, fixture.Select(q,
				[]string{"id", "whole", "partitioned", "peers", "sliding", "excluded", "preceding"},
				[]string{"INT4", "JSONB", "JSONB", "JSONB", "JSONB", "JSONB", "JSONB"}, [][]any{
					{int64(1), whole, part, `{"1": 2, "2": 2}`, `{"1": 2}`, nil, nil},
					{int64(2), whole, part, `{"1": 2, "2": 2}`, `{"1": 2, "2": 2}`, `{"1": 2}`, `{"1": 2}`},
					{int64(3), whole, part, `{"1": 2, "2": 2, "3": null}`, `{"2": 2, "3": null}`, `{"2": 2}`, `{"2": 2}`},
					{int64(4), whole, part, part, `{"3": null, "4": 8}`, `{"3": null}`, `{}`},
					{int64(5), whole, `{"5": 4}`, `{"5": 4}`, `{"5": 4}`, nil, nil},
				}))
		})
		t.Run("range-and-groups", func(t *testing.T) {
			const q = `SELECT id, jsonb_object_agg(id,a) OVER w_range AS bounded_range, jsonb_object_agg(id,a) OVER w_groups AS bounded_groups,
				jsonb_object_agg(id,a) OVER w_gap_range AS gap_range, jsonb_object_agg(id,a) OVER w_gap_groups AS gap_groups` + builtinWindowJSONFrames
			const pair = `{"1": 2, "2": 2}`
			const trio = `{"1": 2, "2": 2, "3": null}`
			const tail = `{"3": null, "4": 8}`
			jsonArrayAggregateRoutes(t, p, b, fixture.Select(q,
				[]string{"id", "bounded_range", "bounded_groups", "gap_range", "gap_groups"},
				[]string{"INT4", "JSONB", "JSONB", "JSONB", "JSONB"}, [][]any{
					{int64(1), pair, pair, pair, pair},
					{int64(2), pair, pair, pair, pair},
					{int64(3), trio, trio, trio, trio},
					{int64(4), tail, tail, `{"4": 8}`, tail},
					{int64(5), `{"5": 4}`, `{"5": 4}`, `{"5": 4}`, `{"5": 4}`},
				}))
		})
		t.Run("duplicate-policies", func(t *testing.T) {
			const q = `SELECT json_object_agg(k,a) OVER w AS j, jsonb_object_agg(k,a) OVER w AS b,
				json_object_agg_strict(k,a) OVER w AS sj, jsonb_object_agg_strict(k,a) OVER w AS sb
				FROM (VALUES (1,'a',2),(2,'b',NULL),(3,'a',8)) AS x(id,k,a)
				WINDOW w AS (ORDER BY id ROWS UNBOUNDED PRECEDING) ORDER BY id`
			jsonWindowAggregateRoutes(t, p, b, fixture.Select(q,
				[]string{"j", "b", "sj", "sb"}, []string{"JSON", "JSONB", "JSON", "JSONB"}, [][]any{
					{`{ "a" : 2 }`, `{"a": 2}`, `{ "a" : 2 }`, `{"a": 2}`},
					{`{ "a" : 2, "b" : null }`, `{"a": 2, "b": null}`, `{ "a" : 2 }`, `{"a": 2}`},
					{`{ "a" : 2, "b" : null, "a" : 8 }`, `{"a": 8, "b": null}`, `{ "a" : 2, "a" : 8 }`, `{"a": 8}`},
				}))
			for _, f := range jsonObjectUniqueAggregateFamilies {
				t.Run(f.name, func(t *testing.T) {
					// The second occurrence is SQL NULL but still participates in uniqueness.
					bad := "SELECT " + f.name + "(k,a) OVER (ORDER BY id) FROM (VALUES (1,'a',2),(2,'a',NULL)) AS x(id,k,a) ORDER BY id DESC"
					jsonArrayAggregateError(t, p, b, bad, sqlJSONObjectAggregateDuplicate(f.typ == "JSONB", `"a"`), false)
				})
			}
		})
		t.Run("null-key", func(t *testing.T) {
			for _, f := range []struct{ name, typ string }{{"json_object_agg", "JSON"}, {"jsonb_object_agg", "JSONB"}} {
				t.Run(f.name, func(t *testing.T) {
					q := "SELECT " + f.name + "(NULL::text,a) OVER () FROM wf WHERE id=1"
					jsonArrayAggregateError(t, p, b, q, jsonObjectAggregateNullKey(f.typ), false)
				})
			}
		})
		t.Run("parameters", func(t *testing.T) {
			const q = `SELECT id, jsonb_object_agg(id, CASE WHEN id >= $1::int4 THEN a END) OVER w_rows AS v` + builtinWindowJSONFrames
			step := func(arg any, rows [][]any) fixture.Step {
				return fixture.Select(q, []string{"id", "v"}, []string{"INT4", "JSONB"}, rows, arg)
			}
			builtinWindowJSONReplay(t, p, b,
				step(1, [][]any{{int64(1), `{"1": 2}`}, {int64(2), `{"1": 2, "2": 2}`}, {int64(3), `{"2": 2, "3": null}`}, {int64(4), `{"3": null, "4": 8}`}, {int64(5), `{"5": 4}`}}),
				step(4, [][]any{{int64(1), `{"1": null}`}, {int64(2), `{"1": null, "2": null}`}, {int64(3), `{"2": null, "3": null}`}, {int64(4), `{"3": null, "4": 8}`}, {int64(5), `{"5": 4}`}}),
				step(nil, [][]any{{int64(1), `{"1": null}`}, {int64(2), `{"1": null, "2": null}`}, {int64(3), `{"2": null, "3": null}`}, {int64(4), `{"3": null, "4": null}`}, {int64(5), `{"5": null}`}}),
			)
		})
	})
}

func TestReferenceBuiltinWindowSQLJSONArray(t *testing.T) {
	jsonArrayAggregateScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		builtinWindowJSONSetup(t, p, b)
		t.Run("full-singleton", func(t *testing.T) {
			const q = `SELECT json_arrayagg(a NULL ON NULL) OVER () AS j FROM wf WHERE id=3`
			jsonWindowAggregateRoutes(t, p, b, fixture.Select(q, []string{"j"}, []string{"JSON"}, [][]any{{"[null]"}}))
		})
		t.Run("frames", func(t *testing.T) {
			const q = `SELECT id, json_arrayagg(g) OVER w_part AS partitioned,
				json_arrayagg(a NULL ON NULL RETURNING jsonb) OVER w AS peers,
				json_arrayagg(a ABSENT ON NULL) OVER (ORDER BY id) AS prefix,
				json_arrayagg(a NULL ON NULL) OVER w_rows AS sliding,
				json_arrayagg(a ABSENT ON NULL) OVER w_excl AS excluded,
				json_arrayagg(a NULL ON NULL) OVER w_prev AS preceding` + builtinWindowJSONFrames
			jsonArrayAggregateRoutes(t, p, b, fixture.Select(q,
				[]string{"id", "partitioned", "peers", "prefix", "sliding", "excluded", "preceding"},
				[]string{"INT4", "JSON", "JSONB", "JSON", "JSON", "JSON", "JSON"}, [][]any{
					{int64(1), "[1, 1, 1, 1]", "[2, 2]", "[2]", "[2]", nil, nil},
					{int64(2), "[1, 1, 1, 1]", "[2, 2]", "[2, 2]", "[2, 2]", "[2]", "[2]"},
					{int64(3), "[1, 1, 1, 1]", "[2, 2, null]", "[2, 2]", "[2, null]", "[2]", "[2]"},
					{int64(4), "[1, 1, 1, 1]", "[2, 2, null, 8]", "[2, 2, 8]", "[null, 8]", "[]", "[null]"},
					{int64(5), "[2]", "[4]", "[2, 2, 8, 4]", "[4]", nil, nil},
				}))
		})
		t.Run("range-and-groups", func(t *testing.T) {
			const q = `SELECT id, json_arrayagg(a NULL ON NULL) OVER w_range AS bounded_range, json_arrayagg(a NULL ON NULL) OVER w_groups AS bounded_groups,
				json_arrayagg(a NULL ON NULL) OVER w_gap_range AS gap_range, json_arrayagg(a NULL ON NULL) OVER w_gap_groups AS gap_groups` + builtinWindowJSONFrames
			jsonArrayAggregateRoutes(t, p, b, fixture.Select(q,
				[]string{"id", "bounded_range", "bounded_groups", "gap_range", "gap_groups"},
				[]string{"INT4", "JSON", "JSON", "JSON", "JSON"}, [][]any{
					{int64(1), "[2, 2]", "[2, 2]", "[2, 2]", "[2, 2]"},
					{int64(2), "[2, 2]", "[2, 2]", "[2, 2]", "[2, 2]"},
					{int64(3), "[2, 2, null]", "[2, 2, null]", "[2, 2, null]", "[2, 2, null]"},
					{int64(4), "[null, 8]", "[null, 8]", "[8]", "[null, 8]"},
					{int64(5), "[4]", "[4]", "[4]", "[4]"},
				}))
		})
		t.Run("typed-parameters", func(t *testing.T) {
			const q = `SELECT id,
				json_arrayagg(CASE WHEN id >= $1::int4 THEN a::text END FORMAT JSON ABSENT ON NULL RETURNING text FORMAT JSON) OVER w_rows AS j` + builtinWindowJSONFrames
			step := func(arg any, rows [][]any) fixture.Step {
				return fixture.Select(q, []string{"id", "j"}, []string{"INT4", "TEXT"}, rows, arg)
			}
			builtinWindowJSONReplay(t, p, b,
				step(1, [][]any{{int64(1), "[2]"}, {int64(2), "[2, 2]"}, {int64(3), "[2]"}, {int64(4), "[8]"}, {int64(5), "[4]"}}),
				step(4, [][]any{{int64(1), "[]"}, {int64(2), "[]"}, {int64(3), "[]"}, {int64(4), "[8]"}, {int64(5), "[4]"}}),
				step(nil, [][]any{{int64(1), "[]"}, {int64(2), "[]"}, {int64(3), "[]"}, {int64(4), "[]"}, {int64(5), "[]"}}),
			)
		})
		t.Run("formatted-input-parameter", func(t *testing.T) {
			const q = "SELECT json_arrayagg($1::text FORMAT JSON RETURNING text) OVER () AS v"
			builtinWindowJSONReplay(t, p, b,
				jsonArrayAggregateSelect(q, "TEXT", "[[1]]", "[1]"),
				jsonArrayAggregateSelect(q, "TEXT", "[[2,3]]", "[2,3]"),
				jsonArrayAggregateSelect(q, "TEXT", "[]", nil),
			)
		})
	})
}

func TestReferenceBuiltinWindowSQLJSONObject(t *testing.T) {
	sqlJSONObjectAggregateScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		builtinWindowJSONSetup(t, p, b)
		t.Run("full-singleton", func(t *testing.T) {
			const q = `SELECT json_objectagg('b' VALUE NULL::int4 ABSENT ON NULL) OVER () AS empty_obj,
				json_objectagg('é' VALUE '😀'::text RETURNING bytea FORMAT JSON ENCODING UTF8) OVER () AS utf8 FROM wf WHERE id=3`
			jsonArrayAggregateRoutes(t, p, b, fixture.Select(q,
				[]string{"empty_obj", "utf8"}, []string{"JSON", "BYTEA"}, [][]any{{`{  }`, `{ "é" : "😀" }`}}))
		})
		t.Run("frames", func(t *testing.T) {
			// Distinct keys make JSONB's unordered partition results deterministic.
			const q = `SELECT id, json_objectagg(id VALUE a NULL ON NULL RETURNING jsonb) OVER w_part AS partitioned,
				json_objectagg(id VALUE a NULL ON NULL RETURNING jsonb) OVER w AS peers,
				json_objectagg(id VALUE a NULL ON NULL RETURNING jsonb) OVER w_rows AS sliding,
				json_objectagg(id VALUE a ABSENT ON NULL RETURNING jsonb) OVER w_excl AS excluded,
				json_objectagg(id VALUE a NULL ON NULL RETURNING jsonb) OVER w_prev AS preceding` + builtinWindowJSONFrames
			const part = `{"1": 2, "2": 2, "3": null, "4": 8}`
			jsonArrayAggregateRoutes(t, p, b, fixture.Select(q,
				[]string{"id", "partitioned", "peers", "sliding", "excluded", "preceding"},
				[]string{"INT4", "JSONB", "JSONB", "JSONB", "JSONB", "JSONB"}, [][]any{
					{int64(1), part, `{"1": 2, "2": 2}`, `{"1": 2}`, nil, nil},
					{int64(2), part, `{"1": 2, "2": 2}`, `{"1": 2, "2": 2}`, `{"1": 2}`, `{"1": 2}`},
					{int64(3), part, `{"1": 2, "2": 2, "3": null}`, `{"2": 2, "3": null}`, `{"2": 2}`, `{"2": 2}`},
					{int64(4), part, part, `{"3": null, "4": 8}`, `{}`, `{"3": null}`},
					{int64(5), `{"5": 4}`, `{"5": 4}`, `{"5": 4}`, nil, nil},
				}))
		})
		t.Run("range-and-groups", func(t *testing.T) {
			const q = `SELECT id, json_objectagg(id VALUE a NULL ON NULL RETURNING jsonb) OVER w_range AS bounded_range,
				json_objectagg(id VALUE a NULL ON NULL RETURNING jsonb) OVER w_groups AS bounded_groups,
				json_objectagg(id VALUE a NULL ON NULL RETURNING jsonb) OVER w_gap_range AS gap_range,
				json_objectagg(id VALUE a NULL ON NULL RETURNING jsonb) OVER w_gap_groups AS gap_groups` + builtinWindowJSONFrames
			const pair = `{"1": 2, "2": 2}`
			const trio = `{"1": 2, "2": 2, "3": null}`
			const tail = `{"3": null, "4": 8}`
			jsonArrayAggregateRoutes(t, p, b, fixture.Select(q,
				[]string{"id", "bounded_range", "bounded_groups", "gap_range", "gap_groups"},
				[]string{"INT4", "JSONB", "JSONB", "JSONB", "JSONB"}, [][]any{
					{int64(1), pair, pair, pair, pair},
					{int64(2), pair, pair, pair, pair},
					{int64(3), trio, trio, trio, trio},
					{int64(4), tail, tail, `{"4": 8}`, tail},
					{int64(5), `{"5": 4}`, `{"5": 4}`, `{"5": 4}`, `{"5": 4}`},
				}))
		})
		t.Run("unique-state-restart", func(t *testing.T) {
			const input = " FROM (VALUES (1,'a',2),(2,'b',NULL),(3,'a',8)) AS x(id,k,a)"
			const call = "SELECT json_objectagg(k VALUE a ABSENT ON NULL WITH UNIQUE KEYS RETURNING jsonb)"
			const q = call + " OVER (ORDER BY id ROWS 1 PRECEDING) AS v" + input + " ORDER BY id"
			jsonArrayAggregateRoutes(t, p, b, fixture.Select(q, []string{"v"}, []string{"JSONB"}, [][]any{{`{"a": 2}`}, {`{"a": 2}`}, {`{"a": 8}`}}))
			const bad = call + " OVER (ORDER BY id)" + input + " ORDER BY id DESC"
			jsonArrayAggregateError(t, p, b, bad, sqlJSONObjectAggregateDuplicate(true, `"a"`), false)
		})
		t.Run("typed-parameters", func(t *testing.T) {
			const q = `SELECT id,
				json_objectagg(id VALUE CASE WHEN id >= $1::int4 THEN a END ABSENT ON NULL RETURNING bytea FORMAT JSON ENCODING UTF8) OVER w_rows AS obj` + builtinWindowJSONFrames
			step := func(arg any, rows [][]any) fixture.Step {
				return fixture.Select(q, []string{"id", "obj"}, []string{"INT4", "BYTEA"}, rows, arg)
			}
			builtinWindowJSONReplay(t, p, b,
				step(1, [][]any{{int64(1), `{ "1" : 2 }`}, {int64(2), `{ "1" : 2, "2" : 2 }`}, {int64(3), `{ "2" : 2 }`}, {int64(4), `{ "4" : 8 }`}, {int64(5), `{ "5" : 4 }`}}),
				step(4, [][]any{{int64(1), `{  }`}, {int64(2), `{  }`}, {int64(3), `{  }`}, {int64(4), `{ "4" : 8 }`}, {int64(5), `{ "5" : 4 }`}}),
				step(nil, [][]any{{int64(1), `{  }`}, {int64(2), `{  }`}, {int64(3), `{  }`}, {int64(4), `{  }`}, {int64(5), `{  }`}}),
			)
		})
	})
}
