package reference_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"stuntgres/reference/fixture"
)

const windowAggregateFilterPureMessage = "FILTER is not implemented for non-aggregate window functions"

func windowAggregateFilterScenario(t *testing.T, body func(*testing.T, *fixture.Pair, fixture.Backend)) {
	t.Helper()
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			queryWindowRun(t, p, b, fixture.Exec("CREATE TABLE wf(a integer,b text,g integer)", 0))
			queryWindowRun(t, p, b, fixture.Exec("INSERT INTO wf VALUES (1,'x',1),(2,NULL,1),(3,'z',2)", 3))
			body(t, p, b)
		})
	}
}

func holdWindowAggregateFilter(t *testing.T, p *fixture.Pair, b fixture.Backend, q string) fixture.HeldStatement {
	t.Helper()
	stmt, err := b.DB.PrepareContext(p.Ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := stmt.Close(); err != nil {
			t.Error(err)
		}
	})
	return fixture.HeldStatement{Executor: b.DB, Statement: stmt, SQL: q}
}

func windowAggregateFilterColumn(q, alias string, values ...any) fixture.Step {
	rows := make([][]any, len(values))
	for i, value := range values {
		rows[i] = []any{value}
	}
	return fixture.Select(q, []string{alias}, []string{"INT8"}, rows)
}

func TestReferenceWindowAggregateFilter(t *testing.T) {
	windowAggregateFilterScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		queryWindowRoutes(t, p, b, fixture.Select(`SELECT a AS a,sum(a) FILTER (WHERE b IS NOT NULL) OVER w AS s,
			count(*) FILTER (WHERE g=1) OVER () AS n,count(*) OVER () AS all_n
			FROM wf WINDOW w AS (ORDER BY a) ORDER BY a`,
			[]string{"a", "s", "n", "all_n"}, []string{"INT4", "INT8", "INT8", "INT8"},
			[][]any{{int64(1), int64(1), int64(2), int64(3)}, {int64(2), int64(1), int64(2), int64(3)}, {int64(3), int64(4), int64(2), int64(3)}}))
		queryWindowRoutes(t, p, b, fixture.Select(`SELECT count(*) FILTER (WHERE b='x') OVER () AS text_n,
			count(b) FILTER (WHERE g=1) OVER () AS nonnull_n,count(*) FILTER (WHERE NULL::boolean) OVER () AS null_n,
			sum(a) FILTER (WHERE false) OVER () AS s FROM wf ORDER BY a`,
			[]string{"text_n", "nonnull_n", "null_n", "s"}, []string{"INT8", "INT8", "INT8", "INT8"},
			[][]any{{int64(1), int64(1), int64(0), nil}, {int64(1), int64(1), int64(0), nil}, {int64(1), int64(1), int64(0), nil}}))
		// The rejected row is malformed JSON: neither constructor may format it.
		queryWindowRoutes(t, p, b, fixture.Select(`SELECT
			json_arrayagg(v FORMAT JSON RETURNING jsonb) FILTER (WHERE included) OVER () AS a,
			json_objectagg(k:v FORMAT JSON RETURNING jsonb) FILTER (WHERE included) OVER () AS o
			FROM (VALUES (1,'first','[1]',true),(2,'rejected','bad',false)) AS inputs(id,k,v,included) ORDER BY id`,
			[]string{"a", "o"}, []string{"JSONB", "JSONB"}, [][]any{{"[[1]]", `{"first": [1]}`}, {"[[1]]", `{"first": [1]}`}}))

		for _, tc := range []struct {
			expr string
			want []any
		}{
			{"sum(12/(a-2)) FILTER (WHERE b IS NOT NULL) OVER (ORDER BY a)", []any{int64(-12), int64(-12), int64(0)}},
			{"sum(a) FILTER (WHERE b IS NOT NULL) OVER (ORDER BY a ROWS BETWEEN 1 PRECEDING AND CURRENT ROW EXCLUDE CURRENT ROW)", []any{nil, int64(1), nil}},
			{"sum(a) FILTER (WHERE 1/(a-a)>0) OVER (ORDER BY a ROWS CURRENT ROW EXCLUDE CURRENT ROW)", []any{nil, nil, nil}},
			{"sum(a) FILTER (WHERE b IS NOT NULL) OVER (ORDER BY g GROUPS BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING EXCLUDE TIES)", []any{int64(4), int64(3), int64(4)}},
			{"sum(a) FILTER (WHERE CASE WHEN a=3 THEN 1/(a-a)>0 ELSE b IS NOT NULL END) OVER (ORDER BY a ROWS BETWEEN 1 PRECEDING AND 1 PRECEDING)", []any{nil, int64(1), nil}},
		} {
			queryWindowRoutes(t, p, b, windowAggregateFilterColumn("SELECT "+tc.expr+" AS s FROM wf ORDER BY a", "s", tc.want...))
		}
		for _, prepared := range []bool{false, true} {
			const q = "SELECT sum(12/(a-2)) FILTER (WHERE true) OVER (ORDER BY a) AS s FROM wf ORDER BY a"
			queryWindowExcludeRuntime(t, p, b, b.DB, q, prepared, "22012", "division by zero")
		}

		const parameterQuery = "SELECT count(*) FILTER (WHERE g=$1) OVER () AS n FROM wf ORDER BY a"
		held := holdWindowAggregateFilter(t, p, b, parameterQuery)
		for _, tc := range []struct {
			arg  any
			want int64
		}{{int64(1), 2}, {int64(2), 1}, {nil, 0}, {int64(1), 2}} {
			s := windowAggregateFilterColumn(parameterQuery, "n", tc.want, tc.want, tc.want)
			s.Args = []any{tc.arg}
			queryWindowRun(t, p, b, s)
			fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
		}

		queryWindowRoutes(t, p, b, fixture.Select("SELECT g AS g,sum(sum(a)::integer) FILTER (WHERE g=1) OVER (ORDER BY g) AS s FROM wf GROUP BY g ORDER BY g",
			[]string{"g", "s"}, []string{"INT4", "INT8"}, [][]any{{int64(1), int64(3)}, {int64(2), int64(3)}}))
		queryWindowRoutes(t, p, b, fixture.Select("SELECT g AS g,(SELECT count(*) FILTER (WHERE wf.g=2) OVER ()) AS n FROM wf GROUP BY g ORDER BY g",
			[]string{"g", "n"}, []string{"INT4", "INT8"}, [][]any{{int64(1), int64(0)}, {int64(2), int64(1)}}))
		queryWindowRoutes(t, p, b, windowAggregateFilterColumn("SELECT count(*) FILTER (WHERE (SELECT count(*))>0) OVER () AS n FROM wf ORDER BY a",
			"n", int64(3), int64(3), int64(3)))
	})
}

