package reference_test

import (
	"database/sql"
	"fmt"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceTablesampleBuiltinViews(t *testing.T) {
	srScenario(t, false, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		tsSetup(t, p, b, c)
		for _, view := range []struct {
			name, clause, rendered string
			count                  int64
		}{
			{"ts_view_all", "bernoulli(100) REPEATABLE (7)", "%TABLESAMPLE bernoulli (100) REPEATABLE (7)%", 100},
			{"ts_view_zero", "system(0) REPEATABLE (7)", "%TABLESAMPLE system (0) REPEATABLE (7)%", 0},
			{"ts_view_plain", "system(0)", "%TABLESAMPLE system (0)%", 0},
		} {
			t.Run(view.name, func(t *testing.T) {
				srRun(t, p, b, c, fixture.Exec(fmt.Sprintf("CREATE VIEW %s AS SELECT id FROM ts_demo TABLESAMPLE %s", view.name, view.clause), 0))
				srBoth(t, p, b, c, srCount("SELECT count(*) AS n FROM "+view.name, view.count))
				srBoth(t, p, b, c, fixture.Select(
					"SELECT pg_get_viewdef($1::regclass) LIKE $2::text AS rendered",
					[]string{"rendered"}, []string{"BOOL"}, [][]any{{true}}, view.name, view.rendered))
			})
		}
		// A NULL seed is accepted by CREATE VIEW and rejected when the view runs.
		srRun(t, p, b, c, fixture.Exec("CREATE VIEW ts_view_null AS SELECT id FROM ts_demo TABLESAMPLE bernoulli(50) REPEATABLE (NULL)", 0))
		srBoth(t, p, b, c, fixture.Select(
			"SELECT pg_get_viewdef($1::regclass) LIKE $2::text AS rendered",
			[]string{"rendered"}, []string{"BOOL"}, [][]any{{true}}, "ts_view_null", "%REPEATABLE (NULL%"))
		srBoth(t, p, b, c, srError("SELECT id FROM ts_view_null", "2202G", "TABLESAMPLE REPEATABLE parameter cannot be null", 0))
	})
}
