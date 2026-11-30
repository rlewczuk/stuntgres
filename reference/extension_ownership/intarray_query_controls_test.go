package reference_test

import (
	"context"
	"database/sql"
	"reflect"
	"strings"
	"testing"
	"time"

	"stuntgres"
	"stuntgres/reference/fixture"
)

const (
	intarrayQueryWrongRow = "INSERT INTO public.iq_values VALUES (5,'{1}','2')"
	intarrayQueryNullRow  = "INSERT INTO public.iq_values VALUES (6,'{1,NULL}','1|2')"
)

func intarrayQuerySeed(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	for _, s := range []fixture.Step{
		fixture.Exec(`CREATE TABLE public.iq_values (id integer NOT NULL,a integer[],q ia_provider.query_int,
			CONSTRAINT iq_matches CHECK (q OPERATOR(ia_provider.~~) a))`, 0),
		fixture.Exec(`CREATE VIEW public.iq_view AS SELECT id,a OPERATOR(ia_provider.@@) q AS matched,
			ia_provider.rboolop(q,a) AS reversed FROM public.iq_values`, 0),
		fixture.Exec("INSERT INTO public.iq_values VALUES (1,'{1,2}','1&2'),(2,'{}','!1'),(3,NULL,'1')", 3),
	} {
		fixture.RunStep(t, p.Ctx, c, b.Recorder, s)
	}
}

func intarrayQueryBoolMetadata(t *testing.T, cols []*sql.ColumnType, stored, pg bool) {
	t.Helper()
	for _, c := range cols {
		if c.DatabaseTypeName() != "BOOL" {
			continue
		}
		n, known := c.Nullable()
		wantKnown := stored && !pg
		if c.ScanType() != reflect.TypeFor[bool]() || n != wantKnown || known != wantKnown {
			t.Fatalf("BOOL %s ScanType=%v Nullable=%t/%t; want bool %t/%t", c.Name(), c.ScanType(), n, known, wantKnown, wantKnown)
		}
	}
}

func intarrayQueryView(b fixture.Backend, extra ...[]any) fixture.Step {
	rows := [][]any{{int64(1), true, true}, {int64(2), true, true}, {int64(3), nil, nil}}
	s := fixture.Select("SELECT id,matched,reversed FROM public.iq_view ORDER BY id", []string{"id", "matched", "reversed"}, []string{"INT4", "BOOL", "BOOL"}, append(rows, extra...))
	s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
		cols, err := rows.ColumnTypes()
		if err != nil {
			t.Fatal(err)
		}
		intarrayQueryBoolMetadata(t, cols, true, b.PG)
	}
	return s
}

func intarrayQueryStoredInputs(b fixture.Backend, extra ...[]any) fixture.Step {
	rows := [][]any{{int64(1), "{1,2}", "1 & 2"}, {int64(2), "{}", "!1"}, {int64(3), nil, "1"}}
	names, types := []string{"id", "a", "query"}, []string{"INT4", "_INT4", "TEXT"}
	return fixture.ArrayReferenceSelect("SELECT id,a,q::text AS query FROM public.iq_values ORDER BY id", names, types, types, append(rows, extra...), b.PG)
}

func intarrayQueryWrongRowStep() fixture.Step {
	want := fixture.ControlsReferenceDiagnostic("23514", `new row for relation "iq_values" violates check constraint "iq_matches"`)
	want.Detail = "Failing row contains (5, {1}, 2)."
	want.Schema, want.Table, want.Constraint = "public", "iq_values", "iq_matches"
	s := fixture.ErrorDiagnostic(intarrayQueryWrongRow, want)
	s.ErrorStage = "execute"
	return s
}

func intarrayQueryNullRowDiagnostic() fixture.Diagnostic {
	return fixture.ControlsReferenceDiagnostic("22004", "array must not contain nulls")
}

func intarrayQueryVerifyStored(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	intarrayQueryBoth(t, p, b, c, intarrayQueryStoredInputs(b))
	intarrayQueryBoth(t, p, b, c, intarrayQueryView(b))
	for _, prepared := range []bool{false, true} {
		run := func(s fixture.Step) {
			s.Prepared = prepared
			fixture.RunStep(t, p.Ctx, c, b.Recorder, s)
		}
		run(fixture.Exec("INSERT INTO public.iq_values VALUES (4,'{2,1,1}','2 & !3')", 1))
		run(intarrayQueryWrongRowStep())
		s := fixture.ErrorDiagnostic(intarrayQueryNullRow, intarrayQueryNullRowDiagnostic())
		s.ErrorStage = "execute"
		run(s)
		run(intarrayQueryView(b, []any{int64(4), true, true}))
		run(fixture.Exec("DELETE FROM public.iq_values WHERE id=4", 1))
	}
	intarrayQueryBoth(t, p, b, c, intarrayQueryStoredInputs(b))
}