func TestReferenceWindowAggregateFilterDiagnostics(t *testing.T) {
	windowAggregateFilterScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		for _, tc := range []struct{ name, q, code, message, marker string }{
			{"row-number", "SELECT row_number() FILTER(WHERE true) OVER() FROM wf", "0A000", windowAggregateFilterPureMessage, "row_number"},
			{"rank", "SELECT rank() FILTER(WHERE true) OVER() FROM wf", "0A000", windowAggregateFilterPureMessage, "rank"},
			{"lag", "SELECT lag(a) FILTER(WHERE true) OVER() FROM wf", "0A000", windowAggregateFilterPureMessage, "lag"},
			{"inner-window", "SELECT count(*) FILTER(WHERE row_number() OVER()>0) OVER() FROM wf", "42P20", "window functions are not allowed in FILTER", "row_number"},
			{"inner-aggregate", "SELECT count(*) FILTER(WHERE sum(a)>0) OVER() FROM wf", "42803", "aggregate functions are not allowed in FILTER", "sum"},
			{"outer-owned-aggregate", "SELECT count(*) FILTER (WHERE (SELECT sum(a))>0) OVER () FROM wf", "42803", "aggregate functions are not allowed in FILTER", "sum"},
			{"predicate-type", "SELECT count(*) FILTER(WHERE 1) OVER() FROM wf", "42804", "argument of FILTER must be type boolean, not type integer", "1"},
			{"missing-window", "SELECT count(*) FILTER(WHERE true) OVER missing FROM wf", "42704", `window "missing" does not exist`, "missing"},
			{"ungrouped-predicate", "SELECT g,sum(sum(a)::integer) FILTER (WHERE b IS NOT NULL) OVER (ORDER BY g) FROM wf GROUP BY g", "42803", `column "wf.b" must appear in the GROUP BY clause or be used in an aggregate function`, "b IS"},
			{"distinct", "SELECT count(DISTINCT a) FILTER(WHERE true) OVER() FROM wf", "0A000", "DISTINCT is not implemented for window functions", "count"},
			{"local-order", "SELECT array_agg(a ORDER BY a) FILTER(WHERE true) OVER() FROM wf", "0A000", "aggregate ORDER BY is not implemented for window functions", "array_agg"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				pos := strings.LastIndex(tc.q, tc.marker) + 1
				for _, prefix := range []string{"", "/*é*/ "} {
					s := fixture.ImplicitError(prefix+tc.q, fixture.Diagnostic{
						Code: tc.code, Message: tc.message, Position: fixture.Position(pos + utf8.RuneCountInString(prefix)),
					})
					s.SelectRows = true
					queryWindowRoutes(t, p, b, s)
				}
			})
		}
	})
}

