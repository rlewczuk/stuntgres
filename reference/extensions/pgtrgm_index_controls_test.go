package reference_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

const pgTrgmIndexControlEquality = "SELECT id FROM docs WHERE s=$1::text ORDER BY id"

func TestReferencePgTrgmIndexControls(t *testing.T) {
	pgTrgmCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, _ *[]fixture.Diagnostic) {
		run := pgTrgmRun(t, p, b, c)
		run(fixture.Exec("CREATE SCHEMA trgm_addon", 0))
		run(fixture.Exec("CREATE SCHEMA trgm_moved", 0))
		run(fixture.Exec("CREATE EXTENSION pg_trgm WITH SCHEMA trgm_addon", 0))
		run(fixture.Exec("CREATE TABLE docs(id integer,s text)", 0))
		run(fixture.Exec("CREATE INDEX trgm_gin ON docs USING gin (s trgm_addon.gin_trgm_ops)", 0))
		run(fixture.Exec("CREATE INDEX trgm_gist ON docs USING gist (s trgm_addon.gist_trgm_ops(siglen=1))", 0))
		run(fixture.Exec("INSERT INTO docs VALUES (1,'cat'),(2,'CAT'),(3,'') ,(4,NULL)", 4))
		before := pgTrgmIndexControlIdentities(t, p, c, "trgm_addon")
		pgTrgmIndexControlCatalog(run, "trgm_addon")
		held := pgTrgmIndexHold(t, p, b, c, pgTrgmIndexControlEquality)
		held(pgTrgmIndexIDs(pgTrgmIndexControlEquality, []int64{1}, "cat"))

		run(fixture.Exec("ALTER EXTENSION pg_trgm SET SCHEMA trgm_moved", 0))
		if after := pgTrgmIndexControlIdentities(t, p, c, "trgm_moved"); before != after {
			t.Fatalf("extension relocation changed class/storage identities: %v → %v", before, after)
		}
		pgTrgmIndexNoInstall(run, "trgm_addon")
		pgTrgmIndexControlCatalog(run, "trgm_moved")
		run(fixture.Exec("INSERT INTO docs VALUES (5,'cat')", 1))
		check := pgTrgmIndexIDs(pgTrgmIndexControlEquality, []int64{1, 5}, "cat")
		held(check)
		run(fixture.Prepared(check))
		run(fixture.Exec("SET enable_seqscan=off", 0))
		order := "SELECT id FROM docs ORDER BY s OPERATOR(trgm_moved.<->) 'cat' LIMIT 3"
		pgTrgmIndexPath(t, p, b, c, order, "gist", "trgm_gist", "<->)")
		// Result order is independent of which tied row the bare KNN path emits first.
		run(fixture.Select("SELECT id,s OPERATOR(trgm_moved.<->) $1::text AS d FROM docs ORDER BY d NULLS LAST,id LIMIT 3",
			[]string{"id", "d"}, []string{"INT4", "FLOAT4"}, [][]any{{int64(1), float64(0)}, {int64(2), float64(0)}, {int64(5), float64(0)}}, "cat"))
		if !b.PG {
			pgTrgmIndexNativeReplay(t, p, b, c, run, held, check)
		}
	})
}

func pgTrgmIndexControlIdentities(t *testing.T, p *fixture.Pair, c *sql.Conn, schema string) [3]int64 {
	t.Helper()
	var out [3]int64
	const q = `SELECT (SELECT indclass[0] FROM pg_index WHERE indexrelid='trgm_gin'::regclass),
		(SELECT indclass[0] FROM pg_index WHERE indexrelid='trgm_gist'::regclass),$1::regtype::oid`
	if err := c.QueryRowContext(p.Ctx, q, schema+".gtrgm").Scan(&out[0], &out[1], &out[2]); err != nil || out[0] == 0 || out[1] == 0 || out[2] == 0 {
		t.Fatal("actual class/storage identities:", out, err)
	}
	return out
}

