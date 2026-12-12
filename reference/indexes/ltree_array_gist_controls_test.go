package reference_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

const (
	laGiSTControlsPath    = "SET search_path TO la_provider,public"
	laGiSTControlsDataSQL = "SELECT id, v FROM la_controls.la ORDER BY id"
	laGiSTControlsHitsSQL = "SELECT id FROM la_controls.la WHERE v ~ $1::text::la_provider.lquery ORDER BY id"
	laGiSTControlsLateBad = "INSERT INTO la_controls.la VALUES (90, '{Top.Z,NULL}')"
)

func TestReferenceLtreeArrayGiSTControls(t *testing.T) {
	fixture.SchemaReferenceCleanup(t, "la_controls", "la_provider",
		"__stuntgres_install_0", "__stuntgres_array_identity",
		"__stuntgres_array_identity_0", "__stuntgres_array_identity_1", "__stuntgres_array_identity_2")
	p := fixture.NewScenario(t)
	var emitted string
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			conn, run := classConn(t, p, b)
			laGiSTControlsSetup(run)
			laGiSTControlsCheck(t, p, b, conn, run, false)

			held := classHeld(t, p, conn, laGiSTControlsHitsSQL)
			fixture.RunStep(t, p.Ctx, held, b.Recorder, laGiSTControlsHitsStep(false))

			if b.PG {
				run(fixture.ErrorDiagnostic(laGiSTControlsLateBad,
					fixture.ControlsReferenceDiagnostic("22004", "array must not contain nulls")))
				laGiSTControlsCheck(t, p, b, conn, run, false)
				run(fixture.Exec("INSERT INTO la_controls.la VALUES (90, '{Top.Z}')", 1))
				laGiSTControlsCheck(t, p, b, conn, run, true)
				fixture.RunStep(t, p.Ctx, held, b.Recorder, laGiSTControlsHitsStep(true))
			} else {
				emitted = laGiSTControlsNative(t, p, b, conn, run, held)
			}
		})
	}
	if *fixture.Mode {
		t.Run("emitted-replay", func(t *testing.T) {
			fixture.SchemaReferenceCleanup(t, "la_controls", "la_provider")
			p := fixture.NewScenario(t)
			memory, pg := p.Backends()[0], p.Backends()[1]
			if emitted == "" {
				mc, mrun := classConn(t, p, memory)
				_ = mc
				laGiSTControlsSetup(mrun)
				emitted = laGiSTControlsDump(t, p)
			}
			conn, run := classConn(t, p, pg)
			run(fixture.Exec("DROP SCHEMA IF EXISTS la_controls CASCADE", 0))
			run(fixture.Exec("DROP SCHEMA IF EXISTS la_provider CASCADE", 0))
			if _, err := conn.ExecContext(p.Ctx, emitted); err != nil {
				t.Fatalf("PostgreSQL rejected actual ltree array GiST Dump: %v\n%s", err, emitted)
			}
			laGiSTControlsCheck(t, p, pg, conn, run, false)
			run(fixture.Exec("INSERT INTO la_controls.la VALUES (90, '{Top.Z}')", 1))
			laGiSTControlsCheck(t, p, pg, conn, run, true)
		})
	}
}

func laGiSTControlsSetup(run func(fixture.Step)) {
	for _, s := range []fixture.Step{
		fixture.Exec("CREATE SCHEMA la_provider", 0),
		fixture.Exec("CREATE SCHEMA la_controls", 0),
		fixture.Exec("CREATE EXTENSION ltree WITH SCHEMA la_provider", 0),
		fixture.Exec(laGiSTControlsPath, 0),
		fixture.Exec("CREATE TABLE la_controls.la(id integer NOT NULL, v la_provider.ltree[])", 0),
		fixture.Exec(strings.Replace(laGiSTCommonInsert, "INTO la ", "INTO la_controls.la ", 1), 7),
		fixture.Exec("CREATE INDEX la_def ON la_controls.la USING gist(v)", 0),
		fixture.Exec("CREATE INDEX la_sig ON la_controls.la USING gist(v la_provider.gist__ltree_ops(siglen=3))", 0),
		fixture.Exec("ALTER OPERATOR CLASS la_provider.gist__ltree_ops USING gist RENAME TO la_saved_ops", 0),
		fixture.Exec("ALTER OPERATOR FAMILY la_provider.gist__ltree_ops USING gist RENAME TO la_saved_family", 0),
	} {
		run(s)
	}
}

