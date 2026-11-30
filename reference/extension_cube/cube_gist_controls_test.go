package reference_test

import (
	"bytes"
	"database/sql"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

const (
	cubeGiSTControlPath = "SET search_path TO cube_idx,public"
	cubeGiSTControlData = "SELECT id,v FROM public.cube_gist_values ORDER BY id"
	cubeGiSTControlKNN  = "SELECT id,v <-> $1::text::cube_idx.cube AS score FROM public.cube_gist_values ORDER BY score NULLS LAST,id"
	cubeGiSTControlLate = "CREATE INDEX cube_gist_late_bad ON public.cube_gist_values USING gist(v cube_idx.gist_cube_ops(siglen=32));"
)

func cubeGiSTControlSetup(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	for _, step := range []fixture.Step{
		fixture.Exec("CREATE SCHEMA cube_idx", 0),
		fixture.Exec("CREATE EXTENSION cube SCHEMA cube_idx", 0),
		fixture.Exec(cubeGiSTControlPath, 0),
		fixture.Exec("CREATE TABLE public.cube_gist_values(id integer NOT NULL,v cube_idx.cube)", 0),
		fixture.Exec("CREATE INDEX cube_gist_values_explicit_i ON public.cube_gist_values USING gist(v cube_idx.gist_cube_ops) INCLUDE(id) WITH(buffering=off,fillfactor=80)", 0),
		fixture.Exec("INSERT INTO public.cube_gist_values VALUES (1,'(2,2),(-1,-1)'),(2,'(3,4)'),(3,'(0,5)'),(4,'(6)'),(5,'(8,4),(4,0)'),(6,NULL),(7,'(1,1),(0,0)'),(8,'(0,5)')", 8),
		fixture.Exec("CREATE INDEX cube_gist_values_i ON public.cube_gist_values USING gist(v)", 0),
	} {
		fixture.RunStep(t, p.Ctx, c, b.Recorder, step)
	}
}

func cubeGiSTControlTeardown(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("DROP TABLE IF EXISTS public.cube_gist_values", 0))
	fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("DROP SCHEMA IF EXISTS cube_idx CASCADE", 0))
}

func cubeGiSTControlDataRows(added bool) [][]any {
	rows := [][]any{
		{int64(1), "(2, 2),(-1, -1)"}, {int64(2), "(3, 4)"}, {int64(3), "(0, 5)"}, {int64(4), "(6)"},
		{int64(5), "(8, 4),(4, 0)"}, {int64(6), nil}, {int64(7), "(1, 1),(0, 0)"}, {int64(8), "(0, 5)"},
	}
	if added {
		rows = append(rows, []any{int64(10), "(1)"})
	}
	return rows
}

func cubeGiSTControlNearest(b fixture.Backend, added bool) fixture.Step {
	rows := [][]any{{int64(1), float64(0)}, {int64(7), float64(0)}}
	if added {
		rows = append(rows, []any{int64(10), float64(1)})
	}
	rows = append(rows, []any{int64(5), float64(4)}, []any{int64(2), float64(5)}, []any{int64(3), float64(5)},
		[]any{int64(8), float64(5)}, []any{int64(4), float64(6)}, []any{int64(6), nil})
	return cubeSpatialSelect(b, cubeGiSTControlKNN, []string{"id", "score"}, []string{"INT4", "FLOAT8"}, rows, "(0,0)")
}

const (
	cubeGiSTControlType   = "'cube_idx.cube'::regtype::oid"
	cubeGiSTControlSchema = "'cube_idx'::regnamespace::oid"
	cubeGiSTControlFamily = "(SELECT oid FROM pg_opfamily WHERE opfname='gist_cube_ops' AND opfmethod=783 AND opfnamespace=" + cubeGiSTControlSchema + ")"
	cubeGiSTControlClass  = "(SELECT oid FROM pg_opclass WHERE opcname='gist_cube_ops' AND opcmethod=783 AND opcnamespace=" + cubeGiSTControlSchema + ")"
)

