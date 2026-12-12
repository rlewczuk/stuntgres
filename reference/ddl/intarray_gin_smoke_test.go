package reference_test

import (
	"database/sql"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceIntarrayGINFeatureSmoke(t *testing.T) {
	intarrayGINScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		run := intarrayGINRun(t, p, b, c)
		run(fixture.Exec("CREATE EXTENSION intarray SCHEMA public VERSION '1.5'", 0))
		run(fixture.Exec("CREATE TABLE public.ia_gin_smoke(id integer NOT NULL,a integer[])", 0))
		run(fixture.Exec("INSERT INTO public.ia_gin_smoke VALUES(1,'{1,2,2}'),(2,'{}'),(3,NULL),(4,'{1}')", 4))
		run(fixture.Exec("CREATE INDEX ia_gin_smoke_i ON public.ia_gin_smoke USING gin(a public.gin__int_ops)", 0))
		class := intarrayGINClass("public.ia_gin_smoke_i", "public.ia_gin_smoke", "public")
		run(class)
		const q = "SELECT id FROM public.ia_gin_smoke WHERE a OPERATOR(public.@@) $1::public.query_int ORDER BY id"
		held := intarrayGINHold(t, p, c, q)
		defer held.Statement.Close()
		hold := intarrayGINRun(t, p, b, held)
		initial := intarrayGINIDs(b, q, []int64{2, 4}, "!2")
		run(initial)
		hold(initial)
		run(fixture.Exec("UPDATE public.ia_gin_smoke SET a='{2}' WHERE id=4", 1))
		after := intarrayGINIDs(b, q, []int64{2}, "!2")
		hold(after)
		if !b.PG {
			dump := fixture.ExtensionDump(t, p.Ctx, p.Native)
			if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(dump)); err != nil {
				t.Fatal(err)
			}
			run(class)
			stale := fixture.ControlsReferenceDiagnostic("0A000", "cached plan must not change parameter type")
			hold(intarrayGINQueryError(q, stale, "!2"))
			restored := intarrayGINHold(t, p, c, q)
			defer restored.Statement.Close()
			hold = intarrayGINRun(t, p, b, restored)
			hold(after)
		}
		run(fixture.Prepared(fixture.Exec("INSERT INTO public.ia_gin_smoke VALUES(5,$1::integer[])", 1, "{1,1}")))
		d := fixture.ControlsReferenceDiagnostic("22023", "operator class public.gin__int_ops has no options")
		run(fixture.ErrorDiagnostic("CREATE INDEX ia_gin_smoke_bad ON public.ia_gin_smoke USING gin(a public.gin__int_ops(fastupdate=off))", d))
		run(fixture.Select("SELECT to_regclass('public.ia_gin_smoke_bad') IS NULL AS absent",
			[]string{"absent"}, []string{"BOOL"}, [][]any{{true}}))
		run(class)
		hold(intarrayGINIDs(b, q, []int64{2, 5}, "!2"))
	})
}
