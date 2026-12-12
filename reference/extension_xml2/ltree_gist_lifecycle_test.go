package reference_test

import (
	"database/sql"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceLtreeGiSTLifecycle(t *testing.T) {
	t.Run("loose_member_drop_and_parallel", func(t *testing.T) {
		fixture.SchemaReferenceCleanup(t, "ltgl")
		p := fixture.NewScenario(t)
		var emitted string
		for _, b := range p.Backends() {
			t.Run(b.Name, func(t *testing.T) {
				c := ltreeGiSTControlsConn(t, p, b)
				defer c.Close()
				run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
				ltreeGiSTLifecycleLooseSetup(run)
				ltreeGiSTLifecycleLooseCheck(run, 4)
				if !b.PG {
					noOpts := fixture.Diagnostic{Code: "22023", Message: "operator class ltgl.gist_ltree_ops has no options"}
					run(fixture.ImplicitError("CREATE INDEX ltgl_bad_siglen_i ON public.ltgl_idx USING gist (p ltgl.gist_ltree_ops (siglen=8))", noOpts))
					emitted = ltreeGiSTControlsDump(t, p)
					if !strings.Contains(emitted, `DROP FUNCTION 10 ("ltgl"."ltree", "ltgl"."ltree")`) {
						t.Fatalf("Dump omitted dropped loose GiST support slot 10:\n%s", emitted)
					}
					if strings.Contains(emitted, "ALTER OPERATOR FAMILY \"ltgl\".\"gist_ltree_ops\" USING gist ADD ") {
						t.Fatalf("Dump emitted redundant ADD DDL for untouched stock GiST rows:\n%s", emitted)
					}
					if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
						t.Fatal(err)
					}
					if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(emitted)); err != nil {
						t.Fatal("Restore rejected dropped loose GiST member Dump:", err)
					}
					run(fixture.Exec("SET search_path TO ltgl,public", 0))
					ltreeGiSTLifecycleLooseCheck(run, 4)
					run(fixture.ImplicitError("CREATE INDEX ltgl_bad_siglen_i ON public.ltgl_idx USING gist (p ltgl.gist_ltree_ops (siglen=8))", noOpts))
					run(fixture.Exec("INSERT INTO public.ltgl_idx VALUES (5, 'Top.leaf5.Child')", 1))
					ltreeGiSTLifecycleLooseCheck(run, 5)
				}
			})
		}
		if *fixture.Mode {
			t.Run("emitted-replay", func(t *testing.T) {
				fixture.SchemaReferenceCleanup(t, "ltgl")
				p := fixture.NewScenario(t)
				memory, pg := p.Backends()[0], p.Backends()[1]
				if emitted == "" {
					c := ltreeGiSTControlsConn(t, p, memory)
					defer c.Close()
					ltreeGiSTLifecycleLooseSetup(func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, memory.Recorder, s) })
					emitted = ltreeGiSTControlsDump(t, p)
				}
				c := ltreeGiSTControlsConn(t, p, pg)
				defer c.Close()
				run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, pg.Recorder, s) }
				run(fixture.Exec("DROP SCHEMA IF EXISTS ltgl CASCADE", 0))
				if _, err := c.ExecContext(p.Ctx, emitted); err != nil {
					t.Fatal("PostgreSQL rejected dropped loose GiST member Dump:", err)
				}
				run(fixture.Exec("SET search_path TO ltgl,public", 0))
				ltreeGiSTLifecycleLooseCheck(run, 4)
				run(fixture.Exec("INSERT INTO public.ltgl_idx VALUES (5, 'Top.leaf5.Child')", 1))
				ltreeGiSTLifecycleLooseCheck(run, 5)
			})
		}
	})

	t.Run("renamed_io_default_and_prepared_array_rename", func(t *testing.T) {
		fixture.SchemaReferenceCleanup(t, "ltgl")
		p := fixture.NewScenario(t)
		var emitted string
		for _, b := range p.Backends() {
			t.Run(b.Name, func(t *testing.T) {
				c := ltreeGiSTControlsConn(t, p, b)
				defer c.Close()
				run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
				ltreeGiSTLifecycleIOSetup(t, p, b, c, run)
				ltreeGiSTLifecycleIOCheck(run, false)
				if !b.PG {
					emitted = ltreeGiSTControlsDump(t, p)
					if !strings.Contains(emitted, "renamed_input") {
						t.Fatalf("Dump did not render renamed GiST input routine:\n%s", emitted)
					}
					if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
						t.Fatal(err)
					}
					if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(emitted)); err != nil {
						t.Fatal("Restore rejected renamed GiST I/O default Dump:", err)
					}
					run(fixture.Exec("SET search_path TO ltgl,public", 0))
					run(fixture.Exec("INSERT INTO public.ltgl_io(id) VALUES (5)", 1))
					ltreeGiSTLifecycleIOCheck(run, true)
				}
			})
		}
		if *fixture.Mode {
			t.Run("emitted-replay", func(t *testing.T) {
				fixture.SchemaReferenceCleanup(t, "ltgl")
				p := fixture.NewScenario(t)
				memory, pg := p.Backends()[0], p.Backends()[1]
				if emitted == "" {
					c := ltreeGiSTControlsConn(t, p, memory)
					defer c.Close()
					ltreeGiSTLifecycleIOSetup(t, p, memory, c, func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, memory.Recorder, s) })
					emitted = ltreeGiSTControlsDump(t, p)
				}
				c := ltreeGiSTControlsConn(t, p, pg)
				defer c.Close()
				run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, pg.Recorder, s) }
				run(fixture.Exec("DROP SCHEMA IF EXISTS ltgl CASCADE", 0))
				if _, err := c.ExecContext(p.Ctx, emitted); err != nil {
					t.Fatal("PostgreSQL rejected renamed GiST I/O default Dump:", err)
				}
				run(fixture.Exec("SET search_path TO ltgl,public", 0))
				run(fixture.Exec("INSERT INTO public.ltgl_io(id) VALUES (5)", 1))
				ltreeGiSTLifecycleIOCheck(run, true)
			})
		}
	})
}

