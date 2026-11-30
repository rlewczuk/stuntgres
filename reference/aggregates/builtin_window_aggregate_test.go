package reference_test

import (
	"slices"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

type builtinWindowFixture struct {
	pair    *fixture.Pair
	backend fixture.Backend
}

func builtinWindowScenario(t *testing.T, body func(*testing.T, builtinWindowFixture)) {
	t.Helper()
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			w := builtinWindowFixture{p, b}
			w.run(t, fixture.Exec("CREATE TABLE wf(id INT, g INT, k INT, a INT)", 0))
			w.run(t, fixture.Exec("INSERT INTO wf VALUES (1,1,1,2),(2,1,1,2),(3,1,2,NULL),(4,1,3,8),(5,2,1,4)", 5))
			body(t, w)
		})
	}
}

func (w builtinWindowFixture) run(t *testing.T, s fixture.Step) {
	t.Helper()
	fixture.RunStep(t, w.pair.Ctx, w.backend.DB, w.backend.Recorder, s)
}

func (w builtinWindowFixture) both(t *testing.T, s fixture.Step) {
	t.Helper()
	for _, prepared := range []bool{false, true} {
		s.Prepared = prepared
		if s.State != "" {
			s.ErrorStage = "execute"
			if prepared {
				s.ErrorStage = "prepare"
			}
		}
		w.run(t, s)
	}
}

func (w builtinWindowFixture) selectStep(q string, columns, types []string, rows [][]any) fixture.Step {
	if slices.Contains(types, "INT4MULTIRANGE") {
		return rangeAggregateStep(w.backend.PG, q, columns, types, rows)
	}
	return fixture.Select(q, columns, types, rows)
}

type builtinWindowColumn struct {
	expression, alias, typ string
}

// These label the input lists selected by the SQL frames, not SQL-computed
// expectations. Each family supplies its own literal result for each list.
type builtinWindowInput int

const (
	wfAll      builtinWindowInput = iota // 2, 2, NULL, 8, 4 (unordered)
	wfGroup                              // 2, 2, NULL, 8
	wfFour                               // 4
	wfTwoTwo                             // 2, 2
	wfTwoTwoNull                         // 2, 2, NULL
	wfTwo                                // 2
	wfTwoNull                            // 2, NULL
	wfNullEight                          // NULL, 8
	wfEmpty                              // no rows
	wfNull                               // only NULL input, one or more member rows
	wfEight                              // 8
	wfInputCount
)

type builtinWindowGoldens [wfInputCount][]any

type builtinWindowMembers [5]builtinWindowInput

const builtinWindowRows = "(PARTITION BY g ORDER BY id ROWS 1 PRECEDING)"

var builtinWindowSliding = builtinWindowMembers{wfTwo, wfTwoTwo, wfTwoNull, wfNullEight, wfFour}
var builtinWindowPrior = builtinWindowMembers{wfEmpty, wfTwo, wfTwo, wfNull, wfEmpty}
var builtinWindowBounded = builtinWindowMembers{wfTwoTwo, wfTwoTwo, wfTwoTwoNull, wfNullEight, wfFour}

