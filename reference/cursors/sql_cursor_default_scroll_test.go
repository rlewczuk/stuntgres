package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceSQLCursorDefaultScroll(t *testing.T) {
	cases := []struct {
		name, query, column string
		scroll              bool
		first               int64
	}{
		{"constant", "SELECT 7 AS i", "i", false, 7},
		{"table", "SELECT 7 AS i FROM pc_rows", "i", true, 7},
		{"table_order", "SELECT i FROM pc_rows ORDER BY i", "i", true, 10},
		{"values_one", "VALUES (7)", "column1", false, 7},
		{"values_many", "VALUES (7),(7)", "column1", true, 7},
		{"from_srf", "SELECT g.i FROM generate_series(7,7) AS g(i)", "i", true, 7},
		{"target_srf", "SELECT generate_series(7,7) AS i", "i", false, 7},
		{"derived_table", "SELECT 7 AS i FROM (SELECT i FROM pc_rows) AS q", "i", true, 7},
		{"derived_constant", "SELECT q.i FROM (SELECT 7 AS i) AS q", "i", false, 7},
		{"derived_values_one", "SELECT q.i FROM (VALUES (7)) AS q(i)", "i", false, 7},
		{"derived_values_many", "SELECT q.i FROM (VALUES (7),(7)) AS q(i)", "i", true, 7},
		{"view_table", "SELECT 7 AS i FROM pc_scroll_view", "i", true, 7},
		{"view_order", "SELECT i FROM pc_scroll_view ORDER BY i", "i", true, 10},
		{"distinct", "SELECT DISTINCT 7 AS i FROM pc_rows", "i", true, 7},
		{"distinct_order", "SELECT DISTINCT i FROM pc_rows ORDER BY i", "i", true, 10},
		{"join", "SELECT 7 AS i FROM pc_rows a JOIN pc_rows b ON a.i=b.i", "i", false, 7},
		{"aggregate", "SELECT sum(i)::integer AS i FROM pc_rows", "i", false, 60},
		{"group_aggregate_order", "SELECT i FROM pc_rows GROUP BY i ORDER BY i", "i", true, 10},
		{"union_all_constants", "SELECT 7 AS i UNION ALL SELECT 7 AS i", "i", false, 7},
		{"union_all_tables", "SELECT 7 AS i FROM pc_rows UNION ALL SELECT 7 AS i FROM pc_rows", "i", true, 7},
		{"union_distinct", "SELECT 7 AS i FROM pc_rows UNION SELECT 7 AS i FROM pc_rows", "i", false, 7},
		{"intersect", "SELECT 7 AS i FROM pc_rows INTERSECT SELECT 7 AS i FROM pc_rows", "i", false, 7},
		{"row_lock_order", "SELECT i FROM pc_rows ORDER BY i FOR UPDATE", "i", false, 10},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sqlCursorMotionScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, step func(fixture.Step)) {
				plCursorRows(t, p, b, c)
				step(fixture.Exec("CREATE VIEW pc_scroll_view AS SELECT i FROM pc_rows", 0))
				step(fixture.Exec("BEGIN", 0))
				declaration := "DECLARE c CURSOR FOR " + tc.query
				first := [][]any{{tc.first}}
				fetch := func(direction string, rows [][]any) {
					step(fixture.Select("FETCH "+direction+" FROM c", []string{tc.column}, []string{"INT4"}, rows))
				}
				// Motion errors fail the portal even after savepoint recovery: redeclare for each probe.
				for _, rewind := range []bool{true, false} {
					step(fixture.Exec(declaration, 0))
					pgcOne(t, p, b, c, "c", declaration, false, tc.scroll)
					step(fixture.Select("SELECT is_scrollable FROM pg_catalog.pg_cursors WHERE name='c'", []string{"is_scrollable"}, []string{"BOOL"}, [][]any{{tc.scroll}}))
					fetch("NEXT", first)
					if tc.scroll {
						if rewind {
							step(fixture.Exec("MOVE ABSOLUTE 0 FROM c", 0))
						}
						fetch("BACKWARD 1", [][]any{})
						fetch("NEXT", first)
					} else {
						query := "FETCH BACKWARD 1 FROM c"
						if rewind {
							query = "MOVE ABSOLUTE 0 FROM c"
						}
						want := sqlCursorDiagnostic("55000", "cursor can only scan forward")
						want.Hint = "Declare it with SCROLL option to enable backward scan."
						step(fixture.Exec("SAVEPOINT cursor_error", 0))
						step(fixture.ErrorDiagnostic(query, want))
						step(fixture.Exec("ROLLBACK TO cursor_error", 0))
						step(fixture.Exec("RELEASE cursor_error", 0))
					}
					step(fixture.Exec("CLOSE c", 0))
					pgcEmpty(t, p, b, c, "c")
				}
				step(fixture.Exec("ROLLBACK", 0))
			})
		})
	}
}

func TestReferenceSQLCursorDefaultScrollRetention(t *testing.T) {
	sqlCursorMotionScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, step func(fixture.Step)) {
		step(fixture.Exec("CREATE TABLE sql_default_scroll_rows(id int4 PRIMARY KEY,name text)", 0))
		step(fixture.Exec("INSERT INTO sql_default_scroll_rows VALUES(1,'one'),(2,'two'),(3,'three'),(4,'four'),(5,'five'),(6,'six'),(7,'seven')", 7))
		step(fixture.Exec("BEGIN", 0))
		declaration := "DECLARE c CURSOR FOR SELECT id FROM sql_default_scroll_rows WHERE id > 1 ORDER BY id"
		step(fixture.Exec(declaration, 0))
		pgcOne(t, p, b, c, "c", declaration, false, true)
		step(fixture.Select("SELECT is_scrollable FROM pg_catalog.pg_cursors WHERE name='c'", []string{"is_scrollable"}, []string{"BOOL"}, [][]any{{true}}))
		step(fixture.Select("FETCH FORWARD 3 FROM c", []string{"id"}, []string{"INT4"}, [][]any{{int64(2)}, {int64(3)}, {int64(4)}}))
		step(fixture.Exec("MOVE ABSOLUTE 0 FROM c", 0))
		step(fixture.Select("FETCH NEXT FROM c", []string{"id"}, []string{"INT4"}, [][]any{{int64(2)}}))
		step(fixture.Select("FETCH FORWARD 1 FROM c", []string{"id"}, []string{"INT4"}, [][]any{{int64(3)}}))
		step(fixture.Select("FETCH BACKWARD 1 FROM c", []string{"id"}, []string{"INT4"}, [][]any{{int64(2)}}))
		step(fixture.Exec("CLOSE c", 0))
		pgcEmpty(t, p, b, c, "c")
		step(fixture.Exec("ROLLBACK", 0))
	})
}