func cubeGiSTControlCatalog(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	run := func(step fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, step) }
	run(fixture.Select(`SELECT r.relname,r.relam::integer AS method,k.oid=`+cubeGiSTControlClass+` AS class_identity,
		k.opcfamily=`+cubeGiSTControlFamily+` AS family_identity,k.opcintype=`+cubeGiSTControlType+` AS input_type,
		k.opcdefault,a.atttypid=k.opcintype AS key_type,a.attoptions::text AS key_options,r.reloptions::text AS options,
		pg_index_column_has_property(r.oid,1,'distance_orderable') AS distance,
		pg_index_column_has_property(r.oid,1,'returnable') AS returnable,
		pg_index_column_has_property(r.oid,1,'orderable') AS orderable
		FROM pg_index i JOIN pg_class r ON r.oid=i.indexrelid JOIN pg_opclass k ON k.oid=i.indclass[0]
		JOIN pg_attribute a ON a.attrelid=r.oid AND a.attnum=1
		WHERE i.indrelid='public.cube_gist_values'::regclass AND r.oid IN ('public.cube_gist_values_explicit_i'::regclass,'public.cube_gist_values_i'::regclass)
		ORDER BY r.relname`,
		[]string{"relname", "method", "class_identity", "family_identity", "input_type", "opcdefault", "key_type", "key_options", "options", "distance", "returnable", "orderable"},
		[]string{"NAME", "INT4", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "TEXT", "TEXT", "BOOL", "BOOL", "BOOL"},
		[][]any{
			{"cube_gist_values_explicit_i", int64(783), true, true, true, true, true, nil, "{buffering=off,fillfactor=80}", true, true, false},
			{"cube_gist_values_i", int64(783), true, true, true, true, true, nil, nil, true, true, false},
		}))
	cubeGiSTFamilyBindings(run, "cube_idx", cubeGiSTControlFamily, true)
}

