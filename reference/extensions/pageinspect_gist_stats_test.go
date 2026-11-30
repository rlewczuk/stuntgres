package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferencePageinspectGISTFunctionStats(t *testing.T) {
	gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		run := func(s fixture.Step) {
			t.Helper()
			fixture.RunStep(t, p.Ctx, c, b.Recorder, s)
		}
		stats := func(want ...[]any) {
			t.Helper()
			run(fixture.Select(`SELECT schemaname, funcname, calls
FROM pg_catalog.pg_stat_xact_user_functions WHERE schemaname = 'gist_part' ORDER BY funcname`,
				[]string{"schemaname", "funcname", "calls"}, []string{"NAME", "NAME", "INT8"}, want))
		}
		opaque := func(page []byte) {
			t.Helper()
			run(fixture.Select("SELECT gist_part.gist_page_opaque_info($1::bytea)",
				[]string{"gist_page_opaque_info"}, []string{"RECORD"}, [][]any{{nil}}, page))
		}
		count := func(query string, want int64, args ...any) {
			t.Helper()
			run(fixture.Select(query, []string{"count"}, []string{"INT8"}, [][]any{{want}}, args...))
		}

		const raw = "SELECT count(*) FROM gist_part.gist_page_items_bytea($1::bytea)"
		const typed = "SELECT count(*) FROM gist_part.gist_page_items($1::bytea, $2::regclass)"
		newPage := make([]byte, 8192)
		run(fixture.Exec("BEGIN", 0))
		run(fixture.Exec("SET LOCAL track_functions = 'pl'", 0))
		count(typed, 0, newPage, "gist_idx")
		stats()

		run(fixture.Exec("SET LOCAL track_functions = 'all'", 0))
		opaque(nil)
		count(raw, 0, nil)
		count(typed, 0, nil, "gist_idx")
		count(typed, 0, newPage, nil)
		stats()

		opaque(newPage)
		count(raw, 0, newPage)
		count(typed, 0, newPage, "gist_idx")
		typedOnce := []any{"gist_part", "gist_page_items", int64(1)}
		rawOnce := []any{"gist_part", "gist_page_items_bytea", int64(1)}
		opaqueOnce := []any{"gist_part", "gist_page_opaque_info", int64(1)}
		stats(typedOnce, rawOnce, opaqueOnce)

		run(fixture.Exec("SAVEPOINT gist_stats_error", 0))
		run(gistError(1, make([]byte, 3), "22023", "invalid page size", "Expected 8192 bytes, got 3."))
		run(fixture.Exec("ROLLBACK TO gist_stats_error", 0))
		run(fixture.Exec("RELEASE gist_stats_error", 0))
		stats(typedOnce, rawOnce, opaqueOnce)

		// Each materialized call completes once, despite emitting two tuples.
		twoItems := gistImage(1, gistPointTuple(), gistPointTuple())
		count(raw, 2, twoItems)
		count(typed, 2, twoItems, "gist_idx")
		stats([]any{"gist_part", "gist_page_items", int64(2)},
			[]any{"gist_part", "gist_page_items_bytea", int64(2)}, opaqueOnce)
		run(fixture.Exec("ROLLBACK", 0))
	})
}
