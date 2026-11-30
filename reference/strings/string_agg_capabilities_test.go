package reference_test

import (
	"strings"
	"stuntgres/reference/fixture"
	"testing"
)

func TestReferenceStringAggCapabilityBoundaries(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, backend := range p.Backends() {
		t.Run(backend.Name, func(t *testing.T) {
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, backend.DB, backend.Recorder, s) }
			run(fixture.Exec("CREATE TABLE capabilities(id INT,v TEXT,d TEXT)", 0))
			run(fixture.Exec("INSERT INTO capabilities VALUES(1,'a','/'),(2,'a','/'),(3,'a','!'),(4,NULL,'?')", 4))
			for _, tc := range []struct {
				name, q, label, typ string
				rows                [][]any
			}{
				{"distinct-tuples", "SELECT string_agg(DISTINCT v,d ORDER BY d) FROM capabilities", "string_agg", "TEXT", [][]any{{"a/a"}}},
				{"all", "SELECT string_agg(ALL v,d ORDER BY id) FROM capabilities", "string_agg", "TEXT", [][]any{{"a/a!a"}}},
				{"filter-true", "SELECT string_agg(v,d ORDER BY id) FILTER (WHERE id=3) FROM capabilities", "string_agg", "TEXT", [][]any{{"a"}}},
				{"filter-false", "SELECT string_agg(v,d ORDER BY id) FILTER (WHERE FALSE) FROM capabilities", "string_agg", "TEXT", [][]any{{nil}}},
				{"filter-null", "SELECT string_agg(v,d ORDER BY id) FILTER (WHERE NULL) FROM capabilities", "string_agg", "TEXT", [][]any{{nil}}},
				{"over", "SELECT string_agg(v,d) OVER (ORDER BY id ROWS BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING) FROM capabilities ORDER BY id", "string_agg", "TEXT", [][]any{{"a/a!a"}, {"a/a!a"}, {"a/a!a"}, {"a/a!a"}}},
				{"sibling-order", "SELECT count(v ORDER BY id) FROM capabilities", "count", "INT8", [][]any{{int64(3)}}},
				{"no-from", "SELECT string_agg('x',',')", "string_agg", "TEXT", [][]any{{"x"}}},
			} {
				t.Run(tc.name, func(t *testing.T) {
					for _, prepared := range []bool{false, true} {
						t.Run(map[bool]string{false: "direct", true: "prepared"}[prepared], func(t *testing.T) {
							s := fixture.Select(tc.q, []string{tc.label}, []string{tc.typ}, tc.rows)
							s.Prepared = prepared
							fixture.RunStep(t, p.Ctx, backend.DB, backend.Recorder, s)
						})
					}
				})
			}
			q := "INSERT INTO capabilities VALUES(5,'leaked','!'); SELECT string_agg(DISTINCT v,d ORDER BY id) FROM capabilities"
			want := fixture.ControlsReferenceDiagnostic("42P10", "in an aggregate with DISTINCT, ORDER BY expressions must appear in argument list")
			want.Position = fixture.Position(strings.Index(q, "id) FROM") + 1)
			run(fixture.ErrorDiagnostic(q, want))
			sentinel := fixture.Select("SELECT id FROM capabilities ORDER BY id", []string{"id"}, []string{"INT4"}, [][]any{{int64(1)}, {int64(2)}, {int64(3)}, {int64(4)}})
			run(sentinel)
			batch := fixture.ImplicitError(q, fixture.Diagnostic{Code: "42601", Message: "cannot insert multiple commands into a prepared statement"})
			batch.ErrorStage = "prepare"
			run(fixture.Prepared(batch))
			run(sentinel)
			batch.Args = []any{5}
			batch.ErrorStage = "execute"
			run(batch)
			run(sentinel)
		})
	}
}