func (w builtinWindowFixture) matrix(t *testing.T, projection []builtinWindowColumn, goldens builtinWindowGoldens) {
	t.Helper()
	for _, frame := range []struct {
		name, over string
		members    builtinWindowMembers
	}{
		{"full", "()", builtinWindowMembers{wfAll, wfAll, wfAll, wfAll, wfAll}},
		{"partition", "(PARTITION BY g)", builtinWindowMembers{wfGroup, wfGroup, wfGroup, wfGroup, wfFour}},
		{"named_peers", "w", builtinWindowMembers{wfTwoTwo, wfTwoTwo, wfTwoTwoNull, wfGroup, wfFour}},
		{"sliding", builtinWindowRows, builtinWindowSliding},
		{"exclude_current", "(PARTITION BY g ORDER BY id ROWS 1 PRECEDING EXCLUDE CURRENT ROW)", builtinWindowPrior},
		{"preceding_only", "(PARTITION BY g ORDER BY id ROWS BETWEEN 1 PRECEDING AND 1 PRECEDING)", builtinWindowPrior},
		{"range", "(w RANGE BETWEEN 1 PRECEDING AND CURRENT ROW)", builtinWindowBounded},
		{"groups", "(w GROUPS BETWEEN 1 PRECEDING AND CURRENT ROW)", builtinWindowBounded},
		{"range_gap", "(gap RANGE BETWEEN 1 PRECEDING AND CURRENT ROW)", builtinWindowMembers{wfTwoTwo, wfTwoTwo, wfTwoTwoNull, wfEight, wfFour}},
		{"groups_gap", "(gap GROUPS BETWEEN 1 PRECEDING AND CURRENT ROW)", builtinWindowBounded},
	} {
		t.Run(frame.name, func(t *testing.T) {
			w.both(t, w.frameStep(projection, "a", frame.over, goldens, frame.members))
		})
	}
	t.Run("held_parameters", func(t *testing.T) {
		const input = "CASE WHEN id >= $1::int4 THEN a END"
		const over = builtinWindowRows
		first := w.frameStep(projection, input, over, goldens, builtinWindowSliding)
		stmt, err := w.backend.DB.PrepareContext(w.pair.Ctx, first.Query)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := stmt.Close(); err != nil {
				t.Errorf("statement close: %v", err)
			}
		}()
		held := fixture.HeldStatement{Executor: w.backend.DB, Statement: stmt, SQL: first.Query}
		for _, bind := range []struct {
			arg     any
			members builtinWindowMembers
		}{
			{1, builtinWindowSliding},
			{4, builtinWindowMembers{wfNull, wfNull, wfNull, wfNullEight, wfFour}},
			{nil, builtinWindowMembers{wfNull, wfNull, wfNull, wfNull, wfNull}},
		} {
			s := first
			s.Args = []any{bind.arg}
			s.Rows = builtinWindowRowsFor(goldens, bind.members)
			fixture.RunStep(t, w.pair.Ctx, held, w.backend.Recorder, s)
		}
	})
}

func builtinWindowRowsFor(goldens builtinWindowGoldens, members builtinWindowMembers) [][]any {
	rows := make([][]any, len(members))
	for i, member := range members {
		rows[i] = append([]any{int64(i + 1)}, goldens[member]...)
	}
	return rows
}

func (w builtinWindowFixture) frameStep(projection []builtinWindowColumn, argument, over string, goldens builtinWindowGoldens, members builtinWindowMembers) fixture.Step {
	cols, types := []string{"id"}, []string{"INT4"}
	var q strings.Builder
	q.WriteString("SELECT id")
	replace := strings.NewReplacer("@input", argument, "@over", "OVER "+over)
	for _, col := range projection {
		q.WriteString(", ")
		replace.WriteString(&q, col.expression)
		q.WriteString(" AS ")
		q.WriteString(col.alias)
		cols, types = append(cols, col.alias), append(types, col.typ)
	}
	q.WriteString(` FROM wf WINDOW w AS (PARTITION BY g ORDER BY k),
		gap AS (PARTITION BY g ORDER BY CASE WHEN id = 4 THEN 4 ELSE k END) ORDER BY id`)
	return w.selectStep(q.String(), cols, types, builtinWindowRowsFor(goldens, members))
}