func intarrayQueryStoredDependencies(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, oid intarrayQueryIDs) {
	t.Helper()
	const projection = `SELECT d.refclassid::bigint AS class,d.refobjid::bigint AS object FROM pg_depend d `
	const dependency = ` AND d.objsubid=0 AND d.refobjsubid=0 AND d.deptype='n' AND d.refclassid IN (1255,2617)`
	view := fixture.Select(projection+`JOIN pg_rewrite r ON r.oid=d.objid WHERE d.classid=2618 AND r.ev_class='public.iq_view'::regclass`+dependency,
		[]string{"class", "object"}, []string{"INT8", "INT8"}, [][]any{{int64(2617), oid.match}, {int64(1255), oid.reverse}})
	view.Bag = true
	intarrayQueryBoth(t, p, b, c, view)
	intarrayQueryBoth(t, p, b, c, fixture.Select(projection+`JOIN pg_constraint c ON c.oid=d.objid WHERE d.classid=2606 AND c.conrelid='public.iq_values'::regclass AND c.conname='iq_matches'`+dependency,
		[]string{"class", "object"}, []string{"INT8", "INT8"}, [][]any{{int64(2617), oid.converse}}))
}

func intarrayQueryCheckRelocated(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) intarrayQueryIDs {
	t.Helper()
	intarrayQuerySeed(t, p, b, c)
	intarrayQueryVerifyStored(t, p, b, c)
	owner := intarrayQueryOwner(b)
	original := intarrayQueryCatalog(t, p, b, c, intarrayQueryOriginal, owner)
	intarrayQueryStoredDependencies(t, p, b, c, original)
	for _, q := range []string{
		"CREATE SCHEMA ia_collision",
		"ALTER EXTENSION intarray SET SCHEMA ia_collision",
		"ALTER FUNCTION ia_collision.boolop(integer[],ia_collision.query_int) RENAME TO iq_forward",
		"ALTER FUNCTION ia_collision.rboolop(ia_collision.query_int,integer[]) RENAME TO iq_reverse",
	} {
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
	}
	moved := intarrayQueryCatalog(t, p, b, c, intarrayQueryMoved, owner)
	if moved != original {
		t.Fatalf("move/rename changed provider identities: %+v -> %+v", original, moved)
	}
	intarrayQueryStoredDependencies(t, p, b, c, moved)
	intarrayQueryVerifyStored(t, p, b, c)
	return moved
}

func intarrayQueryCheckRestored(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) intarrayQueryIDs {
	t.Helper()
	oid := intarrayQueryCatalog(t, p, b, c, intarrayQueryMoved, "postgres")
	intarrayQueryStoredDependencies(t, p, b, c, oid)
	intarrayQueryVerifyStored(t, p, b, c)
	return oid
}

