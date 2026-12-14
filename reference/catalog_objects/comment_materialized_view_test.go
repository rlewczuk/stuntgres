package reference_test

import (
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceCommentMaterializedView(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, _ := fixture.LockConnections(t, p.Ctx, b.DB)
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
			both := func(s fixture.Step) {
				run(s)
				run(fixture.Prepared(s))
			}
			run(fixture.Exec("CREATE MATERIALIZED VIEW cmv AS SELECT 1 AS a", 1))
			both(fixture.Exec("COMMENT ON MATERIALIZED VIEW cmv IS 'This is a materialized view'", 0))
			both(fixture.Select("SELECT obj_description('cmv'::regclass,'pg_class') AS description", []string{"description"}, []string{"TEXT"}, [][]any{{"This is a materialized view"}}))
			both(fixture.Select("SELECT obj_description('cmv'::regclass) AS description", []string{"description"}, []string{"TEXT"}, [][]any{{"This is a materialized view"}}))
			// Consumers list matviews through pg_matviews and read the pg_class
			// row's description, not through information_schema.tables.
			both(fixture.Select(
				"SELECT m.matviewname AS name,obj_description(c.oid,'pg_class') AS description FROM pg_catalog.pg_matviews m JOIN pg_catalog.pg_class c ON c.relname=m.matviewname JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace AND n.nspname=m.schemaname WHERE m.schemaname='public' AND m.matviewname='cmv'",
				[]string{"name", "description"}, []string{"NAME", "TEXT"}, [][]any{{"cmv", "This is a materialized view"}},
			))
			run(fixture.Exec("CREATE TABLE cmv_table(a INT)", 0))
			run(fixture.Exec("CREATE VIEW cmv_view AS SELECT 1 AS a", 0))
			both(fixture.ImplicitError("COMMENT ON MATERIALIZED VIEW cmv_table IS 'wrong kind'", fixture.Diagnostic{Code: "42809", Message: `"cmv_table" is not a materialized view`}))
			both(fixture.ImplicitError("COMMENT ON MATERIALIZED VIEW cmv_view IS 'wrong kind'", fixture.Diagnostic{Code: "42809", Message: `"cmv_view" is not a materialized view`}))
			both(fixture.ImplicitError("COMMENT ON MATERIALIZED VIEW cmv_missing IS 'missing'", fixture.Diagnostic{Code: "42P01", Message: `relation "cmv_missing" does not exist`}))
			both(fixture.Exec("COMMENT ON MATERIALIZED VIEW cmv IS NULL", 0))
			both(fixture.Select("SELECT obj_description('cmv'::regclass,'pg_class') AS description", []string{"description"}, []string{"TEXT"}, [][]any{{nil}}))
			both(fixture.Exec("COMMENT ON MATERIALIZED VIEW cmv IS 'This is a materialized view'", 0))
			if b.PG {
				return
			}
			dump := fixture.CheckDump(t, p)
			line := `COMMENT ON MATERIALIZED VIEW "public"."cmv" IS E'This is a materialized view';`
			if !strings.Contains(string(dump), line) {
				t.Fatalf("dump omits %q:\n%s", line, dump)
			}
			if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
				t.Fatal(err)
			}
			fixture.CheckRoundtrip(t, p, dump)
			both(fixture.Select("SELECT obj_description('cmv'::regclass,'pg_class') AS description", []string{"description"}, []string{"TEXT"}, [][]any{{"This is a materialized view"}}))
		})
	}
}