func TestReferenceBuiltinWindowAvg(t *testing.T) {
	builtinWindowScenario(t, func(t *testing.T, w builtinWindowFixture) {
		two := []any{"2.0000000000000000", float64(2), "02:00:00"}
		four := []any{"4.0000000000000000", float64(4), "04:00:00"}
		eight := []any{"8.0000000000000000", float64(8), "08:00:00"}
		w.matrix(t, []builtinWindowColumn{
			{"avg(@input) @over", "mean", "NUMERIC"},
			{"avg((@input)::float8) @over", "float_mean", "FLOAT8"},
			{"avg((@input)::float8 * INTERVAL '1 hour') @over", "interval_mean", "INTERVAL"},
		}, builtinWindowGoldens{
			wfAll: four, wfGroup: four, wfFour: four,
			wfTwoTwo: two, wfTwoTwoNull: two, wfTwo: two, wfTwoNull: two,
			wfNullEight: eight, wfEight: eight, wfEmpty: {nil, nil, nil}, wfNull: {nil, nil, nil},
		})
		t.Run("range_and_groups_gap", func(t *testing.T) {
			// The NULL member at key 2 is visible here: only GROUPS includes it
			// in the frame at the next group (key 4).
			w.both(t, fixture.Select(`SELECT id,
				avg(COALESCE(a, 2)) OVER (gap RANGE BETWEEN 1 PRECEDING AND CURRENT ROW) AS range_mean,
				avg(COALESCE(a, 2)) OVER (gap GROUPS BETWEEN 1 PRECEDING AND CURRENT ROW) AS groups_mean
				FROM wf WINDOW gap AS (PARTITION BY g ORDER BY CASE WHEN id = 4 THEN 4 ELSE k END) ORDER BY id`,
				[]string{"id", "range_mean", "groups_mean"}, []string{"INT4", "NUMERIC", "NUMERIC"},
				[][]any{
					{int64(1), "2.0000000000000000", "2.0000000000000000"},
					{int64(2), "2.0000000000000000", "2.0000000000000000"},
					{int64(3), "2.0000000000000000", "2.0000000000000000"},
					{int64(4), "8.0000000000000000", "5.0000000000000000"},
					{int64(5), "4.0000000000000000", "4.0000000000000000"},
				}))
		})
		t.Run("overloads", func(t *testing.T) {
			w.both(t, fixture.Select(`SELECT avg(a::int2) OVER () AS small_mean,
				avg(a::int8) OVER () AS big_mean, avg(a::numeric) OVER () AS numeric_mean,
				avg(a::float4) OVER () AS real_mean FROM wf WHERE id = 1`,
				[]string{"small_mean", "big_mean", "numeric_mean", "real_mean"},
				[]string{"NUMERIC", "NUMERIC", "NUMERIC", "FLOAT8"},
				[][]any{{"2.0000000000000000", "2.0000000000000000", "2.0000000000000000", float64(2)}}))
		})
		t.Run("binding_diagnostics", func(t *testing.T) {
			missing := fixture.ControlsReferenceDiagnostic("42704", `window "missing" does not exist`)
			missing.Position = "20"
			s := fixture.ErrorDiagnostic("SELECT avg(a) OVER missing FROM wf", missing)
			s.SelectRows = true
			w.both(t, s)
			bad := fixture.ControlsReferenceDiagnostic("42883", "function avg(boolean) does not exist")
			bad.Position, bad.Hint = "14", "No function matches the given name and argument types. You might need to add explicit type casts."
			for _, over := range []string{"", " OVER ()"} {
				s := fixture.ErrorDiagnostic("SELECT /*é*/ avg(TRUE)"+over+" FROM wf WHERE FALSE", bad)
				s.SelectRows = true
				w.both(t, s)
			}
		})
	})
}

func TestReferenceBuiltinWindowExtrema(t *testing.T) {
	builtinWindowScenario(t, func(t *testing.T, w builtinWindowFixture) {
		two := []any{int64(2), int64(2)}
		eight := []any{int64(8), int64(8)}
		w.matrix(t, []builtinWindowColumn{
			{"min(@input) @over", "lo", "INT4"},
			{"max(@input) @over", "hi", "INT4"},
		}, builtinWindowGoldens{
			wfAll: {int64(2), int64(8)}, wfGroup: {int64(2), int64(8)}, wfFour: {int64(4), int64(4)},
			wfTwoTwo: two, wfTwoTwoNull: two, wfTwo: two, wfTwoNull: two,
			wfNullEight: eight, wfEight: eight, wfEmpty: {nil, nil}, wfNull: {nil, nil},
		})
		t.Run("collation_and_types", func(t *testing.T) {
			w.run(t, fixture.Exec("CREATE DOMAIN wf_int AS INTEGER", 0))
			w.run(t, fixture.Exec("CREATE TABLE wf_extra(id INT, v TEXT, span INTERVAL, d wf_int)", 0))
			w.run(t, fixture.Exec("INSERT INTO wf_extra VALUES (1,'Z','2 hours',5),(2,'a','1 hour',9)", 2))
			want := []any{"Z", "a", true, "01:00:00", "02:00:00", int64(5), int64(9)}
			w.both(t, fixture.Select(`SELECT min(v COLLATE "C") OVER () AS lo, max(v COLLATE "C") OVER () AS hi,
				(min(v COLLATE "C") OVER ()) < 'a' AS collated,
				min(span) OVER () AS short_span, max(span) OVER () AS long_span,
				min(d) OVER () AS domain_lo, max(d) OVER () AS domain_hi FROM wf_extra ORDER BY id`,
				[]string{"lo", "hi", "collated", "short_span", "long_span", "domain_lo", "domain_hi"},
				[]string{"TEXT", "TEXT", "BOOL", "INTERVAL", "INTERVAL", "INT4", "INT4"}, [][]any{want, want}))
		})
	})
}

