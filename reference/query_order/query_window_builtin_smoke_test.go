package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceBuiltinWindowFeatureSmoke(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			queryWindowRun(t, p, b, fixture.Exec("CREATE TABLE w (a integer, b bigint, c numeric, f float8)", 0))
			queryWindowRun(t, p, b, fixture.Exec("INSERT INTO w VALUES (1,2,3,4),(2,3,4,5)", 2))
			t.Run("samples", func(t *testing.T) { queryWindowSmokeSamples(t, p, b) })
			t.Run("mixed", func(t *testing.T) { queryWindowSmokeMixed(t, p, b) })
		})
	}
}

func queryWindowSmokeSamples(t *testing.T, p *fixture.Pair, b fixture.Backend) {
	t.Helper()
	twice := func(q, column, typ string, value any) fixture.Step {
		return fixture.Select(q, []string{column}, []string{typ}, [][]any{{value}, {value}})
	}
	// A window's ORDER BY determines its frame, not the SELECT's output order.
	unordered := func(s fixture.Step) fixture.Step {
		s.Bag = true
		return s
	}
	// These SELECTs match .cswd/scripts/samples/repro/bug_window_test.go, including the join bind.
	for _, s := range []fixture.Step{
		twice("SELECT sum(a) OVER () FROM w", "sum", "INT8", int64(3)),
		twice("SELECT sum(b) OVER () FROM w", "sum", "NUMERIC", "5"),
		twice("SELECT sum(c) OVER () FROM w", "sum", "NUMERIC", "7"),
		twice("SELECT sum(a*b) OVER () FROM w", "sum", "NUMERIC", "8"),
		twice("SELECT avg(a) OVER () FROM w", "avg", "NUMERIC", "1.5000000000000000"),
		twice("SELECT avg(b) OVER () FROM w", "avg", "NUMERIC", "2.5000000000000000"),
		twice("SELECT avg(c) OVER () FROM w", "avg", "NUMERIC", "3.5000000000000000"),
		twice("SELECT avg(f) OVER () FROM w", "avg", "FLOAT8", float64(4.5)),
		twice("SELECT sum(f) OVER () FROM w", "sum", "FLOAT8", float64(9)),
		unordered(fixture.Select("SELECT sum(b) OVER (ORDER BY a) FROM w", []string{"sum"}, []string{"NUMERIC"}, [][]any{{"2"}, {"5"}})),
		unordered(fixture.Select("SELECT avg(a) OVER (ORDER BY a) FROM w", []string{"avg"}, []string{"NUMERIC"}, [][]any{{"1.00000000000000000000"}, {"1.5000000000000000"}})),
		fixture.Select("SELECT min(b) OVER (), max(c) OVER () FROM w", []string{"min", "max"}, []string{"INT8", "NUMERIC"}, [][]any{{int64(2), "4"}, {int64(2), "4"}}),
		unordered(fixture.Select("SELECT count(*) OVER (), row_number() OVER (ORDER BY a), rank() OVER (ORDER BY b), lag(b) OVER (ORDER BY a) FROM w",
			[]string{"count", "row_number", "rank", "lag"}, []string{"INT8", "INT8", "INT8", "INT8"},
			[][]any{{int64(2), int64(1), int64(1), nil}, {int64(2), int64(2), int64(2), int64(2)}})),
		fixture.Select("SELECT sum(a*b) OVER (), avg(a) OVER () FROM w", []string{"sum", "avg"}, []string{"NUMERIC", "NUMERIC"}, [][]any{{"8", "1.5000000000000000"}, {"8", "1.5000000000000000"}}),
		fixture.Select("SELECT sum(x.b) OVER () FROM w x JOIN w y USING (a) WHERE x.a = $1 ORDER BY x.b", []string{"sum"}, []string{"NUMERIC"}, [][]any{{"2"}}, 1),
		fixture.Select("SELECT y.f, x.a, sum(x.a*x.b) OVER (), avg(x.a) OVER () FROM w x JOIN w y ON y.a=x.a ORDER BY y.f",
			[]string{"f", "a", "sum", "avg"}, []string{"FLOAT8", "INT4", "NUMERIC", "NUMERIC"}, [][]any{
				{float64(4), int64(1), "8", "1.5000000000000000"},
				{float64(5), int64(2), "8", "1.5000000000000000"},
			}),
		unordered(fixture.Select("SELECT string_agg(a::text, ',') OVER (ORDER BY a) FROM w", []string{"string_agg"}, []string{"TEXT"}, [][]any{{"1"}, {"1,2"}})),
		twice("SELECT bool_and(a>0) OVER () FROM w", "bool_and", "BOOL", true),
		twice("SELECT stddev(a) OVER () FROM w", "stddev", "NUMERIC", "0.70710678118654752440"),
		unordered(fixture.Select("SELECT b, sum(sum(a)) OVER (ORDER BY b) FROM w GROUP BY b", []string{"b", "sum"}, []string{"INT8", "NUMERIC"}, [][]any{{int64(2), "1"}, {int64(3), "3"}})),
	} {
		t.Run(s.Query, func(t *testing.T) { queryWindowRun(t, p, b, s) })
	}
	const arrayQuery = "SELECT array_agg(a) OVER () FROM w"
	t.Run(arrayQuery, func(t *testing.T) { queryWindowSmokeUnorderedArray(t, p, b, arrayQuery) })
}