func intarrayQueryReplay(t *testing.T, p *fixture.Pair, dump string) {
	t.Helper()
	if p.Postgres == nil {
		return
	}
	c, err := p.Postgres.Conn(p.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	clean := []string{"DROP SCHEMA IF EXISTS public CASCADE", "DROP SCHEMA IF EXISTS ia_collision CASCADE", "DROP SCHEMA IF EXISTS ia_provider CASCADE", "CREATE SCHEMA public"}
	// Install cleanup before changing any replay state; the generated script can
	// change session authorization and fail before executing its epilogue.
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		for _, q := range append([]string{"ROLLBACK", "RESET SESSION AUTHORIZATION", "RESET ROLE"}, clean...) {
			if _, err := c.ExecContext(ctx, q); err != nil {
				t.Errorf("intarray query replay cleanup %q: %v", q, err)
			}
		}
	}()
	for _, q := range clean {
		if _, err := c.ExecContext(p.Ctx, q); err != nil {
			t.Fatal("prepare PostgreSQL replay", err)
		}
	}
	if _, err := c.ExecContext(p.Ctx, dump); err != nil {
		t.Fatal("replay actual intarray query dump in PostgreSQL", err)
	}
	for _, q := range []string{"RESET SESSION AUTHORIZATION", "RESET ROLE"} {
		if _, err := c.ExecContext(p.Ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	intarrayQueryCheckRestored(t, p, fixture.Backend{PG: true, DB: p.Postgres, Recorder: p.PostgresRecord}, c)
}

func intarrayQueryNativeControls(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, source intarrayQueryIDs) {
	t.Helper()
	tx, err := c.BeginTx(p.Ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	fixture.RunStep(t, p.Ctx, tx, b.Recorder, fixture.Exec("INSERT INTO public.iq_values VALUES (99,'{987654321}','987654321')", 1))
	fixture.RunStep(t, p.Ctx, tx, b.Recorder, intarrayQueryView(b, []any{int64(99), true, true}))
	dump := fixture.ExtensionDump(t, p.Ctx, p.Native)
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	ext, table, view := strings.Index(dump, "CREATE EXTENSION"), strings.Index(dump, "CREATE TABLE"), strings.Index(dump, "CREATE VIEW")
	if ext < 0 || table <= ext || view <= ext || strings.Count(dump, "CREATE EXTENSION") != 1 || !strings.Contains(dump[ext:table], "intarray") {
		t.Fatalf("symbolic intarray extension must precede its consumers:\n%s", dump)
	}
	for _, unexpected := range []string{"987654321", "CREATE TYPE", "CREATE FUNCTION", "CREATE OPERATOR"} {
		if strings.Contains(dump, unexpected) {
			t.Fatalf("dump contains transaction-private data or standalone provider DDL %q", unexpected)
		}
	}

	reader, err := b.DB.Conn(p.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	check := intarrayQueryView(b)
	old, err := reader.QueryContext(p.Ctx, check.Query)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	check.CheckMetadata(t, old)
	originalMetadata, err := old.ColumnTypes()
	if err != nil {
		t.Fatal(err)
	}
	if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"SELECT count(*) FROM pg_extension WHERE extname='intarray'",
		"SELECT count(*) FROM pg_namespace WHERE nspname IN ('ia_provider','ia_collision')",
		"SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname='public' AND c.relname IN ('iq_values','iq_view')",
	} {
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.OwnershipCount(q, 0))
	}
	if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(dump)); err != nil {
		t.Fatal(err)
	}
	intarrayQueryCheckRestored(t, p, b, c)
	metadata, err := old.ColumnTypes()
	if err != nil || !reflect.DeepEqual(metadata, originalMetadata) {
		t.Fatalf("retained cursor metadata changed: %v", err)
	}
	fixture.RangeConsumeHeld(t, old, check)

	connector, err := stuntgres.NewDriver().OpenConnector("intarray_query_destination")
	if err != nil {
		t.Fatal(err)
	}
	control := sql.OpenDB(connector)
	defer control.Close()
	pool, recorder := fixture.RecordedNativePool(t, connector)
	destination, err := pool.Conn(p.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer destination.Close()
	db := fixture.Backend{DB: pool, Recorder: recorder}
	fixture.RunStep(t, p.Ctx, destination, recorder, fixture.Exec("CREATE TEMP TABLE iq_allocator_spacer(v integer)", 0))
	fixture.RunStep(t, p.Ctx, destination, recorder, fixture.Exec("INSERT INTO iq_allocator_spacer VALUES (17)", 1))
	const spacer = "SELECT 'iq_allocator_spacer'::regclass::bigint"
	spacerOID := fixture.OwnershipID(t, p, destination, spacer)
	if err := stuntgres.Restore(p.Ctx, control, strings.NewReader(dump)); err != nil {
		t.Fatal(err)
	}
	ids := intarrayQueryCheckRestored(t, p, db, destination)
	for _, id := range []struct {
		name        string
		before, now int64
	}{
		{"query_int", source.typ, ids.typ}, {"boolop", source.forward, ids.forward},
		{"rboolop", source.reverse, ids.reverse}, {"_int_matchsel", source.selectivity, ids.selectivity},
		{"@@", source.match, ids.match}, {"~~", source.converse, ids.converse},
	} {
		if id.before == id.now {
			t.Fatalf("TEMP allocator spacer did not displace %s identity %d", id.name, id.now)
		}
	}
	if got := fixture.OwnershipID(t, p, destination, spacer); got != spacerOID {
		t.Fatalf("retained TEMP identity changed: %d -> %d", spacerOID, got)
	}
	intarrayQueryBoth(t, p, db, destination, fixture.Select("SELECT v FROM iq_allocator_spacer", []string{"v"}, []string{"INT4"}, [][]any{{int64(17)}}))
	intarrayQueryFailedRestore(t, p, db, destination, control, ids, dump)
	intarrayQueryReplay(t, p, dump)
}

func intarrayQueryFailedRestore(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, control *sql.DB, beforeIDs intarrayQueryIDs, dump string) {
	t.Helper()
	// The incumbent differs from the staged input, so an early publication
	// cannot accidentally preserve the same rows after the staged CHECK fails.
	fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("INSERT INTO public.iq_values VALUES (7,'{7}','7')", 1))
	before := fixture.ExtensionDump(t, p.Ctx, control)
	bad := dump + "\n" + intarrayQueryNullRow + ";\n"
	want := intarrayQueryNullRowDiagnostic()
	fixture.AssertDiagnostic(t, stuntgres.Restore(p.Ctx, control, strings.NewReader(bad)), &want)
	afterIDs := intarrayQueryCatalog(t, p, b, c, intarrayQueryMoved, "postgres")
	if afterIDs != beforeIDs {
		t.Fatalf("failed restore changed incumbent identities: %+v -> %+v", beforeIDs, afterIDs)
	}
	intarrayQueryStoredDependencies(t, p, b, c, afterIDs)
	intarrayQueryBoth(t, p, b, c, intarrayQueryStoredInputs(b, []any{int64(7), "{7}", "7"}))
	intarrayQueryBoth(t, p, b, c, intarrayQueryView(b, []any{int64(7), true, true}))
	if after := fixture.ExtensionDump(t, p.Ctx, control); after != before {
		t.Fatalf("failed restore changed the incumbent dump\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

func TestReferenceIntarrayQueryControls(t *testing.T) {
	intarrayQueryScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		ids := intarrayQueryCheckRelocated(t, p, b, c)
		if !b.PG {
			intarrayQueryNativeControls(t, p, b, c, ids)
		}
	})
}