func cubeGiSTFamilyBindings(run func(fixture.Step), schema, family string, overlap bool) {
	// Resolve the installed operands and member references in this catalog, not
	// against the source allocator's addresses or a deparsed default name.
	cube := schema + ".cube"
	cubeType := "'" + cube + "'::regtype::oid"
	operator, right, sort := "CASE amopstrategy", "CASE amopstrategy", "CASE amopstrategy"
	var strategies [][]any
	for _, tc := range []struct {
		num                          int
		op, rhs, purpose, sortFamily string
	}{
		{3, "&&", cube, "s", "0"}, {6, "=", cube, "s", "0"}, {7, "@>", cube, "s", "0"}, {8, "<@", cube, "s", "0"},
		{15, "~>", "integer", "o", "1970"}, {16, "<#>", cube, "o", "1970"},
		{17, "<->", cube, "o", "1970"}, {18, "<=>", cube, "o", "1970"},
	} {
		if tc.num == 3 && !overlap {
			continue
		}
		when := " WHEN " + strconv.Itoa(tc.num) + " THEN "
		operator += when + "'" + schema + "." + tc.op + "(" + cube + "," + tc.rhs + ")'::regoperator::oid"
		right += when + "'" + tc.rhs + "'::regtype::oid"
		sort += when + tc.sortFamily + "::oid"
		strategies = append(strategies, []any{int64(tc.num), tc.purpose, true, true, true, true, true})
	}
	run(fixture.Select("SELECT amopstrategy,amoppurpose,amopopr=("+operator+" END) AS member,amoplefttype="+cubeType+
		" AS lhs,amoprighttype=("+right+" END) AS rhs,amopsortfamily=("+sort+" END) AS sort_family,amopmethod=783 AS method"+
		" FROM pg_amop WHERE amopfamily="+family+" ORDER BY amopstrategy",
		[]string{"amopstrategy", "amoppurpose", "member", "lhs", "rhs", "sort_family", "method"},
		[]string{"INT2", "CHAR", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL"}, strategies))

	procedure := "CASE amprocnum"
	var supports [][]any
	for _, tc := range []struct {
		num int
		sig string
	}{
		{1, "g_cube_consistent(internal," + cube + ",smallint,oid,internal)"}, {2, "g_cube_union(internal,internal)"},
		{5, "g_cube_penalty(internal,internal,internal)"}, {6, "g_cube_picksplit(internal,internal)"},
		{7, "g_cube_same(" + cube + "," + cube + ",internal)"}, {8, "g_cube_distance(internal," + cube + ",smallint,oid,internal)"},
	} {
		procedure += " WHEN " + strconv.Itoa(tc.num) + " THEN '" + schema + "." + tc.sig + "'::regprocedure::oid"
		supports = append(supports, []any{int64(tc.num), true, true, true})
	}
	run(fixture.Select("SELECT amprocnum,amproc::oid=("+procedure+" END) AS member,amproclefttype="+cubeType+
		" AS lhs,amprocrighttype="+cubeType+" AS rhs FROM pg_amproc WHERE amprocfamily="+family+" ORDER BY amprocnum",
		[]string{"amprocnum", "member", "lhs", "rhs"}, []string{"INT2", "BOOL", "BOOL", "BOOL"}, supports))
}

func cubeGiSTControlChecks(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, added bool) {
	t.Helper()
	fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(cubeGiSTControlPath, 0))
	cubeGiSTControlCatalog(t, p, b, c)
	data := fixture.CubeSelect(b, cubeGiSTControlData, []string{"id", "v"}, cubeGiSTControlDataRows(added))
	data.CheckMetadata = func(t *testing.T, rows *sql.Rows) { cubeMetadata(t, b.PG, rows, data.Columns, []bool{false, true}) }
	cubeSpatialBoth(t, p, b, c, data)
	cubeSpatialBoth(t, p, b, c, cubeGiSTControlNearest(b, added))
}

func cubeGiSTControlHold(t *testing.T, p *fixture.Pair, c *sql.Conn) fixture.HeldStatement {
	t.Helper()
	s, err := c.PrepareContext(p.Ctx, cubeGiSTControlKNN)
	if err != nil {
		t.Fatal(err)
	}
	return fixture.HeldStatement{Executor: c, Statement: s, SQL: cubeGiSTControlKNN}
}

func cubeGiSTControlHeldCheck(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	held := cubeGiSTControlHold(t, p, c)
	defer held.Statement.Close()
	fixture.RunStep(t, p.Ctx, held, b.Recorder, cubeGiSTControlNearest(b, false))
}

func cubeGiSTControlPending(t *testing.T, p *fixture.Pair, c *sql.Conn) (*sql.Rows, []*sql.ColumnType) {
	t.Helper()
	rows, err := c.QueryContext(p.Ctx, cubeGiSTControlData)
	if err != nil {
		t.Fatal(err)
	}
	cols, err := rows.ColumnTypes()
	if err != nil {
		rows.Close()
		t.Fatal(err)
	}
	return rows, cols
}

func cubeGiSTControlDump(t *testing.T, p *fixture.Pair) string {
	t.Helper()
	var dump bytes.Buffer
	if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
		t.Fatal("cube GiST Dump:", err)
	}
	return dump.String()
}

func cubeGiSTControlIDs(t *testing.T, p *fixture.Pair, c *sql.Conn) map[string]int64 {
	t.Helper()
	ids := make(map[string]int64, 6)
	for _, tc := range []struct{ name, expr string }{
		{"type", cubeGiSTControlType}, {"class", cubeGiSTControlClass}, {"family", cubeGiSTControlFamily},
		{"table", "'public.cube_gist_values'::regclass::oid"},
		{"explicit index", "'public.cube_gist_values_explicit_i'::regclass::oid"},
		{"implicit index", "'public.cube_gist_values_i'::regclass::oid"},
	} {
		var id int64
		if err := c.QueryRowContext(p.Ctx, "SELECT ("+tc.expr+")::bigint").Scan(&id); err != nil || id <= 0 {
			t.Fatalf("cube GiST %s identity: %d (%v)", tc.name, id, err)
		}
		ids[tc.name] = id
	}
	return ids
}

func cubeGiSTControlNoLateIndex(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select("SELECT relname FROM pg_class WHERE relnamespace='public'::regnamespace AND relname='cube_gist_late_bad'",
		[]string{"relname"}, []string{"NAME"}, nil))
}

func cubeGiSTControlLateDiagnostic() fixture.Diagnostic {
	return fixture.ControlsReferenceDiagnostic("22023", "operator class cube_idx.gist_cube_ops has no options")
}

