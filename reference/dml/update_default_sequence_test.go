package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceUpdateDefaultSequenceAtomicity(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
			run(fixture.Exec("CREATE SEQUENCE update_default_sequence START WITH 50", 0))
			run(fixture.Exec("CREATE TABLE update_default_seq(k integer PRIMARY KEY,v bigint DEFAULT (nextval('update_default_sequence')),CONSTRAINT positive CHECK(k>0))", 0))
			run(fixture.Exec("INSERT INTO update_default_seq VALUES(1,10),(2,20)", 2))
			q := "UPDATE update_default_seq SET v=DEFAULT RETURNING v"
			stmt, err := c.PrepareContext(p.Ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			defer stmt.Close()
			held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: q}
			for i := range 2 {
				s := fixture.Select(q, []string{"v"}, []string{"INT8"}, [][]any{{int64(50 + 2*i)}, {int64(51 + 2*i)}})
				s.Bag = true
				fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
			}
			// A failed statement restores rows but not the generator's effects.
			for _, prepared := range []bool{false, true} {
				v := int64(54)
				if prepared {
					v++
				}
				detail := "Failing row contains (-2, 54)."
				if prepared {
					detail = "Failing row contains (-2, 55)."
				}
				s := fixture.ImplicitError("UPDATE update_default_seq SET k=-k,v=DEFAULT WHERE k=2", fixture.Diagnostic{Code: "23514", Message: `new row for relation "update_default_seq" violates check constraint "positive"`, Detail: detail, Schema: "public", Table: "update_default_seq", Constraint: "positive"})
				s.Prepared, s.ErrorStage = prepared, "execute"
				run(s)
				s = fixture.Select("SELECT v FROM update_default_seq", []string{"v"}, []string{"INT8"}, [][]any{{int64(52)}, {int64(53)}})
				s.Bag = true
				run(s)
				run(fixture.Select("SELECT currval('update_default_sequence') AS v", []string{"v"}, []string{"INT8"}, [][]any{{v}}))
			}
			run(fixture.Select("UPDATE update_default_seq SET v=DEFAULT WHERE k=1 RETURNING v", []string{"v"}, []string{"INT8"}, [][]any{{int64(56)}}))
		})
	}
}
