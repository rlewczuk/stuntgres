package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func intarrayQueryScenario(t *testing.T, body func(*testing.T, *fixture.Pair, fixture.Backend, *sql.Conn)) {
	t.Helper()
	fixture.SchemaReferenceCleanup(t, "ia_provider", "ia_collision")
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("CREATE SCHEMA ia_provider", 0))
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("CREATE EXTENSION intarray SCHEMA ia_provider VERSION '1.5'", 0))
			body(t, p, b, c)
		})
	}
}

func intarrayQueryBoth(t *testing.T, p *fixture.Pair, b fixture.Backend, executor fixture.Executor, s fixture.Step) {
	t.Helper()
	fixture.RunStep(t, p.Ctx, executor, b.Recorder, s)
	fixture.RunStep(t, p.Ctx, executor, b.Recorder, fixture.Prepared(s))
}