func cubeGiSTControlNative(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, emitted string) {
	t.Helper()
	ext, table, index := strings.Index(emitted, "CREATE EXTENSION"), strings.Index(emitted, "CREATE TABLE"), strings.Index(emitted, "CREATE INDEX")
	if ext < 0 || table <= ext || index <= table {
		t.Fatal("cube extension must precede its table and GiST consumers in Dump")
	}
	for _, ddl := range []string{"CREATE TYPE", "CREATE FUNCTION", "CREATE OPERATOR"} {
		if strings.Contains(emitted, ddl) {
			t.Fatalf("stock cube member emitted as %s", ddl)
		}
	}
	for line := range strings.SplitSeq(emitted, "\n") {
		// Replay may relocate declarations, but it must not re-add stock members.
		if strings.HasPrefix(line, "ALTER OPERATOR FAMILY ") && strings.Contains(line, " ADD ") {
			t.Fatalf("stock cube family member emitted twice: %s", line)
		}
	}
	sourceIDs := cubeGiSTControlIDs(t, p, c)
	held := cubeGiSTControlHold(t, p, c)
	defer held.Statement.Close()
	fixture.RunStep(t, p.Ctx, held, b.Recorder, cubeGiSTControlNearest(b, false))
	nominal := cubeGiSTControlNearest(b, false)
	nominal.Query = strings.Replace(nominal.Query, "$1::text::", "$1::", 1)
	stale := cubeCoordinateHeld(t, p, c, nominal.Query)
	fixture.RunStep(t, p.Ctx, stale, b.Recorder, nominal)
	retained, cols := cubeGiSTControlPending(t, p, c)
	defer retained.Close()
	cubeColumnMetadata(t, false, cols, []string{"id", "v"}, []bool{false, true})
	if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
		t.Fatal("cube GiST Reset:", err)
	}
	fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select("SELECT extname FROM pg_extension WHERE extname='cube'", []string{"extname"}, []string{"NAME"}, nil))
	if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(emitted)); err != nil {
		t.Fatal("cube GiST same-driver Restore:", err)
	}
	cubeGiSTControlChecks(t, p, b, c, false)
	fixture.RunStep(t, p.Ctx, held, b.Recorder, cubeGiSTControlNearest(b, false))
	// A builtin parameter survives relinking; an old nominal parameter must
	// not be silently rebound to the newly installed cube type.
	replaced := fixture.ErrorDiagnostic(nominal.Query,
		fixture.ControlsReferenceDiagnostic("0A000", "cached plan must not change parameter type"), "(0,0)")
	replaced.SelectRows, replaced.ErrorStage = true, "execute"
	fixture.RunStep(t, p.Ctx, stale, b.Recorder, replaced)
	fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Prepared(nominal))
	cubeConsumeRetained(t, retained, cubeGiSTControlDataRows(false))
	cubeColumnMetadata(t, false, cols, []string{"id", "v"}, []bool{false, true})
	sourceBefore := cubeGiSTControlDump(t, p)
	sourceRestoredIDs := cubeGiSTControlIDs(t, p, c)

	target := fixture.NewFixture(t, false, true)
	destination := target.Backends()[0]
	dc, err := destination.DB.Conn(target.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer dc.Close()
	collided := map[string]int64{"type": sourceIDs["type"], "class": sourceIDs["class"], "family": sourceIDs["family"]}
	temp := fixture.CubeComparisonForceCollisions(t, target, dc, collided)
	if err := stuntgres.Restore(target.Ctx, target.Native, strings.NewReader(emitted)); err != nil {
		t.Fatal("cube GiST fresh-driver Restore:", err)
	}
	cubeGiSTControlChecks(t, target, destination, dc, false)
	mapped := cubeGiSTControlIDs(t, target, dc)
	for name, id := range collided {
		if mapped[name] == id {
			t.Fatalf("cube GiST %s did not remint around retained TEMP identity %d", name, id)
		}
	}
	checkTemp := func() {
		if got := fixture.CubeComparisonTemporaryIDs(t, target, dc); !reflect.DeepEqual(got, temp) {
			t.Fatalf("retained TEMP identities changed: %v want %v", got, temp)
		}
		fixture.RunStep(t, target.Ctx, dc, destination.Recorder, fixture.Select("SELECT v FROM pg_temp.cube_compare_retained_0", []string{"v"}, []string{"INT4"}, [][]any{{int64(73)}}))
	}
	checkTemp()
	destinationHeld := cubeGiSTControlHold(t, target, dc)
	defer destinationHeld.Statement.Close()
	fixture.RunStep(t, target.Ctx, destinationHeld, destination.Recorder, cubeGiSTControlNearest(destination, false))
	fixture.RunStep(t, target.Ctx, dc, destination.Recorder, fixture.Exec("INSERT INTO public.cube_gist_values VALUES (10,'(1)')", 1))
	fixture.RunStep(t, target.Ctx, destinationHeld, destination.Recorder, cubeGiSTControlNearest(destination, true))
	fixture.RunStep(t, p.Ctx, held, b.Recorder, cubeGiSTControlNearest(b, false))
	if got := cubeGiSTControlIDs(t, p, c); !reflect.DeepEqual(got, sourceRestoredIDs) || cubeGiSTControlDump(t, p) != sourceBefore {
		t.Fatalf("destination write changed the source catalog or dump: identities %v want %v", got, sourceRestoredIDs)
	}

	old, oldCols := cubeGiSTControlPending(t, target, dc)
	defer old.Close()
	cubeColumnMetadata(t, false, oldCols, []string{"id", "v"}, []bool{false, true})
	before := cubeGiSTControlDump(t, target)
	want := cubeGiSTControlLateDiagnostic()
	fixture.AssertDiagnostic(t, stuntgres.Restore(target.Ctx, target.Native, strings.NewReader(emitted+"\n"+cubeGiSTControlLate)), &want)
	if cubeGiSTControlDump(t, target) != before {
		t.Fatal("late failed Restore changed destination Dump bytes")
	}
	if got := cubeGiSTControlIDs(t, target, dc); !reflect.DeepEqual(got, mapped) {
		t.Fatalf("late failed Restore changed destination identities: %v want %v", got, mapped)
	}
	cubeGiSTControlNoLateIndex(t, target, destination, dc)
	cubeGiSTControlChecks(t, target, destination, dc, true)
	fixture.RunStep(t, target.Ctx, destinationHeld, destination.Recorder, cubeGiSTControlNearest(destination, true))
	checkTemp()
	cubeConsumeRetained(t, old, cubeGiSTControlDataRows(true))
	cubeColumnMetadata(t, false, oldCols, []string{"id", "v"}, []bool{false, true})
}

