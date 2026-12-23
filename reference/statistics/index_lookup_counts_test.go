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
			statement               string // UPDATE or DELETE; SELECT if empty.
			language                string // of the function that runs the statement, if any.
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
			{table: "look_between", where: "n > 1 AND n < 3", rows: true, scans: 1, entries: 2, fetches: 2},
			{table: "look_contradiction", where: "n > 2 AND n < length(left(current_setting('port'), 2))", rows: true, scans: 1},
			{table: "look_from", where: "n >= 2", rows: true, transaction: true, scans: 1, entries: 3, fetches: 3},
			{table: "look_is_null", where: "n IS NULL", rows: true, scans: 1, entries: 1, fetches: 1},
			{table: "look_is_not_null", where: "n IS NOT NULL AND payload = 'a'", rows: true, scans: 1, entries: 4, fetches: 4},
			{table: "look_null_end", where: "n < nullif(length(current_setting('port')), length(current_setting('port')))", rows: true},
			{table: "look_null_array", where: "n = ANY (string_to_array(nullif(current_setting('port'), current_setting('port')), ',')::integer[])", rows: true},
			{table: "look_empty_array", where: "n = ANY (string_to_array(left(current_setting('port'), 0), ',')::integer[])", rows: true},
			{table: "look_range", where: "n = 3000000000", rows: true, scans: 1},
			{table: "look_update", statement: "UPDATE", where: "n = 2", rows: true, scans: 1, entries: 2, fetches: 2},
			{table: "look_update_hit", statement: "UPDATE", where: "n = 2", rows: true, transaction: true, scans: 1, entries: 2, fetches: 2},
			{table: "look_update_residual", statement: "UPDATE", where: "n = 2 AND payload = 'a'", rows: true, transaction: true, scans: 1, entries: 2, fetches: 2},
			{table: "look_update_from", statement: "UPDATE", where: "n >= 2", rows: true, transaction: true, scans: 1, entries: 3, fetches: 3},
			{table: "look_update_miss", statement: "UPDATE", where: "n = 7", rows: true, transaction: true, scans: 1},
			{table: "look_update_empty", statement: "UPDATE", where: "n = 2", transaction: true, scans: 1},
			{table: "look_delete", statement: "DELETE", where: "n = 2", rows: true, scans: 1, entries: 2, fetches: 2},
			{table: "look_delete_hit", statement: "DELETE", where: "n = 2", rows: true, transaction: true, scans: 1, entries: 2, fetches: 2},
			{table: "look_delete_residual", statement: "DELETE", where: "n = 2 AND payload = 'a'", rows: true, transaction: true, scans: 1, entries: 2, fetches: 2},
			{table: "look_delete_from", statement: "DELETE", where: "n >= 2", rows: true, scans: 1, entries: 3, fetches: 3},
			{table: "look_delete_miss", statement: "DELETE", where: "n = 7", rows: true, transaction: true, scans: 1},
			{table: "look_delete_empty", statement: "DELETE", where: "n = 2", transaction: true, scans: 1},
			{table: "look_sql", statement: "UPDATE", language: "sql", where: "n = 2", rows: true, transaction: true, scans: 1, entries: 2, fetches: 2},
			{table: "look_plpgsql", statement: "DELETE", language: "plpgsql", where: "n = 2", rows: true, transaction: true, scans: 1, entries: 2, fetches: 2},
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
				switch tc.statement {
				case "UPDATE":
					query = "UPDATE " + tc.table + " SET payload = 'y' WHERE " + tc.where
				case "DELETE":
					query = "DELETE FROM " + tc.table + " WHERE " + tc.where
				}
				if tc.language != "" {
					body := query
					if tc.language == "plpgsql" {
						body = "BEGIN " + query + "; END"
					}
					fixture.StatisticsExec(t, p, b, c, "CREATE FUNCTION "+tc.table+"_run() RETURNS void LANGUAGE "+tc.language+" AS $$"+body+"$$", 0)
				}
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
				if tc.language != "" {
					query = "SELECT " + tc.table + "_run()"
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
					var sequential int64
					if err := reader.QueryRowContext(p.Ctx, "SELECT seq_scan FROM pg_stat_xact_all_tables WHERE relname = $1", tc.table).Scan(&sequential); err != nil || sequential != 0 {
						t.Fatal("sequential scans of the table", sequential, err)
					}
					fixture.StatisticsExec(t, p, b, reader, "COMMIT", 0)
				}
				retire()
				indexStatAwait(t, p, b, index, tc.scans, tc.entries, tc.fetches)
			})
		}
	})
}
