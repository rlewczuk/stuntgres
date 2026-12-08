package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceNodeTreeExactRepresentationIndexes(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			for _, q := range []string{"CREATE TABLE nte_index(a integer,b integer)", "CREATE INDEX nte_expression ON nte_index(a,(b+1),(a+1)) WHERE a>1", "CREATE INDEX nte_plain ON nte_index(a)"} {
				fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec(q, 0))
			}
			a := fixture.NodeTreeVar(1, 1, 23, 0)
			bb := fixture.NodeTreeVar(1, 2, 23, 0)
			fixture.NodeTreeRoutes(t, p, b, "SELECT indexprs FROM pg_index WHERE indexrelid='nte_expression'::regclass", "("+fixture.NodeTreeIntOp(551, 23, bb, fixture.NodeTreeIntOne)+" "+fixture.NodeTreeIntOp(551, 23, a, fixture.NodeTreeIntOne)+")", nil, "")
			fixture.NodeTreeRoutes(t, p, b, "SELECT indpred FROM pg_index WHERE indexrelid='nte_expression'::regclass", fixture.NodeTreeIntOp(521, 16, a, fixture.NodeTreeIntOne), nil, "")
			for _, field := range []string{"indexprs", "indpred"} {
				fixture.NodeTreeRead(t, p, b, b.DB, "SELECT "+field+" FROM pg_index WHERE indexrelid='nte_plain'::regclass", nil)
			}
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec("INSERT INTO nte_index VALUES(2,3)", 1))
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Select("SELECT b+1 AS v FROM nte_index WHERE a>1", []string{"v"}, []string{"INT4"}, [][]any{{int64(4)}}))
		})
	}
}
