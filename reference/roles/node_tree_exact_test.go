package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceNodeTreeExactRepresentationPolicies(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			for _, q := range []string{"CREATE TABLE nte_policy(v integer)", "CREATE POLICY nte_filtered ON nte_policy USING(v>1) WITH CHECK(v>1)", "CREATE POLICY nte_open ON nte_policy"} {
				fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec(q, 0))
			}
			predicate := fixture.NodeTreeIntOp(521, 16, fixture.NodeTreeVar(1, 1, 23, 0), fixture.NodeTreeIntOne)
			for _, field := range []string{"polqual", "polwithcheck"} {
				fixture.NodeTreeRoutes(t, p, b, "SELECT "+field+" FROM pg_policy WHERE polname='nte_filtered'", predicate, nil, "")
				fixture.NodeTreeRead(t, p, b, b.DB, "SELECT "+field+" FROM pg_policy WHERE polname='nte_open'", nil)
			}
		})
	}
}