func laGiSTControlsRows(with90 bool) [][]any {
	rows := [][]any{
		{int64(1), "[0:2]={Top.Z,Top.A,Top.Z}"},
		{int64(2), "{Z.Top,A.Top}"},
		{int64(3), "{Top.Z,Z.Top}"},
		{int64(4), "{}"},
		{int64(5), nil},
		{int64(6), "{Other}"},
		{int64(7), "[0:2]={Top.Z,Top.A,Top.Z}"},
	}
	if with90 {
		rows = append(rows, []any{int64(90), "{Top.Z}"})
	}
	return rows
}

func laGiSTControlsHitsStep(with90 bool) fixture.Step {
	ids := []int64{1, 3, 7}
	if with90 {
		ids = append(ids, 90)
	}
	return laGiSTIDsStep(laGiSTControlsHitsSQL, ids, "Top.Z")
}

func laGiSTControlsCheck(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn, run func(fixture.Step), with90 bool) {
	t.Helper()
	run(fixture.Exec(laGiSTControlsPath, 0))

	// Verify destination catalog associations: class, family, input, storage, shared decompressor, options.
	run(fixture.Select(`SELECT r.relname,k.opcname,f.opfname,k.opcdefault,
       k.opcintype='la_provider.ltree[]'::regtype::oid AS input_link,
       k.opckeytype='la_provider.ltree_gist'::regtype::oid AND a.atttypid=k.opckeytype AS storage_link,
       k.opcnamespace=e.extnamespace AND f.opfnamespace=e.extnamespace AS same_ns,
       EXISTS(SELECT 1 FROM pg_amproc ap JOIN pg_proc pr ON pr.oid=ap.amproc::oid
              JOIN pg_depend pd ON pd.classid=1255 AND pd.objid=pr.oid AND pd.refclassid=3079 AND pd.refobjid=e.oid AND pd.deptype='e'
              WHERE ap.amprocfamily=f.oid AND ap.amprocnum=4 AND pr.proname='ltree_decompress') AS shared_decompress,
       a.attoptions::text AS options
FROM pg_index i
JOIN pg_class r ON r.oid=i.indexrelid
JOIN pg_opclass k ON k.oid=i.indclass[0]
JOIN pg_opfamily f ON f.oid=k.opcfamily
JOIN pg_attribute a ON a.attrelid=r.oid AND a.attnum=1
JOIN pg_depend kd ON kd.classid=2616 AND kd.objid=k.oid AND kd.refclassid=3079 AND kd.deptype='e'
JOIN pg_extension e ON e.oid=kd.refobjid AND e.extname='ltree'
WHERE i.indrelid='la_controls.la'::regclass::oid
ORDER BY r.relname`,
		[]string{"relname", "opcname", "opfname", "opcdefault", "input_link", "storage_link", "same_ns", "shared_decompress", "options"},
		[]string{"NAME", "NAME", "NAME", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "TEXT"},
		[][]any{
			{"la_def", "la_saved_ops", "la_saved_family", true, true, true, true, true, nil},
			{"la_sig", "la_saved_ops", "la_saved_family", true, true, true, true, true, "{siglen=3}"},
		}))

	run(fixture.Select(`SELECT pg_get_indexdef('la_controls.la_def'::regclass) AS def_plain,
       pg_get_indexdef('la_controls.la_sig'::regclass) AS def_sig`,
		[]string{"def_plain", "def_sig"}, []string{"TEXT", "TEXT"},
		[][]any{{
			"CREATE INDEX la_def ON la_controls.la USING gist (v)",
			"CREATE INDEX la_sig ON la_controls.la USING gist (v la_saved_ops (siglen='3'))",
		}}))

	data := laGiSTCustomSelect(b, laGiSTControlsDataSQL, []string{"id", "v"}, []string{"INT4", "_LTREE"}, laGiSTControlsRows(with90))
	classRoutes(t, p, b, conn, data)
	run(fixture.Prepared(laGiSTControlsHitsStep(with90)))
}

func laGiSTControlsDump(t *testing.T, p *fixture.Pair) string {
	t.Helper()
	var buf bytes.Buffer
	if err := stuntgres.Dump(p.Ctx, p.Native, &buf); err != nil {
		t.Fatal("Dump:", err)
	}
	return buf.String()
}