func TestReferenceBuiltinWindowString(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }
			both := func(s fixture.Step) {
				run(s)
				run(fixture.Prepared(s))
			}
			run(fixture.Exec("CREATE TABLE wf(id int4,g int4,k int4,a int4)", 0))
			run(fixture.Exec("INSERT INTO wf VALUES (1,1,1,2),(2,1,1,2),(3,1,2,NULL),(4,1,3,8),(5,2,1,4)", 5))

			// The unordered windows use a singleton or equal payloads within a partition.
			both(fixture.Select("SELECT string_agg(a::text,'|') OVER () AS whole FROM wf WHERE id=5",
				[]string{"whole"}, []string{"TEXT"}, [][]any{{"4"}}))
			both(fixture.Select(`SELECT id,
				string_agg(g::text,'|') OVER (PARTITION BY g) AS by_group,
				string_agg(a::text,'|') OVER w AS peer_prefix,
				string_agg(a::text,'|') OVER (PARTITION BY g ORDER BY id ROWS 1 PRECEDING) AS moving,
				string_agg(a::text,'|') OVER (PARTITION BY g ORDER BY id ROWS 1 PRECEDING EXCLUDE CURRENT ROW) AS excluded,
				string_agg(a::text,'|') OVER (PARTITION BY g ORDER BY id ROWS BETWEEN 1 PRECEDING AND 1 PRECEDING) AS previous,
				string_agg(a::text,'|') OVER (ORDER BY id ROWS BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING) AS whole
				FROM wf WINDOW w AS (PARTITION BY g ORDER BY k) ORDER BY id`,
				[]string{"id", "by_group", "peer_prefix", "moving", "excluded", "previous", "whole"},
				[]string{"INT4", "TEXT", "TEXT", "TEXT", "TEXT", "TEXT", "TEXT"}, [][]any{
					{int64(1), "1|1|1|1", "2|2", "2", nil, nil, "2|2|8|4"},
					{int64(2), "1|1|1|1", "2|2", "2|2", "2", "2", "2|2|8|4"},
					{int64(3), "1|1|1|1", "2|2", "2", "2", "2", "2|2|8|4"},
					{int64(4), "1|1|1|1", "2|2|8", "8", nil, nil, "2|2|8|4"},
					{int64(5), "2", "4", "4", nil, nil, "2|2|8|4"},
				}))

			// Spell the NULL as n here so the gap distinguishes RANGE from GROUPS.
			both(fixture.Select(`SELECT id,
				string_agg(coalesce(a::text,'n'),'|') OVER (PARTITION BY g ORDER BY k RANGE 1 PRECEDING) AS near_range,
				string_agg(coalesce(a::text,'n'),'|') OVER (PARTITION BY g ORDER BY k GROUPS 1 PRECEDING) AS near_groups,
				string_agg(coalesce(a::text,'n'),'|') OVER (PARTITION BY g ORDER BY gap RANGE 1 PRECEDING) AS gap_range,
				string_agg(coalesce(a::text,'n'),'|') OVER (PARTITION BY g ORDER BY gap GROUPS 1 PRECEDING) AS gap_groups
				FROM (SELECT wf.*, CASE WHEN id=4 THEN 4 ELSE k END AS gap FROM wf) AS keyed ORDER BY id`,
				[]string{"id", "near_range", "near_groups", "gap_range", "gap_groups"},
				[]string{"INT4", "TEXT", "TEXT", "TEXT", "TEXT"}, [][]any{
					{int64(1), "2|2", "2|2", "2|2", "2|2"},
					{int64(2), "2|2", "2|2", "2|2", "2|2"},
					{int64(3), "2|2|n", "2|2|n", "2|2|n", "2|2|n"},
					{int64(4), "n|8", "n|8", "8", "n|8"},
					{int64(5), "4", "4", "4", "4"},
				}))

			run(fixture.Exec("CREATE TABLE wf_delimiters(id int4,v text,d text,b bytea,s bytea)", 0))
			run(fixture.Exec("INSERT INTO wf_delimiters VALUES (1,'a','!','a','!'),(2,'b',NULL,'b',NULL),(3,'c','/','c','/')", 3))
			const prefix = `SELECT id,string_agg(v,d) OVER w AS t,string_agg(b,s) OVER w AS bytes
				FROM wf_delimiters WINDOW w AS (ORDER BY id ROWS UNBOUNDED PRECEDING)`
			s := fixture.Select("SELECT t,bytes,encode(bytes,'hex') AS hex FROM ("+prefix+") AS prefixes ORDER BY id",
				[]string{"t", "bytes", "hex"}, []string{"TEXT", "BYTEA", "TEXT"},
				[][]any{{"a", "a", "61"}, {"ab", "ab", "6162"}, {"ab/c", "ab/c", "61622f63"}})
			both(s)
			run(fixture.Exec("CREATE VIEW wf_string_prefixes AS "+prefix, 0))
			s.Query = "SELECT t,bytes,encode(bytes,'hex') AS hex FROM wf_string_prefixes ORDER BY id"
			both(s)

			const q = `SELECT id,string_agg((CASE WHEN id >= $1::int4 THEN a END)::text,$2::text)
				OVER (PARTITION BY g ORDER BY id ROWS BETWEEN ($3::bigint) PRECEDING AND CURRENT ROW) AS moving
				FROM wf ORDER BY id`
			stmt, err := b.DB.PrepareContext(p.Ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			defer stmt.Close()
			held := fixture.HeldStatement{Executor: b.DB, Statement: stmt, SQL: q}
			for _, tc := range []struct {
				threshold int
				delimiter any
				offset    int64
				values    []any
			}{
				{1, "|", 1, []any{"2", "2|2", "2", "8", "4"}},
				{4, "/", 1, []any{nil, nil, nil, "8", "4"}},
				{1, nil, 2, []any{"2", "22", "22", "28", "4"}},
			} {
				rows := make([][]any, len(tc.values))
				for i, value := range tc.values {
					rows[i] = []any{int64(i + 1), value}
				}
				fixture.RunStep(t, p.Ctx, held, b.Recorder,
					fixture.Select(q, []string{"id", "moving"}, []string{"INT4", "TEXT"}, rows, tc.threshold, tc.delimiter, tc.offset))
			}
		})
	}
}
