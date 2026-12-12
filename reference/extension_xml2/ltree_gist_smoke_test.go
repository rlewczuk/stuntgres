package reference_test

import (
	"bytes"
	"database/sql"
	"reflect"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceLtreeGiSTFeatureSmoke(t *testing.T) {
	p := fixture.NewScenario(t)
	var emitted string
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c := ltreeGiSTSmokeConn(t, p, b)
			defer c.Close()
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
			ltreeGiSTSmokeSetup(run)
			ltreeGiSTSmokeClass(run)

			// Keep both differently typed predicates prepared through table
			// mutations and native replacement, using stable text parameters.
			pattern := ltreeGiSTSmokeHold(t, p, c, ltreeGiSTSmokeHits("~", "lquery", "Top.leaf5.Child", 1, 3).Query)
			defer pattern.Statement.Close()
			labels := ltreeGiSTSmokeHold(t, p, c, ltreeGiSTSmokeHits("@", "ltxtquery", "leaf5 & Child", 1, 3).Query)
			defer labels.Statement.Close()
			check := func(ids ...int64) {
				for _, tc := range []struct {
					op, typ, value string
					held           fixture.HeldStatement
				}{
					{"~", "lquery", "Top.leaf5.Child", pattern},
					{"@", "ltxtquery", "leaf5 & Child", labels},
				} {
					s := ltreeGiSTSmokeHits(tc.op, tc.typ, tc.value, ids...)
					fixture.RunStep(t, p.Ctx, tc.held, b.Recorder, s)
					run(fixture.Prepared(s))
					s.Query = strings.Replace(s.Query, "$1::text", "'"+tc.value+"'", 1)
					s.Args = nil
					run(s)
				}
			}
			check(1, 3)
			ltreeGiSTSmokeProjection(run, false)
			ltreeGiSTSmokeMutate(run)
			check(1, 2)
			ltreeGiSTSmokeProjection(run, true)
			if !b.PG {
				emitted = ltreeGiSTSmokeDump(t, p)
				if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
					t.Fatal(err)
				}
				if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(emitted)); err != nil {
					t.Fatal(err)
				}
				ltreeGiSTSmokeClass(run)
				check(1, 2)
				ltreeGiSTSmokeProjection(run, true)
			}
			run(fixture.Exec("INSERT INTO ltree_gist_smoke VALUES(5,'Top.leaf5.Child')", 1))
			check(1, 2, 5)
		})
	}
	if *fixture.Mode {
		t.Run("emitted-replay", func(t *testing.T) {
			p := fixture.NewScenario(t)
			memory, pg := p.Backends()[0], p.Backends()[1]
			if emitted == "" {
				c := ltreeGiSTSmokeConn(t, p, memory)
				defer c.Close()
				run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, memory.Recorder, s) }
				ltreeGiSTSmokeSetup(run)
				ltreeGiSTSmokeMutate(run)
				emitted = ltreeGiSTSmokeDump(t, p)
			}
			c := ltreeGiSTSmokeConn(t, p, pg)
			defer c.Close()
			if _, err := c.ExecContext(p.Ctx, emitted); err != nil {
				t.Fatal("PostgreSQL rejected actual ltree smoke Dump:", err)
			}
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, pg.Recorder, s) }
			ltreeGiSTSmokeClass(run)
			ltreeGiSTSmokeProjection(run, true)
			run(fixture.Prepared(ltreeGiSTSmokeHits("~", "lquery", "Top.leaf5.Child", 1, 2)))
			run(fixture.Prepared(ltreeGiSTSmokeHits("@", "ltxtquery", "leaf5 & Child", 1, 2)))
			run(fixture.Exec("INSERT INTO ltree_gist_smoke VALUES(5,'Top.leaf5.Child')", 1))
			run(fixture.Prepared(ltreeGiSTSmokeHits("~", "lquery", "Top.leaf5.Child", 1, 2, 5)))
		})
	}
}