func ltreeGiSTLifecycleLooseSetup(run func(fixture.Step)) {
	run(fixture.Exec("CREATE SCHEMA ltgl", 0))
	run(fixture.Exec("CREATE EXTENSION ltree SCHEMA ltgl", 0))
	run(fixture.Exec("SET search_path TO ltgl,public", 0))
	run(fixture.Exec("CREATE TABLE public.ltgl_idx(id integer, p ltgl.ltree)", 0))
	run(fixture.Exec("INSERT INTO public.ltgl_idx VALUES (1, 'Top.leaf5.Child'), (2, 'Top.leaf10.Child')", 2))
	run(fixture.Exec("ALTER FUNCTION ltgl.ltree_consistent(internal, ltgl.ltree, smallint, oid, internal) PARALLEL RESTRICTED", 0))
	run(fixture.Exec("ALTER FUNCTION ltgl.ltree_gist_options(internal) PARALLEL RESTRICTED", 0))
	run(fixture.Exec("CREATE INDEX ltgl_siglen_i ON public.ltgl_idx USING gist (p ltgl.gist_ltree_ops (siglen=8))", 0))
	run(fixture.Exec("INSERT INTO public.ltgl_idx VALUES (3, 'Top.leaf5.Child')", 1))
	// Drop the explicit-siglen index before removing slot 10: PostgreSQL rejects
	// opening an index with attoptions once its opclass options callback is gone.
	run(fixture.Exec("DROP INDEX public.ltgl_siglen_i", 0))
	run(fixture.Exec("CREATE INDEX ltgl_implicit_i ON public.ltgl_idx USING gist (p ltgl.gist_ltree_ops)", 0))
	run(fixture.Exec("ALTER OPERATOR FAMILY ltgl.gist_ltree_ops USING gist DROP FUNCTION 10(ltgl.ltree, ltgl.ltree)", 0))
	run(fixture.Exec("INSERT INTO public.ltgl_idx VALUES (4, 'Top.leaf10.Child')", 1))
	run(fixture.Exec("CREATE INDEX ltgl_plain_i ON public.ltgl_idx USING gist (p)", 0))
}

func ltreeGiSTLifecycleLooseCheck(run func(fixture.Step), maxID int) {
	run(fixture.Select(`SELECT p.amprocnum FROM pg_opfamily f JOIN pg_amproc p ON p.amprocfamily=f.oid
		WHERE f.opfnamespace='ltgl'::regnamespace::oid AND f.opfname='gist_ltree_ops' AND f.opfmethod=783
		ORDER BY p.amprocnum`,
		[]string{"amprocnum"}, []string{"INT2"},
		[][]any{{int64(1)}, {int64(2)}, {int64(3)}, {int64(4)}, {int64(5)}, {int64(6)}, {int64(7)}}))
	hits := [][]any{{int64(1)}, {int64(3)}}
	if maxID >= 5 {
		hits = append(hits, []any{int64(5)})
	}
	q := fixture.Select("SELECT id FROM public.ltgl_idx WHERE p ~ 'Top.leaf5.Child'::ltgl.lquery ORDER BY id",
		[]string{"id"}, []string{"INT4"}, hits)
	run(q)
	run(fixture.Prepared(q))
}

func ltreeGiSTLifecycleIOSetup(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, run func(fixture.Step)) {
	t.Helper()
	run(fixture.Exec("CREATE SCHEMA ltgl", 0))
	run(fixture.Exec("CREATE EXTENSION ltree SCHEMA ltgl", 0))
	run(fixture.Exec("SET search_path TO ltgl,public", 0))
	run(fixture.Exec("CREATE TABLE public.ltgl_io(id integer, k ltgl.ltree_gist DEFAULT ltgl.ltree_gist_in(NULL), a ltgl.ltree_gist[])", 0))
	run(fixture.Exec("INSERT INTO public.ltgl_io(id) VALUES (1)", 1))
	run(fixture.Exec("ALTER FUNCTION ltgl.ltree_gist_in(cstring) RENAME TO renamed_input", 0))
	run(fixture.Exec("INSERT INTO public.ltgl_io(id) VALUES (2)", 1))

	const insertArr = "INSERT INTO public.ltgl_io(id, a) VALUES ($1, '{NULL}')"
	stmt, err := c.PrepareContext(p.Ctx, insertArr)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close()
	held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: insertArr}
	fixture.RunStep(t, p.Ctx, held, b.Recorder, fixture.Exec(insertArr, 1, 3))
	run(fixture.Exec("ALTER TYPE ltgl.ltree_gist RENAME TO renamed_ltree_gist", 0))
	fixture.RunStep(t, p.Ctx, held, b.Recorder, fixture.Exec(insertArr, 1, 4))
}

func ltreeGiSTLifecycleIOCheck(run func(fixture.Step), withFifth bool) {
	rows := [][]any{
		{int64(1), true, nil},
		{int64(2), true, nil},
		{int64(3), true, "{NULL}"},
		{int64(4), true, "{NULL}"},
	}
	if withFifth {
		rows = append(rows, []any{int64(5), true, nil})
	}
	q := fixture.Select("SELECT id, k IS NULL AS k_null, a::text AS arr FROM public.ltgl_io ORDER BY id",
		[]string{"id", "k_null", "arr"}, []string{"INT4", "BOOL", "TEXT"}, rows)
	run(q)
	run(fixture.Prepared(q))
}
