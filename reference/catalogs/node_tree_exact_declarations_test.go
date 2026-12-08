package reference_test

import (
	"fmt"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceNodeTreeExactRepresentationDeclarations(t *testing.T) {
	t.Run("builtin_return", func(t *testing.T) {
		p := fixture.NewScenario(t)
		for _, b := range p.Backends() {
			t.Run(b.Name, func(t *testing.T) {
				space := "{CONST :consttype 25 :consttypmod -1 :constcollid 100 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 5 [ 20 0 0 0 32 ]}"
				for _, tc := range []struct{ oid, callee int64 }{{879, 873}, {880, 874}} {
					body := fixture.NodeTreeReturn(fixture.NodeTreeFunction(tc.callee, 25, 100, 100, fixture.NodeTreeParameter(1, 25, 100), fixture.NodeTreeParameter(2, 23, 0), space))
					fixture.NodeTreeRoutes(t, p, b, fmt.Sprintf("SELECT prosqlbody FROM pg_proc WHERE oid=%d", tc.oid), body, nil, "")
				}
			})
		}
	})
	t.Run("installed_exact", func(t *testing.T) {
		p := fixture.NewScenario(t)
		for _, b := range p.Backends() {
			t.Run(b.Name, func(t *testing.T) {
				defer pgProcInstalledCleanup(t, b.DB)
				pgProcInstalledSetup(t, p, b, b.DB)
				pgProcInstalledMembership(t, p, b, b.DB)
				pgProcInstalledCheck(t, p, b, b.DB, pgProcInstalledBodies())
				var citext int64
				if err := b.DB.QueryRowContext(p.Ctx, "SELECT '"+pgProcCitextSchema+".citext'::regtype::oid").Scan(&citext); err != nil {
					t.Fatal(err)
				}
				for _, fact := range pgProcInstalledBodies() {
					body := ""
					if fact.schema == pgProcCitextSchema {
						body = nteCitextTemplate(fact, citext)
					} else {
						body = nteEarthTemplate(t, p, b, fact)
					}
					signature := fact.schema + "." + pgProcIdent(fact.name) + "(" + fact.args + ")"
					fixture.NodeTreeRoutes(t, p, b, "SELECT prosqlbody FROM pg_proc WHERE oid='"+signature+"'::regprocedure", body, nil, "")
				}
				pgProcInstalledExecute(t, p, b, b.DB)
			})
		}
	})
}
