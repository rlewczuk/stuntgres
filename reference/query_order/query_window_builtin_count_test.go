package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceBuiltinWindowCount(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			queryWindowRun(t, p, b, fixture.Exec("CREATE TABLE wf(id int, g int, k int, a int)", 0))
			queryWindowRun(t, p, b, fixture.Exec("INSERT INTO wf VALUES (1,1,1,2),(2,1,1,2),(3,1,2,NULL),(4,1,3,8),(5,2,1,4)", 5))
			t.Run("frames", func(t *testing.T) { queryWindowBuiltinCountFrames(t, p, b) })
			t.Run("parameters", func(t *testing.T) { queryWindowBuiltinCountParameters(t, p, b) })
			t.Run("diagnostics", func(t *testing.T) { queryWindowBuiltinCountDiagnostics(t, p, b) })
			t.Run("stored_view", func(t *testing.T) { queryWindowBuiltinCountView(t, p, b) })
		})
	}
}

func queryWindowBuiltinCountFrames(t *testing.T, p *fixture.Pair, b fixture.Backend) {
	t.Helper()
	const q = `SELECT id, count(a) OVER () AS whole, count(a) OVER (PARTITION BY g) AS part,
		count(a) OVER w AS peers,
		count(a) OVER (PARTITION BY g ORDER BY id ROWS 1 PRECEDING) AS sliding,
		count(a) OVER (PARTITION BY g ORDER BY id ROWS 1 PRECEDING EXCLUDE CURRENT ROW) AS excluded,
		count(a) OVER prev AS previous, count(*) OVER prev AS previous_rows,
		count(a) OVER (w RANGE BETWEEN 1 PRECEDING AND CURRENT ROW) AS by_range,
		count(a) OVER (w GROUPS BETWEEN 1 PRECEDING AND CURRENT ROW) AS by_groups
		FROM wf WINDOW w AS (PARTITION BY g ORDER BY k),
		prev AS (PARTITION BY g ORDER BY id ROWS BETWEEN 1 PRECEDING AND 1 PRECEDING)
		ORDER BY id`
	// At id 4 the previous frame holds one NULL, unlike the empty frames at ids 1 and 5.
	queryWindowRoutes(t, p, b, fixture.Select(q,
		[]string{"id", "whole", "part", "peers", "sliding", "excluded", "previous", "previous_rows", "by_range", "by_groups"},
		[]string{"INT4", "INT8", "INT8", "INT8", "INT8", "INT8", "INT8", "INT8", "INT8", "INT8"}, [][]any{
			{int64(1), int64(4), int64(3), int64(2), int64(1), int64(0), int64(0), int64(0), int64(2), int64(2)},
			{int64(2), int64(4), int64(3), int64(2), int64(2), int64(1), int64(1), int64(1), int64(2), int64(2)},
			{int64(3), int64(4), int64(3), int64(2), int64(1), int64(1), int64(1), int64(1), int64(2), int64(2)},
			{int64(4), int64(4), int64(3), int64(3), int64(1), int64(0), int64(0), int64(1), int64(1), int64(1)},
			{int64(5), int64(4), int64(1), int64(1), int64(1), int64(0), int64(0), int64(0), int64(1), int64(1)},
		}))

	// With a gap in k, RANGE skips the previous peer group but GROUPS includes it.
	// Counting both the nullable payload and k distinguishes a skipped group from a NULL member.
	const gap = `SELECT id, count(a) OVER r AS range_a, count(k) OVER r AS range_k,
		count(a) OVER gr AS groups_a, count(k) OVER gr AS groups_k
		FROM (SELECT id, g, a, CASE WHEN id = 4 THEN 4 ELSE k END AS k FROM wf) AS gap
		WINDOW r AS (PARTITION BY g ORDER BY k RANGE BETWEEN 1 PRECEDING AND CURRENT ROW),
		gr AS (PARTITION BY g ORDER BY k GROUPS BETWEEN 1 PRECEDING AND CURRENT ROW)
		ORDER BY id`
	queryWindowRoutes(t, p, b, fixture.Select(gap,
		[]string{"id", "range_a", "range_k", "groups_a", "groups_k"}, []string{"INT4", "INT8", "INT8", "INT8", "INT8"}, [][]any{
			{int64(1), int64(2), int64(2), int64(2), int64(2)},
			{int64(2), int64(2), int64(2), int64(2), int64(2)},
			{int64(3), int64(2), int64(3), int64(2), int64(3)},
			{int64(4), int64(1), int64(1), int64(1), int64(2)},
			{int64(5), int64(1), int64(1), int64(1), int64(1)},
		}))
}

