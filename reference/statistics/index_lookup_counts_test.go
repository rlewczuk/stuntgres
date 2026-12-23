package reference_test

import (
	"database/sql"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

// Each lookup has its own index: the counters are exact, whenever they arrive.
func TestReferenceIndexLookupCounts(t *testing.T) {
	fixture.StatisticsScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		for _, tc := range []struct {
			table, where            string
			rows, transaction       bool
			cursor                  bool
			scans, entries, fetches int64
		}{
			{table: "look_hit", where: "n = 2", rows: true, scans: 1, entries: 2, fetches: 2},
			{table: "look_residual", where: "n = 2 AND payload = 'a'", rows: true, scans: 1, entries: 2, fetches: 2},
			{table: "look_miss", where: "n = 7", rows: true, scans: 1},
			{table: "look_empty", where: "n = 2", scans: 1},
			{table: "look_transaction", where: "n = 2", rows: true, transaction: true, scans: 1, entries: 2, fetches: 2},
			{table: "look_cursor", where: "n = 2", rows: true, transaction: true, cursor: true, scans: 1, entries: 2, fetches: 2},
			// The planner must not see the NULL: PostgreSQL would drop the scan.
			{table: "look_null", where: "n = nullif(length(current_setting('port')), length(current_setting('port')))", rows: true},
			{table: "look_range", where: "n = 3000000000", rows: true, scans: 1},
		} {
			t.Run(tc.table, func(t *testing.T) {
				index := tc.table + "_n"
				fixture.StatisticsExec(t, p, b, c, "CREATE TABLE "+tc.table+"(n integer, payload text)", 0)
				fixture.StatisticsExec(t, p, b, c, "ALTER TABLE "+tc.table+" SET (autovacuum_enabled = false)", 0)
				if tc.rows {
					fixture.StatisticsExec(t, p, b, c, "INSERT INTO "+tc.table+" VALUES (2, 'a'), (1, 'x'), (2, 'b'), (NULL, NULL), (3, 'z')", 5)
				}
				fixture.StatisticsExec(t, p, b, c, "CREATE INDEX "+index+" ON "+tc.table+" (n)", 0)
				reader, retire := fixture.StatisticsReportingConn(t, p, b)
				indexStatPrefer(t, p, b, reader)
				query := "SELECT payload FROM " + tc.table + " WHERE " + tc.where
				if tc.transaction {
					fixture.StatisticsExec(t, p, b, reader, "BEGIN", 0)
				}
				if plan := indexStatPlan(t, p, reader, query); !strings.Contains(plan, "Index Scan using "+index+" on ") {
					t.Fatal("no lookup planned", plan)
				}
				if tc.cursor {
					fixture.StatisticsExec(t, p, b, reader, "DECLARE look CURSOR FOR "+query, 0)
					query = "FETCH ALL FROM look"
				}
				rows, err := reader.QueryContext(p.Ctx, query)
				if err != nil {
					t.Fatal(err)
				}
				for rows.Next() {
				}
				if err := rows.Err(); err != nil {
					t.Fatal(err)
				}
				if tc.transaction {
					fixture.StatisticsExec(t, p, b, reader, "COMMIT", 0)
				}
				retire()
				indexStatAwait(t, p, b, index, tc.scans, tc.entries, tc.fetches)
			})
		}
	})
}
