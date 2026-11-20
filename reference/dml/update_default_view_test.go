package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceUpdateViewDefaults(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
			run(fixture.Exec("CREATE TABLE update_view_base(id integer PRIMARY KEY,a integer DEFAULT 7,n integer)", 0))
			run(fixture.Exec("CREATE VIEW update_default_view AS SELECT id,a AS renamed,n FROM update_view_base", 0))
			run(fixture.Exec("INSERT INTO update_view_base VALUES(1,10,20),(2,30,40)", 2))
			q := "UPDATE update_default_view SET renamed=DEFAULT,n=DEFAULT WHERE id=$1 RETURNING renamed,n"
			stmt, err := c.PrepareContext(p.Ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			defer stmt.Close()
			held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: q}
			run(fixture.Select(q, []string{"renamed", "n"}, []string{"INT4", "INT4"}, [][]any{{nil, nil}}, 1))
			fixture.RunStep(t, p.Ctx, held, b.Recorder, fixture.Select(q, []string{"renamed", "n"}, []string{"INT4", "INT4"}, [][]any{{nil, nil}}, 2))
			run(fixture.Exec("ALTER TABLE update_view_base ALTER COLUMN a SET DEFAULT 11", 0))
			fixture.RunStep(t, p.Ctx, held, b.Recorder, fixture.Select(q, []string{"renamed", "n"}, []string{"INT4", "INT4"}, [][]any{{nil, nil}}, 1))
			run(fixture.Select("SELECT id,a,n FROM update_view_base ORDER BY id", []string{"id", "a", "n"}, []string{"INT4", "INT4", "INT4"}, [][]any{{int64(1), nil, nil}, {int64(2), nil, nil}}))
		})
	}
}