func TestReferenceCubeGiSTControls(t *testing.T) {
	fixture.SchemaReferenceCleanup(t, "cube_idx")
	var emitted string
	cubeScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		cubeGiSTControlSetup(t, p, b, c)
		cubeGiSTControlChecks(t, p, b, c, false)
		if !b.PG {
			emitted = cubeGiSTControlDump(t, p)
			cubeGiSTControlNative(t, p, b, c, emitted)
			return
		}
		cubeGiSTControlHeldCheck(t, p, b, c)
		cubeGiSTControlTeardown(t, p, b, c)
		cubeGiSTControlSetup(t, p, b, c)
		cubeGiSTControlChecks(t, p, b, c, false)
		cubeGiSTControlHeldCheck(t, p, b, c)
		cubeError(t, p, b, c, cubeGiSTControlLate, false, false, false, cubeGiSTControlLateDiagnostic())
		cubeGiSTControlNoLateIndex(t, p, b, c)
		cubeGiSTControlTeardown(t, p, b, c)
	})
	if *fixture.Mode {
		// The postgres leaf above is independent of native feature admission.
		// This phase always executes real emitted SQL, even if selected on its own.
		t.Run("emitted-replay", func(t *testing.T) {
			p := fixture.NewScenario(t)
			backends := p.Backends()
			if emitted == "" {
				memory := backends[0]
				c, err := memory.DB.Conn(p.Ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer c.Close()
				cubeGiSTControlSetup(t, p, memory, c)
				emitted = cubeGiSTControlDump(t, p)
			}
			pg := backends[1]
			c, err := pg.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			cubeGiSTControlTeardown(t, p, pg, c)
			if _, err := c.ExecContext(p.Ctx, emitted); err != nil {
				t.Fatal("PostgreSQL rejected actual cube GiST Dump:", err)
			}
			cubeGiSTControlChecks(t, p, pg, c, false)
			cubeGiSTControlHeldCheck(t, p, pg, c)
			cubeGiSTControlTeardown(t, p, pg, c)
		})
	}
}
