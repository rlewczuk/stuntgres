package reference_test

import (
	"database/sql"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

// ts_stat, ts_rewrite and crosstab refuse a utility command as such, before the
// read-only and transaction block checks that xpath_table reaches, and before
// they look up its names. The source of CREATE TABLE AS is analyzed first.
func TestReferenceNestedSQLUtilityRefusal(t *testing.T) {
	xml2Case(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		xtExec(t, p, b, c, "CREATE EXTENSION tablefunc", "CREATE TABLE nu_t(v integer)")
		cursor := func(tag string) string { return "42P11 cannot open " + tag + " query as cursor" }
		volatile := func(tag string) string { return "0A000 " + tag + " is not allowed in a non-volatile function" }
		for _, route := range []struct {
			name, query string
			refusal     func(string) string
		}{
			{"ts_stat", "SELECT * FROM ts_stat($u$CMD$u$)", cursor},
			{"ts_rewrite", "SELECT ts_rewrite('a'::tsquery, $u$CMD$u$)", cursor},
			{"crosstab", "SELECT * FROM crosstab($u$CMD$u$) AS x(r text, a text)", volatile},
		} {
			for _, tc := range []struct{ command, want string }{
				{"DROP DATABASE nu_missing", route.refusal("DROP DATABASE")},
				{"CREATE ROLE nu_role", route.refusal("CREATE ROLE")},
				{"VACUUM nu_t", route.refusal("VACUUM")},
				{"TRUNCATE nu_t", route.refusal("TRUNCATE TABLE")},
				{"TRUNCATE nu_missing", route.refusal("TRUNCATE TABLE")},
				{"CREATE TABLE nu_made AS SELECT 1 AS v", route.refusal("CREATE TABLE AS")},
				{"CREATE TABLE nu_made AS SELECT v FROM nu_missing", "42P01 relation \"nu_missing\" does not exist"},
			} {
				for _, begin := range []string{"", "BEGIN", "BEGIN READ ONLY"} {
					if begin != "" {
						xtExec(t, p, b, c, begin)
					}
					_, err := c.ExecContext(p.Ctx, strings.ReplaceAll(route.query, "CMD", tc.command))
					if begin != "" {
						xtExec(t, p, b, c, "ROLLBACK")
					}
					if err == nil {
						t.Errorf("%s %q %s: accepted", route.name, begin, tc.command)
						continue
					}
					if d := fixture.ExtractDiagnostic(t, err); d.Code+" "+d.Message != tc.want {
						t.Errorf("%s %q %s: got %q want %q", route.name, begin, tc.command, d.Code+" "+d.Message, tc.want)
					}
				}
			}
		}
	})
}