func TestReferenceBuiltinWindowSum(t *testing.T) {
	builtinWindowScenario(t, func(t *testing.T, w builtinWindowFixture) {
		two := []any{"$2.00", "02:00:00", "2"}
		eight := []any{"$8.00", "08:00:00", "8"}
		w.matrix(t, []builtinWindowColumn{
			{"sum((@input)::text::money) @over", "money_total", "MONEY"},
			{"sum((@input)::float8 * INTERVAL '1 hour') @over", "interval_total", "INTERVAL"},
			{"sum((@input)::numeric) @over", "numeric_total", "NUMERIC"},
		}, builtinWindowGoldens{
			wfAll: {"$16.00", "16:00:00", "16"}, wfGroup: {"$12.00", "12:00:00", "12"}, wfFour: {"$4.00", "04:00:00", "4"},
			wfTwoTwo: {"$4.00", "04:00:00", "4"}, wfTwoTwoNull: {"$4.00", "04:00:00", "4"}, wfTwo: two, wfTwoNull: two,
			wfNullEight: eight, wfEight: eight, wfEmpty: {nil, nil, nil}, wfNull: {nil, nil, nil},
		})
	})
}

func TestReferenceBuiltinWindowBoolean(t *testing.T) {
	builtinWindowScenario(t, func(t *testing.T, w builtinWindowFixture) {
		allFalse := []any{false, false, false}
		allTrue := []any{true, true, true}
		w.matrix(t, []builtinWindowColumn{
			{"bool_and((@input) > 3) @over", "conjunction", "BOOL"},
			{"bool_or((@input) > 3) @over", "disjunction", "BOOL"},
			{"every((@input) > 3) @over", "all_true", "BOOL"},
		}, builtinWindowGoldens{
			wfAll: {false, true, false}, wfGroup: {false, true, false}, wfFour: allTrue,
			wfTwoTwo: allFalse, wfTwoTwoNull: allFalse, wfTwo: allFalse, wfTwoNull: allFalse,
			wfNullEight: allTrue, wfEight: allTrue, wfEmpty: {nil, nil, nil}, wfNull: {nil, nil, nil},
		})
	})
}

func builtinWindowCalls(names []string, args, over string) string {
	calls := make([]string, len(names))
	for i, name := range names {
		calls[i] = name + "(" + args + ") OVER " + over + " AS " + name
	}
	return strings.Join(calls, ", ")
}

func TestReferenceBuiltinWindowBitwise(t *testing.T) {
	builtinWindowScenario(t, func(t *testing.T, w builtinWindowFixture) {
		two := []any{int64(2), int64(2), int64(2)}
		pair := []any{int64(2), int64(2), int64(0)}
		eight := []any{int64(8), int64(8), int64(8)}
		full := []any{int64(0), int64(14), int64(12)}
		w.matrix(t, []builtinWindowColumn{
			{"bit_and(@input) @over", "bits_and", "INT4"},
			{"bit_or(@input) @over", "bits_or", "INT4"},
			{"bit_xor(@input) @over", "bits_xor", "INT4"},
		}, builtinWindowGoldens{
			wfAll: full, wfGroup: {int64(0), int64(10), int64(8)}, wfFour: {int64(4), int64(4), int64(4)},
			wfTwoTwo: pair, wfTwoTwoNull: pair, wfTwo: two, wfTwoNull: two,
			wfNullEight: eight, wfEight: eight, wfEmpty: {nil, nil, nil}, wfNull: {nil, nil, nil},
		})
		names := []string{"bit_and", "bit_or", "bit_xor"}
		for _, typ := range []string{"INT2", "INT8"} {
			t.Run(typ, func(t *testing.T) {
				q := "SELECT " + builtinWindowCalls(names, "a::"+typ, "()") + " FROM wf"
				types := []string{typ, typ, typ}
				w.both(t, fixture.Select(q+" ORDER BY id", names, types, [][]any{full, full, full, full, full}))
				w.both(t, fixture.Select(q+" WHERE id IN (1,2) ORDER BY id", names, types, [][]any{pair, pair}))
			})
		}
		t.Run("fixed_bit", func(t *testing.T) {
			const bits = "CASE a WHEN 2 THEN B'0010' WHEN 8 THEN B'1010' END"
			q := "SELECT " + builtinWindowCalls(names, bits, "()") + " FROM wf WHERE g = 1 ORDER BY id"
			want := []any{"0010", "1010", "1010"}
			w.both(t, fixture.Select(q, names, []string{"BIT", "BIT", "BIT"}, [][]any{want, want, want, want}))
		})
	})
}