func queryWindowSmokeUnorderedArray(t *testing.T, p *fixture.Pair, b fixture.Backend, q string) {
	t.Helper()
	rows, err := b.DB.QueryContext(p.Ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil || len(columns) != 1 || columns[0] != "array_agg" {
		t.Fatalf("columns: %v, error: %v", columns, err)
	}
	types, err := rows.ColumnTypes()
	if err != nil || len(types) != 1 {
		t.Fatalf("column types: %v, error: %v", types, err)
	}
	if typ := types[0].DatabaseTypeName(); typ != "_INT4" {
		t.Fatalf("database type %q, want _INT4", typ)
	}
	var first string
	var n int
	for rows.Next() {
		var raw any
		if err := rows.Scan(&raw); err != nil {
			t.Fatal(err)
		}
		fixture.AssertRawValue(t, b.PG, "_INT4", raw)
		value, _ := fixture.Normalize(raw).(string)
		if value != "{1,2}" && value != "{2,1}" {
			t.Fatalf("array %q, want one each of 1 and 2", value)
		}
		if n == 0 {
			first = value
		} else if value != first {
			t.Fatalf("array %q differs from first row's full-partition result %q", value, first)
		}
		n++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("rows = %d, want 2", n)
	}
}

func queryWindowSmokeMixed(t *testing.T, p *fixture.Pair, b fixture.Backend) {
	t.Helper()
	queryWindowRun(t, p, b, fixture.Exec("DROP TABLE w", 0))
	queryWindowRun(t, p, b, fixture.Exec("CREATE TABLE w (g int, a int, b text)", 0))
	queryWindowRun(t, p, b, fixture.Exec("INSERT INTO w VALUES (1,1,'x'),(1,2,NULL),(2,3,'z')", 3))
	const q = "SELECT a,count(b) OVER(ORDER BY a),avg(a) OVER(PARTITION BY g),min(a) OVER(ORDER BY a ROWS 1 PRECEDING),string_agg(b,',') OVER(ORDER BY a),array_agg(a) OVER(ORDER BY a) FROM w ORDER BY a"
	queryWindowRun(t, p, b, fixture.Select(q,
		[]string{"a", "count", "avg", "min", "string_agg", "array_agg"},
		[]string{"INT4", "INT8", "NUMERIC", "INT4", "TEXT", "_INT4"}, [][]any{
			{int64(1), int64(1), "1.5000000000000000", int64(1), "x", "{1}"},
			{int64(2), int64(1), "1.5000000000000000", int64(1), "x", "{1,2}"},
			{int64(3), int64(2), "3.0000000000000000", int64(2), "x,z", "{1,2,3}"},
		}))
}
