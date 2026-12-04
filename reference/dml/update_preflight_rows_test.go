package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceUpdateCoreRecursivePreflightRows(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, backend := range p.Backends() {
		t.Run(backend.Name, func(t *testing.T) {
			for _, table := range []string{"empty", "rejected"} {
				fixture.RunStep(t, p.Ctx, backend.DB, backend.Recorder, fixture.Exec("CREATE TABLE "+table+"(a INT,f BOOL,n BIGINT,s TEXT)", 0))
			}
			fixture.RunStep(t, p.Ctx, backend.DB, backend.Recorder, fixture.Exec("INSERT INTO rejected VALUES(1,TRUE,2147483648,'oops')", 1))

			runBoth := func(t *testing.T, step fixture.Step) {
				t.Helper()
				t.Run("direct", func(t *testing.T) {
					fixture.RunStep(t, p.Ctx, backend.DB, backend.Recorder, step)
				})
				t.Run("prepared", func(t *testing.T) {
					fixture.RunStep(t, p.Ctx, backend.DB, backend.Recorder, fixture.Prepared(step))
				})
			}
			for _, table := range []string{"empty", "rejected"} {
				t.Run(table, func(t *testing.T) {
					for _, tc := range []struct {
						name   string
						clause string
					}{
						{"set_integer_cast", "SET a=CAST(n AS INTEGER) WHERE FALSE"},
						{"set_text_cast", "SET f=int4(s) IS NULL WHERE FALSE"},
						{"guarded_predicate", "SET a=2 WHERE FALSE AND CAST(n AS INTEGER)=0"},
					} {
						t.Run(tc.name, func(t *testing.T) {
							runBoth(t, fixture.Exec("UPDATE "+table+" "+tc.clause, 0))
						})
					}
				})
			}
			t.Run("reached_predicate", func(t *testing.T) {
				const q = "UPDATE rejected SET a=2 WHERE f AND CAST(n AS INTEGER)=0"
				step := fixture.ErrorDiagnostic(q, fixture.ControlsReferenceDiagnostic("22003", "integer out of range"))
				step.ErrorStage = "execute"
				runBoth(t, step)
			})
			fixture.RunStep(t, p.Ctx, backend.DB, backend.Recorder, fixture.Select("SELECT a,f,n,s FROM rejected", []string{"a", "f", "n", "s"}, []string{"INT4", "BOOL", "INT8", "TEXT"}, [][]any{{int64(1), true, int64(2147483648), "oops"}}))
		})
	}
}
