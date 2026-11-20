package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceRandomDefaultVolatileRows(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
			run(fixture.Exec("CREATE SEQUENCE random_default_counter", 0))
			run(fixture.Exec("CREATE SEQUENCE random_default_upper", 0))
			// Equal bounds force the exact next sequence value. This proves
			// per-row volatile demand without relying on random uniqueness or
			// comparing values merely to one another.
			run(fixture.Exec("CREATE TABLE random_counted_defaults(v bigint DEFAULT random(nextval('random_default_counter'),nextval('random_default_upper')))", 0))
			const query = "INSERT INTO random_counted_defaults VALUES(DEFAULT),(DEFAULT),(DEFAULT) RETURNING v"
			stmt, err := c.PrepareContext(p.Ctx, query)
			if err != nil {
				t.Fatal(err)
			}
			defer stmt.Close()
			held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: query}
			run(fixture.Select("SELECT last_value,is_called FROM random_default_counter", []string{"last_value", "is_called"}, []string{"INT8", "BOOL"}, [][]any{{int64(1), false}}))
			for pass := range 2 {
				start := int64(pass*3 + 1)
				fixture.RunStep(t, p.Ctx, held, b.Recorder, fixture.Select(query, []string{"v"}, []string{"INT8"}, [][]any{{start}, {start + 1}, {start + 2}}))
			}
			run(fixture.Exec("INSERT INTO random_counted_defaults VALUES(90),(NULL)", 2))
			run(fixture.Select("SELECT last_value,is_called FROM random_default_upper", []string{"last_value", "is_called"}, []string{"INT8", "BOOL"}, [][]any{{int64(6), true}}))
			run(fixture.Select("SELECT last_value,is_called FROM random_default_counter", []string{"last_value", "is_called"}, []string{"INT8", "BOOL"}, [][]any{{int64(6), true}}))
			run(fixture.Select("SELECT v FROM random_counted_defaults ORDER BY v NULLS LAST", []string{"v"}, []string{"INT8"}, [][]any{{int64(1)}, {int64(2)}, {int64(3)}, {int64(4)}, {int64(5)}, {int64(6)}, {int64(90)}, {nil}}))
		})
	}
}