func ltreeGiSTSmokeSetup(run func(fixture.Step)) {
	const index = "CREATE INDEX ltree_gist_smoke_i ON ltree_gist_smoke USING gist(path gist_ltree_ops(siglen="
	run(fixture.Exec("CREATE EXTENSION ltree", 0))
	run(fixture.Exec("CREATE TABLE ltree_gist_smoke(id integer,path ltree)", 0))
	run(fixture.Exec("INSERT INTO ltree_gist_smoke VALUES(1,'Top.leaf5.Child'),(2,'Top.leaf10.Child'),(3,'Top.leaf5.Child'),(4,NULL)", 4))
	run(fixture.Exec("CREATE INDEX ltree_gist_smoke_d ON ltree_gist_smoke USING gist(path)", 0))
	run(fixture.ErrorDiagnostic(index+"5))", fixture.ControlsReferenceDiagnostic("22023", "siglen value must be a multiple of 4")))
	run(fixture.Select("SELECT relname FROM pg_class WHERE relnamespace='public'::regnamespace AND relname='ltree_gist_smoke_i'",
		[]string{"relname"}, []string{"NAME"}, nil))
	run(fixture.Exec(index+"4))", 0))
}

func ltreeGiSTSmokeClass(run func(fixture.Step)) {
	run(fixture.Select(`SELECT r.relname,k.opcname,k.opcdefault,r.relam=783 AND k.opcmethod=r.relam AS gist,
		k.opcintype='public.ltree'::regtype::oid AS input,
		k.opckeytype='public.ltree_gist'::regtype::oid AND a.atttypid=k.opckeytype AS storage,
		a.attoptions::text AS options
		FROM pg_index i JOIN pg_class r ON r.oid=i.indexrelid JOIN pg_opclass k ON k.oid=i.indclass[0]
		JOIN pg_attribute a ON a.attrelid=r.oid AND a.attnum=1 WHERE i.indrelid='public.ltree_gist_smoke'::regclass ORDER BY r.relname`,
		[]string{"relname", "opcname", "opcdefault", "gist", "input", "storage", "options"},
		[]string{"NAME", "NAME", "BOOL", "BOOL", "BOOL", "BOOL", "TEXT"},
		[][]any{{"ltree_gist_smoke_d", "gist_ltree_ops", true, true, true, true, nil}, {"ltree_gist_smoke_i", "gist_ltree_ops", true, true, true, true, "{siglen=4}"}}))
}

func ltreeGiSTSmokeHits(op, typ, value string, ids ...int64) fixture.Step {
	rows := make([][]any, len(ids))
	for i, id := range ids {
		rows[i] = []any{id}
	}
	return fixture.Select("SELECT id FROM ltree_gist_smoke WHERE path "+op+" $1::text::"+typ+" ORDER BY id", []string{"id"}, []string{"INT4"}, rows, value)
}

func ltreeGiSTSmokeProjection(run func(fixture.Step), updated bool) {
	rows := [][]any{{int64(1), true, true}, {int64(2), false, false}, {int64(3), true, true}, {int64(4), nil, nil}}
	if updated {
		rows = [][]any{{int64(1), true, true}, {int64(2), true, true}, {int64(4), nil, nil}}
	}
	s := fixture.Select(`SELECT id,path ~ 'Top.leaf5.Child'::lquery AS pattern,
		path @ 'leaf5 & Child'::ltxtquery AS labels FROM ltree_gist_smoke ORDER BY id`,
		[]string{"id", "pattern", "labels"}, []string{"INT4", "BOOL", "BOOL"}, rows)
	s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
		cols, err := rows.ColumnTypes()
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range cols[1:] {
			if c.ScanType() != reflect.TypeFor[bool]() {
				t.Fatalf("%s ScanType = %v, want bool", c.Name(), c.ScanType())
			}
		}
	}
	run(s)
	run(fixture.Prepared(s))
}

func ltreeGiSTSmokeMutate(run func(fixture.Step)) {
	run(fixture.Exec("UPDATE ltree_gist_smoke SET path='Top.leaf5.Child' WHERE id=2", 1))
	run(fixture.Prepared(fixture.Exec("DELETE FROM ltree_gist_smoke WHERE id=$1", 1, int64(3))))
}

func ltreeGiSTSmokeConn(t *testing.T, p *fixture.Pair, b fixture.Backend) *sql.Conn {
	t.Helper()
	c, err := b.DB.Conn(p.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func ltreeGiSTSmokeHold(t *testing.T, p *fixture.Pair, c *sql.Conn, q string) fixture.HeldStatement {
	t.Helper()
	s, err := c.PrepareContext(p.Ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	return fixture.HeldStatement{Executor: c, Statement: s, SQL: q}
}

func ltreeGiSTSmokeDump(t *testing.T, p *fixture.Pair) string {
	t.Helper()
	var b bytes.Buffer
	if err := stuntgres.Dump(p.Ctx, p.Native, &b); err != nil {
		t.Fatal(err)
	}
	return b.String()
}
