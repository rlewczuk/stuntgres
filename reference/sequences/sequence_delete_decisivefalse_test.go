package reference_test

import (
	"context"
	"fmt"
	"stuntgres/reference/fixture"
	"testing"
	"time"
)

func TestReferenceSequenceDeleteDecisiveFalse(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, backend := range p.Backends() {
		t.Run(backend.Name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(p.Ctx, 15*time.Second)
			defer cancel()
			c, err := backend.DB.Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			aSchema := fmt.Sprintf("delete_boundary_%d", time.Now().UnixNano())
			defer func() {
				_, _ = c.ExecContext(p.Ctx, "ROLLBACK")
				_, _ = c.ExecContext(p.Ctx, "SET search_path TO public")
				if _, err := c.ExecContext(p.Ctx, "DROP SCHEMA "+aSchema+" CASCADE"); err != nil {
					t.Error(err)
				}
			}()
			run := func(s fixture.Step) { t.Helper(); fixture.RunStep(t, ctx, c, backend.Recorder, s) }
			exec := func(q string, n int64) { run(fixture.Exec(q, n)) }
			rows := func(q string, columns, types []string, want [][]any) { run(fixture.Select(q, columns, types, want)) }
			state := func(name string, n int64, called bool) {
				rows("SELECT last_value,is_called FROM "+name, []string{"last_value", "is_called"}, []string{"INT8", "BOOL"}, [][]any{{n, called}})
			}
			exec("CREATE SCHEMA "+aSchema, 0)
			exec("SET search_path TO "+aSchema, 0)
			exec("CREATE TABLE t(id INT)", 0)
			exec("INSERT INTO t VALUES(1),(1),(2)", 3)
			exec("CREATE SEQUENCE decisive START 101 CACHE 1", 0)
			for _, prepared := range []bool{false, true} {
				exec("BEGIN", 0)
				step := fixture.Exec("DELETE FROM t WHERE false AND nextval('decisive')>0", 0)
				if prepared {
					step = fixture.Prepared(step)
				}
				run(step)
				state("decisive", 101, false)
				exec("ROLLBACK", 0)
				run(fixture.ErrorDiagnostic("SELECT currval('decisive')", fixture.ControlsReferenceDiagnostic("55000", `currval of sequence "decisive" is not yet defined in this session`)))
				run(fixture.ErrorDiagnostic("SELECT lastval()", fixture.ControlsReferenceDiagnostic("55000", "lastval is not yet defined in this session")))
				rows("SELECT id FROM t ORDER BY id", []string{"id"}, []string{"INT4"}, [][]any{{int64(1)}, {int64(1)}, {int64(2)}})
				state("decisive", 101, false)
			}
		})
	}
}
