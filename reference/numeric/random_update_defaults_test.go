package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceRandomUpdateDefaults(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
			// Compare each backend only with its independently replayed session
			// stream: PostgreSQL and native need not share a PRNG algorithm.
			randomReseed(t, p, c, b, .25)
			var draws [7]any
			for i := range draws {
				draws[i] = randomScalar(t, p, c, b, "SELECT random()", "random", "FLOAT8")
			}
			randomReseed(t, p, c, b, .25)
			run(fixture.Exec("CREATE TABLE random_update_defaults(id integer PRIMARY KEY,v double precision DEFAULT random())", 0))
			run(fixture.Exec("INSERT INTO random_update_defaults VALUES(0,0.75),(1,0.75),(2,0.75)", 3))
			q := "UPDATE random_update_defaults SET v=DEFAULT WHERE id=$1 RETURNING v"
			stmt, err := c.PrepareContext(p.Ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			defer stmt.Close()
			held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: q}
			// Definition, preparation, explicit overrides and unmatched updates
			// consume no draws; direct and repeated held executions consume one.
			run(fixture.Exec("UPDATE random_update_defaults SET v=0.75 WHERE id=0", 1))
			run(fixture.Exec("UPDATE random_update_defaults SET v=DEFAULT WHERE id=99", 0))
			run(fixture.Select("UPDATE random_update_defaults SET v=DEFAULT WHERE id=0 RETURNING v", []string{"v"}, []string{"FLOAT8"}, [][]any{{draws[0]}}))
			for i := range 2 {
				fixture.RunStep(t, p.Ctx, held, b.Recorder, fixture.Select(q, []string{"v"}, []string{"FLOAT8"}, [][]any{{draws[i+1]}}, 0))
			}
			run(fixture.Select("SELECT v FROM random_update_defaults WHERE id=0", []string{"v"}, []string{"FLOAT8"}, [][]any{{draws[2]}}))
			// No scan-order assumption: exactly the next two draws must appear.
			step := fixture.Select("UPDATE random_update_defaults SET v=DEFAULT WHERE id IN (1,2) RETURNING v", []string{"v"}, []string{"FLOAT8"}, [][]any{{draws[3]}, {draws[4]}})
			step.Bag = true
			run(step)
			run(fixture.Select("SELECT random()", []string{"random"}, []string{"FLOAT8"}, [][]any{{draws[5]}}))
			run(fixture.Prepared(fixture.Exec("UPDATE random_update_defaults SET v=NULL", 3)))
			run(fixture.Select("SELECT random()", []string{"random"}, []string{"FLOAT8"}, [][]any{{draws[6]}}))
		})
	}
}