func TestReferenceWindowAggregateFilterVolatile(t *testing.T) {
	windowAggregateFilterScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		queryWindowRun(t, p, b, fixture.Exec("CREATE TABLE wf_v(id integer)", 0))
		queryWindowRun(t, p, b, fixture.Exec("INSERT INTO wf_v VALUES (1),(2),(3),(4)", 4))
		queryWindowRun(t, p, b, fixture.Exec("CREATE SEQUENCE wf_filter_seq START 1", 0))
		for _, tc := range []struct {
			step fixture.Step
			next int64
		}{
			{fixture.Select(`SELECT id AS id,count(*) FILTER (WHERE nextval('wf_filter_seq')%3=1)
				OVER (ORDER BY id ROWS 1 PRECEDING) AS n FROM wf_v ORDER BY id`,
				[]string{"id", "n"}, []string{"INT4", "INT8"}, queryWindowValues(1, 1, 1, 0)), 7},
			{windowAggregateFilterColumn(`SELECT count(*) FILTER (WHERE nextval('wf_filter_seq')%2=1)
				OVER (ORDER BY a ROWS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE CURRENT ROW) AS n FROM wf ORDER BY a`,
				"n", int64(1), int64(1), int64(0)), 5},
		} {
			for _, prepared := range []bool{false, true} {
				queryWindowRun(t, p, b, fixture.Exec("ALTER SEQUENCE wf_filter_seq RESTART WITH 1", 0))
				tc.step.Prepared = prepared
				queryWindowRun(t, p, b, tc.step)
				queryWindowRun(t, p, b, windowAggregateFilterColumn("SELECT nextval('wf_filter_seq') AS n", "n", tc.next))
			}
		}
	})
}

func TestReferenceWindowAggregateFilterIdentity(t *testing.T) {
	windowAggregateFilterScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		const distinct = "SELECT DISTINCT count(*) FILTER (WHERE g=1) OVER() AS n FROM wf ORDER BY count(*) FILTER (WHERE g="
		queryWindowRoutes(t, p, b, windowAggregateFilterColumn(distinct+"1) OVER()", "n", int64(2)))
		q := distinct + "2) OVER()"
		s := fixture.ImplicitError(q, fixture.Diagnostic{
			Code: "42P10", Message: "for SELECT DISTINCT, ORDER BY expressions must appear in select list", Position: fixture.Position(strings.LastIndex(q, "count") + 1),
		})
		s.SelectRows = true
		queryWindowRoutes(t, p, b, s)
		queryWindowRoutes(t, p, b, fixture.Select(`SELECT a AS a,count(*) FILTER (WHERE g=1) OVER () AS n,
			count(*) FILTER (WHERE g=2) OVER () AS m FROM wf ORDER BY a`,
			[]string{"a", "n", "m"}, []string{"INT4", "INT8", "INT8"},
			[][]any{{int64(1), int64(2), int64(1)}, {int64(2), int64(2), int64(1)}, {int64(3), int64(2), int64(1)}}))

		// PostgreSQL qualifies Output expressions when there is more than one range table entry.
		const explain = `EXPLAIN (VERBOSE, COSTS OFF) SELECT count(*) FILTER (WHERE wf.g=1) OVER () AS n,
			count(*) OVER () AS all_n,row_number() OVER () AS rn FROM wf CROSS JOIN wf AS extra`
		const frame = " OVER (RANGE BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW)"
		want := []string{"pg_catalog.count(*) FILTER (WHERE wf.g = 1)" + frame, "pg_catalog.count(*)" + frame, "pg_catalog.row_number()" + frame}
		if b.PG {
			// PostgreSQL 18.6 prints the shared window's generated name rather than its frame here.
			want = []string{" count(*) FILTER (WHERE (wf.g = 1)) OVER w1", " count(*) OVER w1", " row_number() OVER w1"}
		}
		for _, prepared := range []bool{false, true} {
			text := strings.Join(explainQuery(t, p, b, explain, prepared), "\n")
			for _, part := range want {
				if !strings.Contains(text, part) {
					t.Errorf("prepared=%t: EXPLAIN missing %q:\n%s", prepared, part, text)
				}
			}
			if strings.Contains(text, "count()") || strings.Contains(text, "row_number(*)") {
				t.Errorf("prepared=%t: EXPLAIN misrenders window arguments:\n%s", prepared, text)
			}
		}
	})
}