func pgTrgmIndexControlCatalog(run func(fixture.Step), schema string) {
	q := `SELECT r.relname,n.nspname,c.opcname,f.opfname,r.relam=c.opcmethod AND r.relam=f.opfmethod AS method,
		t.typname,a.atttypid=c.opckeytype AS storage,
		CASE WHEN r.relam=783 THEN t.typnamespace=e.extnamespace ELSE t.oid=23 END AS storage_owner,
		a.attoptions,pg_get_indexdef(r.oid) AS definition
		FROM pg_index i JOIN pg_class r ON r.oid=i.indexrelid JOIN pg_opclass c ON c.oid=i.indclass[0]
		JOIN pg_opfamily f ON f.oid=c.opcfamily AND f.opfnamespace=c.opcnamespace
		JOIN pg_extension e ON e.extnamespace=c.opcnamespace AND e.extname='pg_trgm'
		JOIN pg_namespace n ON n.oid=c.opcnamespace JOIN pg_attribute a ON a.attrelid=r.oid AND a.attnum=1
		JOIN pg_type t ON t.oid=a.atttypid WHERE i.indrelid='public.docs'::regclass ORDER BY r.relname`
	run(fixture.Select(q,
		[]string{"relname", "nspname", "opcname", "opfname", "method", "typname", "storage", "storage_owner", "attoptions", "definition"},
		[]string{"NAME", "NAME", "NAME", "NAME", "BOOL", "NAME", "BOOL", "BOOL", "_TEXT", "TEXT"}, [][]any{
			{"trgm_gin", schema, "gin_trgm_ops", "gin_trgm_ops", true, "int4", true, true, nil, "CREATE INDEX trgm_gin ON public.docs USING gin (s " + schema + ".gin_trgm_ops)"},
			{"trgm_gist", schema, "gist_trgm_ops", "gist_trgm_ops", true, "gtrgm", true, true, "{siglen=1}", "CREATE INDEX trgm_gist ON public.docs USING gist (s " + schema + ".gist_trgm_ops (siglen='1'))"},
		},
	))
}

func pgTrgmIndexNativeReplay(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, run, held func(fixture.Step), check fixture.Step) {
	t.Helper()
	dump := fixture.ExtensionDump(t, p.Ctx, p.Native)
	for _, want := range []string{
		`CREATE INDEX "trgm_gin" ON "public"."docs" USING gin ("s" "trgm_moved"."gin_trgm_ops");`,
		`CREATE INDEX "trgm_gist" ON "public"."docs" USING gist ("s" "trgm_moved"."gist_trgm_ops" (siglen='1'));`,
	} {
		if !strings.Contains(dump, want) {
			t.Fatalf("symbolic Dump omitted %s", want)
		}
	}
	for _, forbidden := range []string{"CREATE TYPE ", "CREATE FUNCTION ", "CREATE OPERATOR CLASS ", "CREATE OPERATOR FAMILY ", "pg_catalog.pg_amop", "pg_catalog.pg_amproc"} {
		if strings.Contains(dump, forbidden) {
			t.Fatalf("symbolic Dump duplicated extension declarations: %s", forbidden)
		}
	}
	retained, err := c.QueryContext(p.Ctx, check.Query, check.Args...)
	if err != nil {
		t.Fatal(err)
	}
	defer retained.Close()
	pgTrgmRetainedMetadata(t, retained, check)
	if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
		t.Fatal(err)
	}
	run(fixture.Select("SELECT to_regclass('public.docs')::text AS tbl", []string{"tbl"}, []string{"TEXT"}, [][]any{{nil}}))
	if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(dump)); err != nil {
		t.Fatal(err)
	}
	pgTrgmIndexControlCatalog(run, "trgm_moved")
	held(check)
	run(fixture.Prepared(check))
	cancelled, cancel := context.WithCancel(p.Ctx)
	cancel()
	if err := stuntgres.Restore(cancelled, p.Native, strings.NewReader(dump)); !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled Restore:", err)
	}
	readerFailure := errors.New("trigram index control reader failure")
	if err := stuntgres.Restore(p.Ctx, p.Native, fixture.CatalogControlFailingReader{Err: readerFailure}); !errors.Is(err, readerFailure) {
		t.Fatal("reader failure:", err)
	}
	late := `CREATE INDEX late_trgm ON docs USING gist(s trgm_moved.gist_trgm_ops(siglen=0));`
	d := fixture.ControlsReferenceDiagnostic("22023", `value 0 out of bounds for option "siglen"`)
	d.Detail = `Valid values are between "1" and "2024".`
	fixture.AssertDiagnostic(t, stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(dump+late)), &d)
	held(check)
	pgTrgmIndexControlCatalog(run, "trgm_moved")
	if after := fixture.ExtensionDump(t, p.Ctx, p.Native); after != dump {
		t.Fatal("symbolic Dump changed after Restore or a rejected replay")
	}
	pgTrgmIndexIndependentReplay(t, p, b, c, dump, check)
	pgTrgmIndexPath(t, p, b, c, "SELECT id FROM docs ORDER BY s OPERATOR(trgm_moved.<->) 'cat' LIMIT 2", "gist", "trgm_gist", "<->)")
	run(fixture.Exec("INSERT INTO docs VALUES(6,'cat')", 1))
	held(pgTrgmIndexIDs(check.Query, []int64{1, 5, 6}, "cat"))
	pgTrgmRetainedMetadata(t, retained, check)
	fixture.ScalarRows(t, false, retained, check.Columns, check.Types, check.Rows, false)
}

