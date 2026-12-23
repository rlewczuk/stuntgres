package reference_test

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

// indexScanActual checks that query reads table through index, planned,
// executed directly and prepared, and that the filter runs on actual rows. Each
// execution has its own transaction, as a statement considers own rows too.
func indexScanActual(t *testing.T, p *fixture.Pair, c *sql.Conn, index, table, actual, query string, args ...any) {
	t.Helper()
	const analyze = "EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF, SUMMARY OFF, BUFFERS OFF) "
	for _, mode := range []string{"plan", "direct", "prepared"} {
		tx, err := c.BeginTx(p.Ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		var lines []string
		switch mode {
		case "plan":
			lines = indexLookupPlan(t, p, tx, "EXPLAIN (COSTS OFF) "+query, args...)
		case "direct":
			lines = indexLookupPlan(t, p, tx, analyze+query, args...)
		case "prepared":
			rows, err := analyzeHeld(t, p, tx, analyze+query).Statement.QueryContext(p.Ctx, args...)
			if err != nil {
				t.Fatal(query, err)
			}
			lines = explainPlanRows(t, rows)
		}
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		line := indexLookupScan(t, lines, index, table)
		if match := indexLookupActual.FindStringSubmatch(line); mode != "plan" && (match == nil || strings.TrimSuffix(match[1], ".00") != actual) {
			t.Fatalf("%s %s: %s, want %s rows", mode, query, line, actual)
		}
	}
}

// indexScanPrefer keeps PostgreSQL from reading a small table otherwise;
// stuntgres chooses the index by itself.
func indexScanPrefer(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	if b.PG {
		indexLookupPrefer(t, p, b, c, true)
	}
}

func TestReferenceIndexScanExplain(t *testing.T) {
	sizes := []int{1000, 50000}
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c := analyzeConn(t, p, b)
			for _, rows := range sizes {
				for _, q := range []struct {
					query string
					count int64
				}{
					{"CREATE TABLE look%[1]d (id integer PRIMARY KEY, v varchar(26), n integer, m integer, a integer, b integer, d integer, note text)", 0},
					{`INSERT INTO look%[1]d SELECT i, 'k' || i, CASE WHEN i > 10 THEN i END, CASE WHEN i <= 5 THEN i END, CASE WHEN i < 100 THEN i / 10 ELSE i END, i %% 10, -i, 'x'
FROM generate_series(1, %[1]d) AS g(i)`, int64(rows)},
					{"CREATE INDEX look%[1]d_v ON look%[1]d (v)", 0},
					{"CREATE INDEX look%[1]d_n ON look%[1]d (n)", 0},
					{"CREATE INDEX look%[1]d_m ON look%[1]d (m NULLS FIRST)", 0},
					{"CREATE INDEX look%[1]d_a ON look%[1]d (a, b)", 0},
					{"CREATE INDEX look%[1]d_d ON look%[1]d (d DESC, id DESC)", 0},
					{"ANALYZE look%[1]d", 0},
				} {
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(fmt.Sprintf(q.query, rows), q.count))
				}
			}
			indexScanPrefer(t, p, b, c)
			for _, tc := range []struct {
				where, index, actual string
				args                 []any
			}{
				{where: "id < 10", index: "pkey", actual: "9"},
				{where: "10 >= id", index: "pkey", actual: "10"},
				{where: "id >= $1 AND id < $2", index: "pkey", actual: "10", args: []any{int64(10), int64(20)}},
				{where: "id BETWEEN 10 AND 20", index: "pkey", actual: "11"},
				{where: "id > 5 AND id < 10 AND note LIKE 'x%'", index: "pkey", actual: "4"},
				{where: "random() >= 0 AND id < 10", index: "pkey", actual: "9"},
				{where: "v IN ('k77', 'k78')", index: "v", actual: "2"},
				{where: "v IN ($1, $2)", index: "v", actual: "2", args: []any{"k77", "k78"}},
				{where: "v = ANY ($1::text[])", index: "v", actual: "2", args: []any{"{k77,k78,k78,NULL,none}"}},
				{where: "id = ANY ('{5,6}')", index: "pkey", actual: "2"},
				{where: "n IS NULL", index: "n", actual: "10"},
				{where: "m IS NOT NULL", index: "m", actual: "5"},
				{where: "a = 3 AND b > 6", index: "a", actual: "3"},
				{where: "a IN (3, 4) AND b IN (1, 2)", index: "a", actual: "4"},
				{where: "(a, b) >= ($1, $2) AND a < $3", index: "a", actual: "2", args: []any{int64(4), int64(8), int64(5)}},
				{where: "(a, b) < (0, 5)", index: "a", actual: "4"},
				{where: "(a, b) <= (0, 5)", index: "a", actual: "5"},
				{where: "d >= -3", index: "d", actual: "3"},
				{where: "(d, id) > (-3, 3)", index: "d", actual: "2"},
			} {
				t.Run(tc.where, func(t *testing.T) {
					for _, rows := range sizes {
						table := fmt.Sprint("look", rows)
						for _, statement := range []string{"SELECT note FROM " + table, "UPDATE " + table + " SET note = 'y'", "DELETE FROM " + table} {
							indexScanActual(t, p, c, table+"_"+tc.index, table, tc.actual, statement+" WHERE "+tc.where, tc.args...)
						}
					}
				})
			}
		})
	}
}