func (w builtinWindowFixture) seedPairs(t *testing.T) {
	t.Helper()
	w.run(t, fixture.Exec("CREATE TABLE wf_pairs(id INT, x FLOAT8, y FLOAT8)", 0))
	w.run(t, fixture.Exec("INSERT INTO wf_pairs VALUES (1,1,3),(2,3,7),(3,NULL,9)", 3))
}

func TestReferenceBuiltinWindowStatistics(t *testing.T) {
	builtinWindowScenario(t, func(t *testing.T, w builtinWindowFixture) {
		zero := []any{"0.00"}
		w.matrix(t, []builtinWindowColumn{{"(var_pop(@input) @over)::numeric(6,2)", "population_variance", "NUMERIC"}}, builtinWindowGoldens{
			wfAll: {"6.00"}, wfGroup: {"8.00"}, wfFour: zero,
			wfTwoTwo: zero, wfTwoTwoNull: zero, wfTwo: zero, wfTwoNull: zero,
			wfNullEight: zero, wfEight: zero, wfEmpty: {nil}, wfNull: {nil},
		})
		t.Run("dispersion_aliases", func(t *testing.T) {
			w.seedPairs(t)
			q := "SELECT " + builtinWindowCalls(statisticalNames, "x", "r") + `, var_pop(x::numeric) OVER r AS numeric_var
				FROM wf_pairs WINDOW r AS (ORDER BY id ROWS UNBOUNDED PRECEDING) ORDER BY id`
			cols := append(slices.Clone(statisticalNames), "numeric_var")
			const sqrtTwo = float64(1.4142135623730951)
			pair := []any{float64(1), float64(2), float64(2), float64(1), sqrtTwo, sqrtTwo, "1.00000000000000000000"}
			w.both(t, fixture.Select(q, cols, []string{"FLOAT8", "FLOAT8", "FLOAT8", "FLOAT8", "FLOAT8", "FLOAT8", "NUMERIC"},
				[][]any{{float64(0), nil, nil, float64(0), nil, nil, "0"}, pair, pair}))
		})
	})
}

func TestReferenceBuiltinWindowRegression(t *testing.T) {
	builtinWindowScenario(t, func(t *testing.T, w builtinWindowFixture) {
		zero := []any{int64(0), nil}
		one := []any{int64(1), float64(2)}
		two := []any{int64(2), float64(2)}
		eight := []any{int64(1), float64(8)}
		w.matrix(t, []builtinWindowColumn{
			{"regr_count(a, @input) @over", "pairs", "INT8"},
			{"regr_avgx(a, @input) @over", "mean_x", "FLOAT8"},
		}, builtinWindowGoldens{
			wfAll: {int64(4), float64(4)}, wfGroup: {int64(3), float64(4)}, wfFour: {int64(1), float64(4)},
			wfTwoTwo: two, wfTwoTwoNull: two, wfTwo: one, wfTwoNull: one,
			wfNullEight: eight, wfEight: eight, wfEmpty: zero, wfNull: zero,
		})
		t.Run("pair_statistics", func(t *testing.T) {
			w.seedPairs(t)
			names := append(slices.Clone(correlationNames), regressionNames...)
			types := append(slices.Clone(correlationTypes), "FLOAT8", "FLOAT8", "FLOAT8", "FLOAT8")
			q := "SELECT " + builtinWindowCalls(names, "y,x", "r") + " FROM wf_pairs"
			pair := []any{float64(1), float64(2), float64(4), float64(2), float64(5), int64(2), float64(1), float64(1), float64(2), float64(2), float64(4), float64(8)}
			single := []any{nil, float64(0), nil, float64(1), float64(3), int64(1), nil, nil, nil, float64(0), float64(0), float64(0)}
			empty := []any{nil, nil, nil, nil, nil, int64(0), nil, nil, nil, nil, nil, nil}
			w.both(t, fixture.Select(q+" WINDOW r AS (ORDER BY id ROWS UNBOUNDED PRECEDING) ORDER BY id", names, types, [][]any{single, pair, pair}))
			w.both(t, fixture.Select(q+" WHERE id = 1 WINDOW r AS (ORDER BY id ROWS CURRENT ROW EXCLUDE CURRENT ROW)", names, types, [][]any{empty}))
		})
	})
}