func pgTrgmIndexIndependentReplay(t *testing.T, p *fixture.Pair, b fixture.Backend, source *sql.Conn, dump string, check fixture.Step) {
	t.Helper()
	sourceRun := pgTrgmRun(t, p, b, source)
	connector, err := stuntgres.NewDriver().OpenConnector("pgtrgm_index_destination")
	if err != nil {
		t.Fatal(err)
	}
	raw := sql.OpenDB(connector)
	defer raw.Close()
	db, recorder := fixture.RecordedNativePool(t, connector)
	dest, err := db.Conn(p.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer dest.Close()
	b.Recorder = recorder
	run := pgTrgmRun(t, p, b, dest)
	var lastMember int64
	const maxMember = `SELECT max(d.objid::bigint) FROM pg_depend d JOIN pg_extension e ON e.oid=d.refobjid
		WHERE d.refclassid=3079 AND d.deptype='e' AND e.extname='pg_trgm'`
	if err := source.QueryRowContext(p.Ctx, maxMember).Scan(&lastMember); err != nil || lastMember == 0 {
		t.Fatal("source allocation frontier:", lastMember, err)
	}
	// Advance and actually observe the independent allocator, without assuming
	// that independent generation identities must have distinct numeric OIDs.
	var allocated int64
	for i := 0; i < 64 && allocated <= lastMember; i++ {
		run(fixture.Exec("CREATE TABLE trgm_allocator(v integer)", 0))
		if err := dest.QueryRowContext(p.Ctx, "SELECT 'trgm_allocator'::regclass::oid").Scan(&allocated); err != nil {
			t.Fatal(err)
		}
		run(fixture.Exec("DROP TABLE trgm_allocator", 0))
	}
	if allocated <= lastMember {
		t.Fatalf("destination allocator did not advance past source cohort: %d <= %d", allocated, lastMember)
	}
	if err := stuntgres.Restore(p.Ctx, raw, strings.NewReader(dump)); err != nil {
		t.Fatal("independent Restore:", err)
	}
	pgTrgmIndexControlCatalog(run, "trgm_moved")
	run(check)
	run(fixture.Prepared(check))
	if fixture.ExtensionDump(t, p.Ctx, raw) != dump {
		t.Fatal("independent Restore changed symbolic Dump")
	}
	run(fixture.Exec("SET enable_seqscan=off", 0))
	pgTrgmIndexPath(t, p, b, dest, "SELECT id FROM docs ORDER BY s OPERATOR(trgm_moved.<->) 'cat' LIMIT 2", "gist", "trgm_gist", "<->)")
	run(fixture.Exec("INSERT INTO docs VALUES(9,'cat')", 1))
	run(fixture.Prepared(pgTrgmIndexIDs(check.Query, []int64{1, 5, 9}, "cat")))
	sourceRun(check)
}
