package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceINETDomainOverArrayBoundary(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			for _, tc := range []struct {
				declare, column, array string
			}{
				{"CREATE DOMAIN inet_list AS inet[]", "CREATE TABLE inet_col(v inet_list)", "CREATE TABLE inet_arr(v inet_list[])"},
				{"CREATE DOMAIN cidr_list AS cidr[]", "CREATE TABLE cidr_col(v cidr_list)", "CREATE TABLE cidr_arr(v cidr_list[])"},
			} {
				fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec(tc.declare, 0))
				for _, query := range [...]string{tc.column, tc.array} {
					step := fixture.Exec(query, 0)
					if !b.PG {
						// Both native declarations hit the lookup-only domain at the type name.
						step = fixture.ImplicitError(query, fixture.Diagnostic{Code: "0A000", Message: "unsupported column type", Position: "25"})
					}
					fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, step)
				}
			}
		})
	}
}