func TestReferenceBuiltinWindowRange(t *testing.T) {
	builtinWindowScenario(t, func(t *testing.T, w builtinWindowFixture) {
		const ranges = "CASE (@input) WHEN 2 THEN '[1,4)'::int4range WHEN 8 THEN '[3,6)'::int4range WHEN 4 THEN '[10,12)'::int4range END"
		two := []any{"{[1,4)}", "[1,4)"}
		eight := []any{"{[3,6)}", "[3,6)"}
		w.matrix(t, []builtinWindowColumn{
			{"range_agg(" + ranges + ") @over", "range_union", "INT4MULTIRANGE"},
			{"range_intersect_agg(" + ranges + ") @over", "range_intersection", "INT4RANGE"},
		}, builtinWindowGoldens{
			wfAll: {"{[1,6),[10,12)}", "empty"}, wfGroup: {"{[1,6)}", "[3,4)"}, wfFour: {"{[10,12)}", "[10,12)"},
			wfTwoTwo: two, wfTwoTwoNull: two, wfTwo: two, wfTwoNull: two,
			wfNullEight: eight, wfEight: eight, wfEmpty: {nil, nil}, wfNull: {nil, nil},
		})
		t.Run("multirange_input", func(t *testing.T) {
			w.run(t, fixture.Exec("CREATE TABLE wf_multi(id INT, r INT4MULTIRANGE)", 0))
			w.run(t, fixture.Exec("INSERT INTO wf_multi VALUES (1,'{[1,4),[8,10)}'),(2,'{[3,6)}'),(3,'{[3,4)}'),(4,'{[4,7)}'),(5,NULL)", 5))
			q := `SELECT range_agg(r) OVER w AS range_union, range_intersect_agg(r) OVER w AS range_intersection
				FROM wf_multi WINDOW w AS (ORDER BY id ROWS UNBOUNDED PRECEDING) ORDER BY id`
			merged := []any{"{[1,6),[8,10)}", "{[3,4)}"}
			// After the later transition reuses an owned intersection buffer,
			// earlier published prefixes must still carry their exact members.
			tail := []any{"{[1,7),[8,10)}", "{}"}
			w.both(t, w.selectStep(q, []string{"range_union", "range_intersection"}, []string{"INT4MULTIRANGE", "INT4MULTIRANGE"},
				[][]any{{"{[1,4),[8,10)}", "{[1,4),[8,10)}"}, merged, merged, tail, tail}))
		})
	})
}

func TestReferenceBuiltinWindowAuthority(t *testing.T) {
	const role = "wf_builtin_reader"
	fixture.RoleReferenceCleanup(t, []string{role})
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			conn, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, conn, b.Recorder, s) }
			run(fixture.Exec("CREATE ROLE "+role, 0))
			run(fixture.Exec("GRANT USAGE ON SCHEMA public TO "+role, 0))
			run(fixture.Exec("CREATE EXTENSION intagg WITH SCHEMA public", 0))
			for _, tc := range []struct{ head, signature, name, value string }{
				{"SELECT pg_catalog.string_agg(x, ':') OVER () AS v FROM (VALUES ('x'::text)) AS w(x)", "pg_catalog.string_agg(text,text)", "string_agg", "x"},
				{"SELECT (public.int_array_aggregate(x) OVER ())::text AS v FROM (VALUES (7)) AS w(x)", "public.int_array_aggregate(integer)", "int_array_aggregate", "{7}"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					grant := "GRANT EXECUTE ON FUNCTION " + tc.signature + " TO PUBLIC"
					defer func() {
						if _, err := conn.ExecContext(p.Ctx, "RESET SESSION AUTHORIZATION"); err != nil {
							t.Error(err)
						}
						if _, err := conn.ExecContext(p.Ctx, grant); err != nil {
							t.Error(err)
						}
					}()
					run(fixture.Exec("SET SESSION AUTHORIZATION "+role, 0))
					q := tc.head + " WHERE $1::boolean"
					stmt, err := conn.PrepareContext(p.Ctx, q)
					if err != nil {
						t.Fatal(err)
					}
					defer stmt.Close()
					held := fixture.HeldStatement{Executor: conn, Statement: stmt, SQL: q}
					ok := fixture.Select(q, []string{"v"}, []string{"TEXT"}, [][]any{{tc.value}}, true)
					fixture.RunStep(t, p.Ctx, held, b.Recorder, ok)
					run(fixture.Exec("RESET SESSION AUTHORIZATION", 0))
					run(fixture.Exec("REVOKE EXECUTE ON FUNCTION "+tc.signature+" FROM PUBLIC", 0))
					run(fixture.Exec("SET SESSION AUTHORIZATION "+role, 0))
					for _, active := range []bool{true, false} {
						denied := fixture.ImplicitError(q, fixture.Diagnostic{Code: "42501", Message: "permission denied for function " + tc.name}, active)
						denied.SelectRows, denied.ErrorStage = true, "execute"
						run(denied)
						fixture.RunStep(t, p.Ctx, held, b.Recorder, denied)
					}
					run(fixture.Exec("RESET SESSION AUTHORIZATION", 0))
					run(fixture.Exec(grant, 0))
					run(fixture.Exec("SET SESSION AUTHORIZATION "+role, 0))
					fixture.RunStep(t, p.Ctx, held, b.Recorder, ok)
				})
			}
		})
	}
}