func laGiSTControlsNative(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn, run func(fixture.Step), held fixture.HeldStatement) string {
	t.Helper()
	emitted := laGiSTControlsDump(t, p)

	extPos := strings.Index(emitted, "CREATE EXTENSION")
	tblPos := strings.Index(emitted, "CREATE TABLE")
	idxPos := strings.Index(emitted, "CREATE INDEX")
	if extPos < 0 || tblPos <= extPos || idxPos <= tblPos {
		t.Fatalf("Dump ordering invalid (ext=%d tbl=%d idx=%d):\n%s", extPos, tblPos, idxPos, emitted)
	}
	if !strings.Contains(emitted, "la_saved_ops") || !strings.Contains(emitted, "siglen='3'") {
		t.Fatalf("Dump missing renamed opclass or siglen option:\n%s", emitted)
	}
	for line := range strings.SplitSeq(emitted, "\n") {
		if strings.HasPrefix(line, "CREATE TYPE ") || strings.HasPrefix(line, "CREATE FUNCTION ") ||
			strings.HasPrefix(line, "CREATE OPERATOR ") ||
			(strings.HasPrefix(line, "ALTER OPERATOR FAMILY ") && strings.Contains(line, " ADD ")) {
			t.Fatalf("extension-owned object emitted standalone: %s", line)
		}
	}

	// Open pending cursor before Reset/Restore on same engine.
	pendingStep := laGiSTCustomSelect(b, laGiSTControlsDataSQL, []string{"id", "v"}, []string{"INT4", "_LTREE"}, laGiSTControlsRows(false))
	pending, err := conn.QueryContext(p.Ctx, laGiSTControlsDataSQL)
	if err != nil {
		t.Fatal(err)
	}
	defer pending.Close()

	if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
		t.Fatal("Reset:", err)
	}
	run(fixture.Select("SELECT extname FROM pg_extension WHERE extname='ltree'", []string{"extname"}, []string{"NAME"}, nil))
	if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(emitted)); err != nil {
		t.Fatal("same-engine Restore:", err)
	}
	laGiSTControlsCheck(t, p, b, conn, run, false)
	fixture.RunStep(t, p.Ctx, held, b.Recorder, laGiSTControlsHitsStep(false))
	laGiSTConsumeCursor(t, b, pending, pendingStep)
	sourceDump := laGiSTControlsDump(t, p)

	// Independent target Driver with perturbed allocation.
	target := fixture.NewFixture(t, false, true)
	dest := target.Backends()[0]
	dconn, drun := classConn(t, target, dest)
	drun(fixture.Exec("CREATE SCHEMA prior_la_schema", 0))
	drun(fixture.Exec("CREATE TABLE prior_la_schema.incumbent(id integer, note text)", 0))
	if err := stuntgres.Restore(target.Ctx, target.Native, strings.NewReader(emitted)); err != nil {
		t.Fatal("target Restore:", err)
	}
	drun(fixture.Select("SELECT nspname FROM pg_namespace WHERE nspname='prior_la_schema'", []string{"nspname"}, []string{"NAME"}, nil))
	laGiSTControlsCheck(t, target, dest, dconn, drun, false)
	destHeld := classHeld(t, target, dconn, laGiSTControlsHitsSQL)
	fixture.RunStep(t, target.Ctx, destHeld, dest.Recorder, laGiSTControlsHitsStep(false))

	// Failed staged Restore with late invalid array row preserves incumbent root and dump.
	targetDump := laGiSTControlsDump(t, target)
	want22004 := fixture.ControlsReferenceDiagnostic("22004", "array must not contain nulls")
	fixture.AssertDiagnostic(t,
		stuntgres.Restore(target.Ctx, target.Native, strings.NewReader(emitted+"\n"+laGiSTControlsLateBad+";\n")),
		&want22004)
	if laGiSTControlsDump(t, target) != targetDump {
		t.Fatal("failed staged Restore mutated destination Dump")
	}

	// Pre-canceled Restore returns ordinary context.Canceled and preserves destination.
	canceled, cancel := context.WithCancel(target.Ctx)
	cancel()
	if err := stuntgres.Restore(canceled, target.Native, strings.NewReader(emitted)); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled Restore = %v, want context.Canceled", err)
	}
	if laGiSTControlsDump(t, target) != targetDump {
		t.Fatal("pre-canceled Restore mutated destination Dump")
	}
	laGiSTControlsCheck(t, target, dest, dconn, drun, false)

	// Subsequent valid insert on target yields hits 1, 3, 7, 90; source stays unaffected.
	drun(fixture.Exec("INSERT INTO la_controls.la VALUES (90, '{Top.Z}')", 1))
	laGiSTControlsCheck(t, target, dest, dconn, drun, true)
	fixture.RunStep(t, target.Ctx, destHeld, dest.Recorder, laGiSTControlsHitsStep(true))
	if laGiSTControlsDump(t, p) != sourceDump {
		t.Fatal("target writes affected source Dump")
	}
	fixture.RunStep(t, p.Ctx, held, b.Recorder, laGiSTControlsHitsStep(false))
	return emitted
}
