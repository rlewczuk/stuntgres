package reference_test

import (
	"bytes"
	"database/sql"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceCubeGiSTFeatureSmoke(t *testing.T) {
	fixture.SchemaReferenceCleanup(t, "cube_idx")
	cubeScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		const path = "SET search_path TO cube_idx,public"
		const nearestSQL = "SELECT id,v <-> $1::text::cube_idx.cube AS score FROM public.cube_gist_smoke ORDER BY score NULLS LAST,id"
		const signedSQL = "SELECT id,v ~> $1::integer AS score FROM public.cube_gist_smoke ORDER BY score NULLS LAST,id"
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
		setup := func() {
			for _, s := range []fixture.Step{
				fixture.Exec("CREATE SCHEMA cube_idx", 0),
				fixture.Exec("CREATE EXTENSION cube SCHEMA cube_idx", 0),
				fixture.Exec(path, 0),
				fixture.Exec("CREATE TABLE public.cube_gist_smoke(id integer,v cube_idx.cube)", 0),
				fixture.Exec("INSERT INTO public.cube_gist_smoke VALUES (1,'(0,0)'),(2,'(3,4)'),(3,'(0,5)'),(4,NULL)", 4),
				fixture.Exec("CREATE INDEX cube_gist_smoke_i ON public.cube_gist_smoke USING gist(v cube_idx.gist_cube_ops) WITH(buffering=off,fillfactor=80)", 0),
			} {
				run(s)
			}
		}
		class := fixture.Select(`SELECT k.opcname,f.opfname,k.opcnamespace='cube_idx'::regnamespace AS class_schema,
			f.opfnamespace=k.opcnamespace AS family_schema,k.opcintype='cube_idx.cube'::regtype AS input_type,
			r.relam=783 AND k.opcmethod=r.relam AND f.opfmethod=r.relam AS gist,
			r.reloptions::text AS options,
			pg_index_column_has_property(r.oid,1,'distance_orderable') AS distance,
			pg_index_column_has_property(r.oid,1,'returnable') AS returnable,
			pg_index_column_has_property(r.oid,1,'orderable') AS orderable
			FROM pg_index i JOIN pg_class r ON r.oid=i.indexrelid JOIN pg_opclass k ON k.oid=i.indclass[0]
			JOIN pg_opfamily f ON f.oid=k.opcfamily WHERE r.oid='public.cube_gist_smoke_i'::regclass`,
			[]string{"opcname", "opfname", "class_schema", "family_schema", "input_type", "gist", "options", "distance", "returnable", "orderable"},
			[]string{"NAME", "NAME", "BOOL", "BOOL", "BOOL", "BOOL", "TEXT", "BOOL", "BOOL", "BOOL"},
			[][]any{{"gist_cube_ops", "gist_cube_ops", true, true, true, true, "{buffering=off,fillfactor=80}", true, true, false}})
		score := func(q string, rows [][]any, arg any) fixture.Step {
			return cubeSpatialSelect(b, q, []string{"id", "score"}, []string{"INT4", "FLOAT8"}, rows, arg)
		}
		nearest := score(nearestSQL, [][]any{{int64(1), float64(0)}, {int64(2), float64(5)}, {int64(3), float64(5)}, {int64(4), nil}}, "(0,0)")
		signed := score(signedSQL, [][]any{{int64(2), float64(-3)}, {int64(1), float64(0)}, {int64(3), float64(0)}, {int64(4), nil}}, int64(-2))
		updated := score(nearestSQL, [][]any{{int64(1), float64(0)}, {int64(2), float64(1)}, {int64(3), float64(5)}, {int64(4), nil}}, "(0,0)")
		overlap := fixture.Select("SELECT id FROM public.cube_gist_smoke WHERE v && '(0,4),(1,6)'::cube_idx.cube ORDER BY id",
			[]string{"id"}, []string{"INT4"}, [][]any{{int64(3)}})
		heldRun := func(h fixture.HeldStatement, s fixture.Step) { fixture.RunStep(t, p.Ctx, h, b.Recorder, s) }
		withHeld := func(body func(fixture.HeldStatement, fixture.HeldStatement)) {
			prepare := func(q string) fixture.HeldStatement {
				s, err := c.PrepareContext(p.Ctx, q)
				if err != nil {
					t.Fatal(err)
				}
				return fixture.HeldStatement{Executor: c, Statement: s, SQL: q}
			}
			n := prepare(nearestSQL)
			defer n.Statement.Close()
			s := prepare(signedSQL)
			defer s.Statement.Close()
			body(n, s)
		}
		check := func(n, s fixture.HeldStatement) {
			run(class)
			for _, step := range []fixture.Step{nearest, signed, overlap} {
				cubeSpatialBoth(t, p, b, c, step)
			}
			heldRun(n, nearest)
			heldRun(s, signed)
		}
		before := func(n, s fixture.HeldStatement) {
			check(n, s)
			zero := fixture.ErrorDiagnostic(signedSQL, fixture.ControlsReferenceDiagnostic("2202E", "zero cube index is not defined"), int64(0))
			zero.SelectRows, zero.ErrorStage = true, "execute"
			heldRun(s, zero)
			heldRun(s, signed)
			cubeError(t, p, b, c, "CREATE INDEX cube_gist_smoke_bad_i ON public.cube_gist_smoke USING gist(v cube_ops)",
				false, false, false, fixture.ControlsReferenceDiagnostic("42704", `operator class "cube_ops" does not exist for access method "gist"`))
		}
		after := func(n, s fixture.HeldStatement) {
			check(n, s)
			run(fixture.Prepared(fixture.Exec("UPDATE public.cube_gist_smoke SET v=$1 WHERE id=2", 1, "(1,0)")))
			cubeSpatialBoth(t, p, b, c, updated)
			heldRun(n, updated)
		}

		setup()
		if b.PG {
			withHeld(before)
			run(fixture.Exec("DROP TABLE public.cube_gist_smoke", 0))
			run(fixture.Exec("DROP SCHEMA cube_idx CASCADE", 0))
			setup()
			withHeld(after)
			return
		}
		withHeld(func(n, s fixture.HeldStatement) {
			before(n, s)
			var dump bytes.Buffer
			if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
				t.Fatal(err)
			}
			if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
				t.Fatal(err)
			}
			if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(dump.Bytes())); err != nil {
				t.Fatal(err)
			}
			run(fixture.Exec(path, 0))
			after(n, s)
		})
	})
}