func TestReferenceBuiltinWindowAnyValue(t *testing.T) {
	builtinWindowScenario(t, func(t *testing.T, w builtinWindowFixture) {
		// Every eligible member has the same value; no particular winner is required.
		chosen := []any{"chosen"}
		w.matrix(t, []builtinWindowColumn{{"any_value(CASE WHEN (@input) IS NOT NULL THEN 'chosen'::text END) @over", "picked", "TEXT"}}, builtinWindowGoldens{
			wfAll: chosen, wfGroup: chosen, wfFour: chosen,
			wfTwoTwo: chosen, wfTwoTwoNull: chosen, wfTwo: chosen, wfTwoNull: chosen,
			wfNullEight: chosen, wfEight: chosen, wfEmpty: {nil}, wfNull: {nil},
		})
		w.both(t, fixture.Select(`SELECT any_value(CASE WHEN a IS NOT NULL THEN g END) OVER (PARTITION BY g) AS picked
			FROM wf ORDER BY id`, []string{"picked"}, []string{"INT4"},
			[][]any{{int64(1)}, {int64(1)}, {int64(1)}, {int64(1)}, {int64(2)}}))
	})
}

func TestReferenceBuiltinWindowXML(t *testing.T) {
	builtinWindowScenario(t, func(t *testing.T, w builtinWindowFixture) {
		// Identical non-NULL XML witnesses avoid pinning the order of unordered inputs.
		one := []any{"<x/>"}
		two := []any{"<x/><x/>"}
		w.matrix(t, []builtinWindowColumn{{"xmlagg(CASE WHEN (@input) IS NOT NULL THEN '<x/>'::xml END) @over", "document", "XML"}}, builtinWindowGoldens{
			wfAll: {"<x/><x/><x/><x/>"}, wfGroup: {"<x/><x/><x/>"}, wfFour: one,
			wfTwoTwo: two, wfTwoTwoNull: two, wfTwo: one, wfTwoNull: one,
			wfNullEight: one, wfEight: one, wfEmpty: {nil}, wfNull: {nil},
		})
		t.Run("ordered_content", func(t *testing.T) {
			w.run(t, fixture.Exec("CREATE TABLE wf_xml(id INT, x XML)", 0))
			w.run(t, fixture.Exec("INSERT INTO wf_xml VALUES (1,'<a/>'),(2,NULL),(3,'<b/>')", 3))
			w.both(t, fixture.Select(`SELECT xmlagg(x) OVER w AS document, (xmlagg(x) OVER w)::text AS serialized
				FROM wf_xml WINDOW w AS (ORDER BY id ROWS UNBOUNDED PRECEDING) ORDER BY id`,
				[]string{"document", "serialized"}, []string{"XML", "TEXT"},
				[][]any{{"<a/>", "<a/>"}, {"<a/>", "<a/>"}, {"<a/><b/>", "<a/><b/>"}}))
		})
	})
}
