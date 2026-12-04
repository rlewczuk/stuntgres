package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceConditionalOIDAliasCommonType(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, backend := range p.Backends() {
		t.Run(backend.Name, func(t *testing.T) {
			t.Run("lookup", func(t *testing.T) {
				projection := func(name, signature string) string {
					class := "COALESCE(to_regclass(" + name + "), 0)"
					procedure := "COALESCE(to_regprocedure(" + signature + "), 0)"
					return "SELECT pg_typeof(" + class + ")::text AS class_type, " + class + "::int AS class_oid, " +
						"pg_typeof(" + procedure + ")::text AS procedure_type, " + procedure + "::int AS procedure_oid"
				}
				selectLookup := func(query string, row []any, args ...any) fixture.Step {
					return fixture.Select(query,
						[]string{"class_type", "class_oid", "procedure_type", "procedure_oid"},
						[]string{"TEXT", "INT4", "TEXT", "INT4"}, [][]any{row}, args...)
				}
				hitRow := []any{"regclass", int64(1259), "regprocedure", int64(1317)}
				missRow := []any{"regclass", int64(0), "regprocedure", int64(0)}
				fixture.ScalarRunStep(t, p.Ctx, backend.DB, backend.Recorder, selectLookup(projection("'pg_class'", "'length(text)'"), hitRow))
				fixture.ScalarRunStep(t, p.Ctx, backend.DB, backend.Recorder, selectLookup(projection("'absent'", "'absent(text)'"), missRow))

				query := projection("$1", "$2")
				hit := selectLookup(query, hitRow, "pg_class", "length(text)")
				miss := selectLookup(query, missRow, "absent", "absent(text)")
				fixture.ScalarRunStep(t, p.Ctx, backend.DB, backend.Recorder, hit)
				fixture.ScalarRunStep(t, p.Ctx, backend.DB, backend.Recorder, miss)

				held, err := backend.DB.PrepareContext(p.Ctx, query)
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if err := held.Close(); err != nil {
						t.Error(err)
					}
				}()
				executor := fixture.HeldStatement{Executor: backend.DB, Statement: held, SQL: query}
				for _, step := range []fixture.Step{hit, miss, hit} {
					fixture.ScalarRunStep(t, p.Ctx, executor, backend.Recorder, step)
				}
			})

			t.Run("boundaries", func(t *testing.T) {
				for _, tc := range []struct {
					condition string
					value     int64
				}{{"true", 1259}, {"false", 0}} {
					expr := "CASE WHEN " + tc.condition + " THEN to_regclass('pg_class') ELSE 0::smallint END"
					query := "SELECT pg_typeof(" + expr + ")::text AS kind, " + expr + "::int AS value"
					fixture.ScalarRunStep(t, p.Ctx, backend.DB, backend.Recorder,
						fixture.Select(query, []string{"kind", "value"}, []string{"TEXT", "INT4"}, [][]any{{"regclass", tc.value}}))
				}
				fixture.ScalarRunStep(t, p.Ctx, backend.DB, backend.Recorder, fixture.Select(
					"SELECT COALESCE(NULL::regprocedure, 4294967295::bigint)::int AS value",
					[]string{"value"}, []string{"INT4"}, [][]any{{int64(-1)}}))

				for _, tc := range []struct {
					query string
					diag  fixture.Diagnostic
				}{
					{
						"SELECT COALESCE(to_regclass('pg_class'),lower('pg_class'))",
						fixture.Diagnostic{Code: "42804", Message: "COALESCE types regclass and text cannot be matched", Position: "41"},
					},
					{
						"SELECT COALESCE(to_regclass('pg_class'),to_regprocedure('length(text)'))",
						fixture.Diagnostic{Code: "42846", Message: "COALESCE could not convert type regprocedure to regclass", Position: "41"},
					},
				} {
					step := fixture.ImplicitError(tc.query, tc.diag)
					step.SelectRows = true
					step.ErrorStage = "execute"
					fixture.ScalarRunStep(t, p.Ctx, backend.DB, backend.Recorder, step)
					step.ErrorStage = "prepare"
					fixture.ScalarRunStep(t, p.Ctx, backend.DB, backend.Recorder, fixture.Prepared(step))
				}
			})
		})
	}
}