func queryWindowBuiltinCountParameters(t *testing.T, p *fixture.Pair, b fixture.Backend) {
	t.Helper()
	const q = `SELECT id, count(CASE WHEN id >= $1::int4 THEN a END) OVER
		(PARTITION BY g ORDER BY id ROWS 1 PRECEDING) AS n FROM wf ORDER BY id`
	stmt, err := b.DB.PrepareContext(p.Ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close()
	held := fixture.HeldStatement{Executor: b.DB, Statement: stmt, SQL: q}
	for _, tc := range []struct {
		arg  any
		want []int64
	}{
		{1, []int64{1, 2, 1, 1, 1}},
		{4, []int64{0, 0, 0, 1, 1}},
		{nil, []int64{0, 0, 0, 0, 0}},
		{1, []int64{1, 2, 1, 1, 1}},
	} {
		s := fixture.Select(q, []string{"id", "n"}, []string{"INT4", "INT8"}, queryWindowValues(tc.want...), tc.arg)
		fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
	}
}

func queryWindowBuiltinCountDiagnostics(t *testing.T, p *fixture.Pair, b fixture.Backend) {
	t.Helper()
	for _, tc := range []struct{ q, code, message, marker, hint string }{
		{"SELECT count(a) OVER missing FROM wf", "42704", `window "missing" does not exist`, "missing", ""},
		{"SELECT count(a) OVER (missing) FROM wf", "42704", `window "missing" does not exist`, "(missing)", ""},
		{"SELECT count(1) OVER missing, no_such_column", "42704", `window "missing" does not exist`, "missing", ""},
		{"SELECT count(1) OVER (missing), no_such_column", "42703", `column "no_such_column" does not exist`, "no_such_column", ""},
		{"SELECT count(1,2) FROM wf", "42883", "function count(integer, integer) does not exist", "count", queryWindowReviewHint},
		{"SELECT count(1,2) OVER () FROM wf", "42883", "function count(integer, integer) does not exist", "count", queryWindowReviewHint},
		{"SELECT id FROM wf WHERE count(a) OVER () > 0", "42P20", "window functions are not allowed in WHERE", "count", ""},
		{"SELECT count(DISTINCT a) OVER() FROM wf", "0A000", "DISTINCT is not implemented for window functions", "count", ""},
		{"SELECT array_agg(a ORDER BY a) OVER() FROM wf", "0A000", "aggregate ORDER BY is not implemented for window functions", "array_agg", ""},
		{"SELECT percentile_cont(.5) WITHIN GROUP(ORDER BY a) OVER() FROM wf", "0A000", "OVER is not supported for ordered-set aggregate percentile_cont", "percentile_cont", ""},
	} {
		t.Run(tc.q, func(t *testing.T) {
			queryWindowRangeAnalysis(t, p, b, tc.q, tc.code, tc.message, tc.marker, tc.hint)
		})
	}
}

func queryWindowBuiltinCountView(t *testing.T, p *fixture.Pair, b fixture.Backend) {
	t.Helper()
	queryWindowRun(t, p, b, fixture.Exec(`CREATE VIEW wf_windowed AS
		SELECT id, count(a) OVER w AS n, min(a) OVER w AS lo, max(a) OVER w AS hi
		FROM wf WINDOW w AS (PARTITION BY g ORDER BY id ROWS UNBOUNDED PRECEDING)`, 0))
	queryWindowRun(t, p, b, fixture.Exec("ALTER TABLE wf RENAME COLUMN a TO payload", 0))

	const q = "SELECT id,n,lo,hi FROM wf_windowed WHERE id >= $1::int4 ORDER BY id"
	columns := []string{"id", "n", "lo", "hi"}
	types := []string{"INT4", "INT8", "INT4", "INT4"}
	want := [][]any{
		{int64(1), int64(1), int64(2), int64(2)},
		{int64(2), int64(2), int64(2), int64(2)},
		{int64(3), int64(2), int64(2), int64(2)},
		{int64(4), int64(3), int64(2), int64(8)},
		{int64(5), int64(1), int64(4), int64(4)},
	}
	queryWindowRun(t, p, b, fixture.Select(q, columns, types, want, 1))
	stmt, err := b.DB.PrepareContext(p.Ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close()
	held := fixture.HeldStatement{Executor: b.DB, Statement: stmt, SQL: q}
	// The outer parameter filters whole view rows, not the underlying window's frames.
	fixture.RunStep(t, p.Ctx, held, b.Recorder, fixture.Select(q, columns, types, want[3:], 4))
	fixture.RunStep(t, p.Ctx, held, b.Recorder, fixture.Select(q, columns, types, want, 1))
}