// Queries of Temporal read the rows of their range, whatever the shard holds.
func TestReferenceIndexScanTaskQueues(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c := analyzeConn(t, p, b)
			for _, rows := range []int{1000, 50000} {
				for _, q := range []struct {
					query string
					count int64
				}{
					{"CREATE TABLE transfer_tasks%[1]d (shard_id integer NOT NULL, task_id bigint NOT NULL, data bytea NOT NULL, data_encoding varchar(16) NOT NULL, PRIMARY KEY (shard_id, task_id))", 0},
					{"CREATE TABLE timer_tasks%[1]d (shard_id integer NOT NULL, visibility_timestamp timestamp NOT NULL, task_id bigint NOT NULL, data bytea NOT NULL, data_encoding varchar(16) NOT NULL, PRIMARY KEY (shard_id, visibility_timestamp, task_id))", 0},
					{"CREATE TABLE tasks_v2%[1]d (range_hash bigint NOT NULL, task_queue_id bytea NOT NULL, pass bigint NOT NULL, task_id bigint NOT NULL, data bytea NOT NULL, data_encoding varchar(16) NOT NULL, PRIMARY KEY (range_hash, task_queue_id, pass, task_id))", 0},
					{"INSERT INTO transfer_tasks%[1]d SELECT i %% 2, i, '\\x00', 'Proto3' FROM generate_series(1, %[1]d) AS g(i)", int64(rows)},
					{"INSERT INTO timer_tasks%[1]d SELECT i %% 2, timestamp '2026-01-01' + i / 10 * interval '1 s', i, '\\x00', 'Proto3' FROM generate_series(1, %[1]d) AS g(i)", int64(rows)},
					{"INSERT INTO tasks_v2%[1]d SELECT i %% 2, '\\x71', -(i / 10), i, '\\x00', 'Proto3' FROM generate_series(1, %[1]d) AS g(i)", int64(rows)},
					{"ANALYZE transfer_tasks%[1]d", 0}, {"ANALYZE timer_tasks%[1]d", 0}, {"ANALYZE tasks_v2%[1]d", 0},
				} {
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(fmt.Sprintf(q.query, rows), q.count))
				}
				indexScanPrefer(t, p, b, c)
				for _, tc := range []struct {
					table, query, actual string
					args                 []any
				}{
					{"transfer_tasks", "WHERE shard_id = $1 AND task_id >= $2 AND task_id < $3 ORDER BY task_id LIMIT $4", "10", []any{int64(1), int64(101), int64(121), int64(100)}},
					// Of the tasks 101 to 119 with an odd number, the first four are before the start.
					{"timer_tasks", "WHERE shard_id = $1 AND (visibility_timestamp, task_id) >= ($2, $3) AND visibility_timestamp < $4 ORDER BY visibility_timestamp, task_id LIMIT $5", "6",
						[]any{int64(1), "2026-01-01 00:00:10", int64(109), "2026-01-01 00:00:12", int64(100)}},
					// 15, 17 and 19 have pass -1; 1 to 9 have pass 0.
					{"tasks_v2", "WHERE range_hash = $1 AND task_queue_id = $2 AND (pass, task_id) >= ($3, $4) ORDER BY pass, task_id", "8",
						[]any{int64(1), []byte("q"), int64(-1), int64(15)}},
				} {
					t.Run(fmt.Sprint(tc.table, rows), func(t *testing.T) {
						table := fmt.Sprint(tc.table, rows)
						indexScanActual(t, p, c, table+"_pkey", table, tc.actual, "SELECT task_id, data, data_encoding FROM "+table+" "+tc.query, tc.args...)
					})
				}
			}
		})
	}
}
