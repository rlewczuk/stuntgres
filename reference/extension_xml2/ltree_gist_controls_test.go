package reference_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

const (
	ltreeGiSTControlsPath = "SET search_path TO ltgi_ctl,public"
	ltreeGiSTControlsData = "SELECT id,p,opaque IS NULL AS opaque_null,a::text AS a FROM public.ltree_gist_ctl ORDER BY id"
	ltreeGiSTControlsHits = "SELECT id FROM public.ltree_gist_ctl WHERE p ~ $1::text::ltgi_ctl.lquery ORDER BY id"
	ltreeGiSTControlsLate = "CREATE INDEX ltree_gist_ctl_bad ON public.ltree_gist_ctl USING gist(p ltgi_ctl.gist_ltree_ops(siglen=5))"
)

func TestReferenceLtreeGiSTControls(t *testing.T) {
	fixture.QuickModeParallel(t)
	fixture.SchemaReferenceCleanup(t, "ltgi_ctl", "__stuntgres_install_0", "__stuntgres_array_identity", "__stuntgres_array_identity_0", "__stuntgres_array_identity_1", "__stuntgres_array_identity_2")
	p := fixture.NewScenario(t)
	var emitted string
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c := ltreeGiSTControlsConn(t, p, b)
			defer c.Close()
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
			ltreeGiSTControlsSetup(run)
			ltreeGiSTControlsCheck(b, run, false)
			if b.PG {
				held := ltreeGiSTControlsHeld(t, p, c)
				defer held.Statement.Close()
				fixture.RunStep(t, p.Ctx, held, b.Recorder, ltreeGiSTControlsHitsStep(false))
				run(fixture.ErrorDiagnostic(ltreeGiSTControlsLate, ltreeGiSTControlsLateDiagnostic()))
				ltreeGiSTControlsNoLate(run)
				ltreeGiSTControlsCheck(b, run, false)
				fixture.RunStep(t, p.Ctx, held, b.Recorder, ltreeGiSTControlsHitsStep(false))
			} else {
				emitted = ltreeGiSTControlsNative(t, p, b, c, run)
			}
		})
	}
	if *fixture.Mode {
		// The postgres leaf can run before native admission exists. This
		// separate leaf replays only real, unmodified native Dump output.
		t.Run("emitted-replay", func(t *testing.T) {
			fixture.SchemaReferenceCleanup(t, "ltgi_ctl")
			p := fixture.NewScenario(t)
			memory, pg := p.Backends()[0], p.Backends()[1]
			if emitted == "" {
				c := ltreeGiSTControlsConn(t, p, memory)
				defer c.Close()
				ltreeGiSTControlsSetup(func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, memory.Recorder, s) })
				emitted = ltreeGiSTControlsDump(t, p)
			}
			c := ltreeGiSTControlsConn(t, p, pg)
			defer c.Close()
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, pg.Recorder, s) }
			run(fixture.Exec("DROP SCHEMA IF EXISTS ltgi_ctl CASCADE", 0))
			if _, err := c.ExecContext(p.Ctx, emitted); err != nil {
				t.Fatal("PostgreSQL rejected actual ltree Dump:", err)
			}
			ltreeGiSTControlsCheck(pg, run, false)
			run(fixture.Exec("INSERT INTO public.ltree_gist_ctl(id,p) VALUES (6,'Top.leaf5.Child')", 1))
			ltreeGiSTControlsCheck(pg, run, true)
		})
	}
	for _, tc := range []struct {
		name, file string
		dropped    bool
	}{
		{"predecessor", "testdata/ltree-before-gist.sql", false},
		{"predecessor-dropped", "testdata/ltree-before-gist-dropped.sql", true},
	} {
		t.Run(tc.name, func(t *testing.T) { ltreeGiSTControlsPredecessor(t, tc.file, tc.dropped) })
	}
	t.Run("predecessor-retired", func(t *testing.T) {
		ltreeGiSTControlsRetiredPredecessor(t, "testdata/ltree-before-gist-retired.sql")
	})
}

func ltreeGiSTControlsConn(t *testing.T, p *fixture.Pair, b fixture.Backend) *sql.Conn {
	t.Helper()
	c, err := b.DB.Conn(p.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func ltreeGiSTControlsSetup(run func(fixture.Step)) {
	for _, s := range []fixture.Step{
		fixture.Exec("CREATE SCHEMA ltgi_ctl", 0),
		fixture.Exec("CREATE EXTENSION ltree WITH SCHEMA ltgi_ctl", 0),
		fixture.Exec(ltreeGiSTControlsPath, 0),
		fixture.Exec("CREATE TABLE public.ltree_gist_ctl(id integer,p ltgi_ctl.ltree,opaque ltgi_ctl.ltree_gist,a ltgi_ctl.ltree_gist[])", 0),
		fixture.Exec(`INSERT INTO public.ltree_gist_ctl VALUES
			(1,'Top.leaf5.Child',NULL,'{}'),(2,'Top.leaf10.Child',NULL,'{NULL}'),
			(3,'Top.leaf5.Child',NULL,NULL),(4,NULL,NULL,NULL),(5,'',NULL,'{}')`, 5),
		fixture.Exec("CREATE INDEX ltree_gist_ctl_g ON public.ltree_gist_ctl USING gist(p ltgi_ctl.gist_ltree_ops(siglen=4))", 0),
	} {
		run(s)
	}
}

func ltreeGiSTControlsClass(run func(fixture.Step), table, schema string, want [][]any) {
	// Follow the key's live class to the current family and extension, and
	// compare the key's stored type to both the class and installed type.
	run(fixture.Select(`SELECT am.amname,k.opcname,f.opfname,k.opcdefault,
		k.opcintype='`+schema+`.ltree'::regtype::oid AS input_type,
		k.opcnamespace='`+schema+`'::regnamespace::oid AND k.opcnamespace=e.extnamespace AND f.opfnamespace=e.extnamespace
		AND f.opfmethod=am.oid AND k.opcmethod=am.oid AS bound_family,
		CASE am.amname
		WHEN 'gist' THEN a.atttypid=k.opckeytype AND k.opckeytype='`+schema+`.ltree_gist'::regtype::oid
		WHEN 'hash' THEN a.atttypid='int4'::regtype::oid AND k.opckeytype=0
		ELSE a.atttypid=k.opcintype AND k.opckeytype=0 END AS storage_type,
		a.attoptions::text AS key_options
		FROM pg_index i JOIN pg_class r ON r.oid=i.indexrelid JOIN pg_am am ON am.oid=r.relam
		JOIN pg_opclass k ON k.oid=i.indclass[0] JOIN pg_opfamily f ON f.oid=k.opcfamily
		JOIN pg_attribute a ON a.attrelid=r.oid AND a.attnum=1
		JOIN pg_depend kd ON kd.classid='pg_opclass'::regclass::oid AND kd.objid=k.oid
		 AND kd.refclassid='pg_extension'::regclass::oid AND kd.deptype='e'
		JOIN pg_extension e ON e.oid=kd.refobjid AND e.extname='ltree'
		JOIN pg_depend fd ON fd.classid='pg_opfamily'::regclass::oid AND fd.objid=f.oid
		 AND fd.refclassid='pg_extension'::regclass::oid AND fd.refobjid=e.oid AND fd.deptype='e'
		WHERE i.indrelid='public.`+table+`'::regclass ORDER BY am.amname`,
		[]string{"amname", "opcname", "opfname", "opcdefault", "input_type", "bound_family", "storage_type", "key_options"},
		[]string{"NAME", "NAME", "NAME", "BOOL", "BOOL", "BOOL", "BOOL", "TEXT"}, want))
}

func ltreeGiSTControlsRows(added bool) [][]any {
	rows := [][]any{
		{int64(1), "Top.leaf5.Child", true, "{}"}, {int64(2), "Top.leaf10.Child", true, "{NULL}"},
		{int64(3), "Top.leaf5.Child", true, nil}, {int64(4), nil, true, nil}, {int64(5), "", true, "{}"},
	}
	if added {
		rows = append(rows, []any{int64(6), "Top.leaf5.Child", true, nil})
	}
	return rows
}

func ltreeGiSTControlsHitsStep(added bool) fixture.Step {
	rows := [][]any{{int64(1)}, {int64(3)}}
	if added {
		rows = append(rows, []any{int64(6)})
	}
	return fixture.Select(ltreeGiSTControlsHits, []string{"id"}, []string{"INT4"}, rows, "Top.leaf5.Child")
}

func ltreeGiSTControlsCheck(b fixture.Backend, run func(fixture.Step), added bool) {
	run(fixture.Exec(ltreeGiSTControlsPath, 0))
	ltreeGiSTControlsClass(run, "ltree_gist_ctl", "ltgi_ctl", [][]any{{"gist", "gist_ltree_ops", "gist_ltree_ops", true, true, true, true, "{siglen=4}"}})
	d := fixture.Select(ltreeGiSTControlsData, []string{"id", "p", "opaque_null", "a"},
		[]string{"INT4", ltreeGiSTControlsPathType(b), "BOOL", "TEXT"}, ltreeGiSTControlsRows(added))
	d.CheckRaw = ltreeGiSTControlsRawPath(b)
	run(d)
	run(fixture.Prepared(d))
	run(fixture.Prepared(ltreeGiSTControlsHitsStep(added)))
}

func ltreeGiSTControlsPathType(b fixture.Backend) string {
	if b.PG {
		return ""
	}
	return "LTREE"
}

func ltreeGiSTControlsRawPath(b fixture.Backend) func(*testing.T, int, int, any) bool {
	return func(t *testing.T, col, _ int, value any) bool {
		if col != 1 {
			return false
		}
		want := reflect.TypeFor[string]()
		if b.PG {
			want = reflect.TypeFor[[]byte]()
		}
		if value != nil && reflect.TypeOf(value) != want {
			t.Fatalf("raw ltree value = %T, want %v", value, want)
		}
		return true
	}
}

func ltreeGiSTControlsHeld(t *testing.T, p *fixture.Pair, c *sql.Conn) fixture.HeldStatement {
	t.Helper()
	s, err := c.PrepareContext(p.Ctx, ltreeGiSTControlsHits)
	if err != nil {
		t.Fatal(err)
	}
	return fixture.HeldStatement{Executor: c, Statement: s, SQL: ltreeGiSTControlsHits}
}

func ltreeGiSTControlsPending(t *testing.T, p *fixture.Pair, c *sql.Conn) *sql.Rows {
	t.Helper()
	rows, err := c.QueryContext(p.Ctx, ltreeGiSTControlsData)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func ltreeGiSTControlsConsume(t *testing.T, rows *sql.Rows, added bool) {
	t.Helper()
	cols, err := rows.ColumnTypes()
	if err != nil || len(cols) != 4 {
		t.Fatalf("retained ColumnTypes: %v (%v)", cols, err)
	}
	for i, name := range []string{"id", "p", "opaque_null", "a"} {
		typ := []string{"INT4", "LTREE", "BOOL", "TEXT"}[i]
		scan := []reflect.Type{reflect.TypeFor[int64](), reflect.TypeFor[string](), reflect.TypeFor[bool](), reflect.TypeFor[string]()}[i]
		if col := cols[i]; col.Name() != name || col.DatabaseTypeName() != typ || col.ScanType() != scan {
			t.Fatalf("retained column %d: %s/%s/%v, want %s/%s/%v", i, col.Name(), col.DatabaseTypeName(), col.ScanType(), name, typ, scan)
		}
	}
	for _, want := range ltreeGiSTControlsRows(added) {
		if !rows.Next() {
			t.Fatal("missing retained row:", rows.Err())
		}
		got := make([]any, 4)
		if err := rows.Scan(&got[0], &got[1], &got[2], &got[3]); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("retained row %v, want %v (%v)", got, want, err)
		}
	}
	if rows.Next() || rows.Err() != nil {
		t.Fatal("retained rows EOF:", rows.Err())
	}
}

func ltreeGiSTControlsDump(t *testing.T, p *fixture.Pair) string {
	t.Helper()
	var buf bytes.Buffer
	if err := stuntgres.Dump(p.Ctx, p.Native, &buf); err != nil {
		t.Fatal("ltree Dump:", err)
	}
	return buf.String()
}

func ltreeGiSTControlsLateDiagnostic() fixture.Diagnostic {
	return fixture.ControlsReferenceDiagnostic("22023", "siglen value must be a multiple of 4")
}

func ltreeGiSTControlsNoLate(run func(fixture.Step)) {
	run(fixture.Select("SELECT relname FROM pg_class WHERE relnamespace='public'::regnamespace AND relname='ltree_gist_ctl_bad'",
		[]string{"relname"}, []string{"NAME"}, nil))
}

func ltreeGiSTControlsNative(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, run func(fixture.Step)) string {
	t.Helper()
	emitted := ltreeGiSTControlsDump(t, p)
	x, table, index := strings.Index(emitted, "CREATE EXTENSION"), strings.Index(emitted, "CREATE TABLE"), strings.Index(emitted, "CREATE INDEX")
	if x < 0 || table <= x || index <= table {
		t.Fatal("Dump did not place ltree installation before its table and GiST index")
	}
	for line := range strings.SplitSeq(emitted, "\n") {
		if strings.HasPrefix(line, "CREATE TYPE ") || strings.HasPrefix(line, "CREATE FUNCTION ") || strings.HasPrefix(line, "CREATE OPERATOR ") ||
			strings.HasPrefix(line, "ALTER OPERATOR FAMILY ") && strings.Contains(line, " ADD ") {
			t.Fatalf("stock ltree declaration emitted independently: %s", line)
		}
	}
	tx, err := c.BeginTx(p.Ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	fixture.RunStep(t, p.Ctx, tx, b.Recorder, fixture.Exec("INSERT INTO public.ltree_gist_ctl(id,p) VALUES (6,'Top.leaf5.Child')", 1))
	fixture.RunStep(t, p.Ctx, tx, b.Recorder, fixture.Prepared(ltreeGiSTControlsHitsStep(true)))
	if ltreeGiSTControlsDump(t, p) != emitted {
		t.Fatal("Dump included uncommitted GiST source data")
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}

	held := ltreeGiSTControlsHeld(t, p, c)
	defer held.Statement.Close()
	fixture.RunStep(t, p.Ctx, held, b.Recorder, ltreeGiSTControlsHitsStep(false))
	pending := ltreeGiSTControlsPending(t, p, c)
	defer pending.Close()
	if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
		t.Fatal("ltree Reset:", err)
	}
	run(fixture.Select("SELECT extname FROM pg_extension WHERE extname='ltree'", []string{"extname"}, []string{"NAME"}, nil))
	if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(emitted)); err != nil {
		t.Fatal("same-driver ltree Restore:", err)
	}
	ltreeGiSTControlsCheck(b, run, false)
	fixture.RunStep(t, p.Ctx, held, b.Recorder, ltreeGiSTControlsHitsStep(false))
	ltreeGiSTControlsConsume(t, pending, false)
	source := ltreeGiSTControlsDump(t, p)

	target := fixture.NewFixture(t, false, true)
	dest := target.Backends()[0]
	d := ltreeGiSTControlsConn(t, target, dest)
	defer d.Close()
	drun := func(s fixture.Step) { fixture.RunStep(t, target.Ctx, d, dest.Recorder, s) }
	drun(fixture.Exec("CREATE TABLE prior_ltree_target(id integer)", 0))
	if err := stuntgres.Restore(target.Ctx, target.Native, strings.NewReader(emitted)); err != nil {
		t.Fatal("fresh-driver ltree Restore:", err)
	}
	drun(fixture.Select("SELECT relname FROM pg_class WHERE relname='prior_ltree_target'", []string{"relname"}, []string{"NAME"}, nil))
	ltreeGiSTControlsCheck(dest, drun, false)
	destHeld := ltreeGiSTControlsHeld(t, target, d)
	defer destHeld.Statement.Close()
	fixture.RunStep(t, target.Ctx, destHeld, dest.Recorder, ltreeGiSTControlsHitsStep(false))
	drun(fixture.Exec("INSERT INTO public.ltree_gist_ctl(id,p) VALUES (6,'Top.leaf5.Child')", 1))
	ltreeGiSTControlsCheck(dest, drun, true)
	fixture.RunStep(t, target.Ctx, destHeld, dest.Recorder, ltreeGiSTControlsHitsStep(true))
	if ltreeGiSTControlsDump(t, p) != source {
		t.Fatal("destination writes changed the source Dump")
	}
	fixture.RunStep(t, p.Ctx, held, b.Recorder, ltreeGiSTControlsHitsStep(false))

	old := ltreeGiSTControlsPending(t, target, d)
	defer old.Close()
	dump := ltreeGiSTControlsDump(t, target)
	want := ltreeGiSTControlsLateDiagnostic()
	fixture.AssertDiagnostic(t, stuntgres.Restore(target.Ctx, target.Native, strings.NewReader(emitted+"\n"+ltreeGiSTControlsLate+";\n")), &want)
	if ltreeGiSTControlsDump(t, target) != dump {
		t.Fatal("late failed Restore changed the destination Dump")
	}
	canceled, cancel := context.WithCancel(target.Ctx)
	cancel()
	if err := stuntgres.Restore(canceled, target.Native, strings.NewReader(emitted)); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled Restore = %v, want ordinary context.Canceled", err)
	}
	if ltreeGiSTControlsDump(t, target) != dump {
		t.Fatal("pre-canceled Restore changed the destination Dump")
	}
	ltreeGiSTControlsCheck(dest, drun, true)
	fixture.RunStep(t, target.Ctx, destHeld, dest.Recorder, ltreeGiSTControlsHitsStep(true))
	ltreeGiSTControlsNoLate(drun)
	ltreeGiSTControlsConsume(t, old, true)
	return emitted
}

// Both archives are unchanged native Dump output from the integration base
// f522c397b14d2cd5f24b5884a0fd7278b7a8343f, before scalar ltree GiST.
func ltreeGiSTControlsPredecessor(t *testing.T, file string, dropped bool) {
	t.Helper()
	fixture.SchemaReferenceCleanup(t, "ltgi_prior", "__stuntgres_install_0", "__stuntgres_array_identity", "__stuntgres_array_identity_0", "__stuntgres_array_identity_1")
	image, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c := ltreeGiSTControlsConn(t, p, b)
			defer c.Close()
			if b.PG {
				if _, err := c.ExecContext(p.Ctx, string(image)); err != nil {
					t.Fatal("PostgreSQL rejected actual predecessor Dump:", err)
				}
			} else if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(image)); err != nil {
				t.Fatal("native Restore rejected actual predecessor Dump:", err)
			}
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
			run(fixture.Exec("SET search_path TO ltgi_prior,public", 0))
			data := fixture.Select("SELECT id,p FROM public.ltree_gist_prior ORDER BY id", []string{"id", "p"},
				[]string{"INT4", ltreeGiSTControlsPathType(b)}, [][]any{{int64(1), "Top.A"}, {int64(2), "Top.B"}, {int64(3), nil}})
			data.CheckRaw = ltreeGiSTControlsRawPath(b)
			run(data)
			run(fixture.Prepared(data))
			classes := [][]any{{"btree", "ltree_ops", "ltree_ops", true, true, true, true, nil}, {"hash", "hash_ltree_ops", "hash_ltree_ops", true, true, true, true, nil}}
			ltreeGiSTControlsClass(run, "ltree_gist_prior", "ltgi_prior", classes)
			run(fixture.Select(`SELECT p.proname,pg_get_userbyid(p.proowner) AS owner FROM pg_proc p
				JOIN pg_depend d ON d.classid='pg_proc'::regclass::oid AND d.objid=p.oid AND d.deptype='e' AND d.refclassid='pg_extension'::regclass::oid
				JOIN pg_extension e ON e.oid=d.refobjid AND e.extname='ltree'
				WHERE p.pronamespace='ltgi_prior'::regnamespace AND p.proname IN ('hash_ltree','ltree_cmp') ORDER BY p.proname`,
				[]string{"proname", "owner"}, []string{"NAME", "NAME"}, [][]any{{"hash_ltree", "postgres"}, {"ltree_cmp", "postgres"}}))
			run(fixture.Exec("CREATE INDEX ltree_gist_prior_g ON public.ltree_gist_prior USING gist(p)", 0))
			classes = [][]any{classes[0], {"gist", "gist_ltree_ops", "gist_ltree_ops", true, true, true, true, nil}, classes[1]}
			ltreeGiSTControlsClass(run, "ltree_gist_prior", "ltgi_prior", classes)
			var reverse [][]any
			if !dropped {
				reverse = [][]any{{"~"}}
			}
			run(fixture.Select(`SELECT oprname FROM pg_operator WHERE oprnamespace='ltgi_prior'::regnamespace AND oprname='~'
				AND oprleft='ltgi_prior.lquery'::regtype AND oprright='ltgi_prior.ltree'::regtype`, []string{"oprname"}, []string{"NAME"}, reverse))
			var strategies [][]any
			if !dropped {
				strategies = [][]any{{int64(13)}}
			}
			run(fixture.Select(`SELECT m.amopstrategy FROM pg_amop m JOIN pg_opfamily f ON m.amopfamily=f.oid
				WHERE f.opfname='gist_ltree_ops' AND f.opfnamespace='ltgi_prior'::regnamespace AND f.opfmethod=783 AND m.amopstrategy=13`,
				[]string{"amopstrategy"}, []string{"INT2"}, strategies))
			run(fixture.Exec("INSERT INTO public.ltree_gist_prior VALUES(4,'Top.A')", 1))
			for _, pred := range []string{"p='Top.A'::ltree", "p ~ 'Top.A'::lquery"} {
				run(fixture.Prepared(fixture.Select("SELECT id FROM public.ltree_gist_prior WHERE "+pred+" ORDER BY id",
					[]string{"id"}, []string{"INT4"}, [][]any{{int64(1)}, {int64(4)}})))
			}
			if !b.PG && !dropped {
				ltreeGiSTControlsRejectOwners(t, p, string(image))
				ltreeGiSTControlsClass(run, "ltree_gist_prior", "ltgi_prior", classes)
			}
		})
	}
}

func ltreeGiSTControlsRejectOwners(t *testing.T, p *fixture.Pair, legacy string) {
	t.Helper()
	current := ltreeGiSTControlsDump(t, p)
	for _, tc := range []struct{ name, image string }{
		{"incomplete_current_suffix", ltreeGiSTControlsTrimOwner(t, current, "117", 94, false)},
		{"uncounted_partial_suffix", ltreeGiSTControlsTrimOwner(t, current, "117", 116, true)},
		{"incomplete_predecessor", ltreeGiSTControlsTrimOwner(t, legacy, "", 93, false)},
		{"changed_new_sibling", legacy + "\nALTER OPERATOR FAMILY ltgi_prior.gist_ltree_ops USING gist RENAME TO changed_ltree_gist_ops;\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(tc.image))
			if err == nil || err.Error() != "stuntgres: invalid extension owner metadata" {
				t.Fatalf("malformed ltree ownership was not rejected: %v", err)
			}
			if ltreeGiSTControlsDump(t, p) != current {
				t.Fatal("failed ownership import changed the destination Dump")
			}
		})
	}
}

func ltreeGiSTControlsTrimOwner(t *testing.T, dump, count string, firstOmit int, forgetCount bool) string {
	t.Helper()
	const prefix = "-- stuntgres-extension-owners-v3 "
	lines := strings.Split(dump, "\n")
	for i, line := range lines {
		payload, ok := strings.CutPrefix(line, prefix)
		if !ok {
			continue
		}
		data, err := base64.StdEncoding.DecodeString(payload)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil {
			t.Fatal(err)
		}
		if string(fields["name"]) != `"ltree"` {
			continue
		}
		if actual := string(fields["declarations"]); actual != count {
			t.Fatalf("declarations count = %q, want %q", actual, count)
		}
		if forgetCount {
			delete(fields, "declarations")
		}
		var members []json.RawMessage
		if err := json.Unmarshal(fields["members"], &members); err != nil {
			t.Fatal(err)
		}
		kept := members[:0]
		for _, member := range members {
			var identity struct {
				Declaration *int `json:"declaration"`
			}
			if err := json.Unmarshal(member, &identity); err != nil {
				t.Fatal(err)
			}
			if identity.Declaration == nil || *identity.Declaration < firstOmit {
				kept = append(kept, member)
			}
		}
		if len(members) == len(kept) {
			t.Fatal("fixture did not remove any ltree declaration")
		}
		fields["members"], err = json.Marshal(kept)
		if err != nil {
			t.Fatal(err)
		}
		data, err = json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		lines[i] = prefix + base64.StdEncoding.EncodeToString(data)
		return strings.Join(lines, "\n")
	}
	t.Fatal("ltree owner record missing from Dump")
	return ""
}

func ltreeGiSTControlsRetiredPredecessor(t *testing.T, file string) {
	t.Helper()
	image, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	// Native retired-extension archive (predecessor before scalar ltree GiST);
	// PostgreSQL's ltree additionally attaches ltree_recv/ltree_send, so
	// retired-ltree SQL on PostgreSQL is covered by the survivors suite.
	p := fixture.NewScenario(t)
	b := p.Backends()[0]
	c := ltreeGiSTControlsConn(t, p, b)
	defer c.Close()
	if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(image)); err != nil {
		t.Fatal("native Restore rejected retired predecessor Dump:", err)
	}
	check := func(t *testing.T, conn *sql.Conn, rec *fixture.Recorder) {
		t.Helper()
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, conn, rec, s) }
		data := fixture.Select("SELECT id,p FROM public.ltree_gist_retired ORDER BY id", []string{"id", "p"},
			[]string{"INT4", ltreeGiSTControlsPathType(b)}, [][]any{{int64(1), "Top.A"}, {int64(2), ""}, {int64(3), nil}})
		data.CheckRaw = ltreeGiSTControlsRawPath(b)
		run(data)
		run(fixture.Prepared(data))
		run(fixture.Select("SELECT extname FROM pg_extension WHERE extname='ltree'", []string{"extname"}, []string{"NAME"}, nil))
		run(fixture.Select("SELECT typname FROM pg_type WHERE typnamespace='ltgi_retired'::regnamespace AND typname IN ('ltree','ltree_gist') ORDER BY typname",
			[]string{"typname"}, []string{"NAME"}, [][]any{{"ltree"}}))
		run(fixture.Select("SELECT opcname FROM pg_opclass WHERE opcnamespace='ltgi_retired'::regnamespace",
			[]string{"opcname"}, []string{"NAME"}, nil))
	}
	check(t, c, b.Recorder)
	redump := ltreeGiSTControlsDump(t, p)
	if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
		t.Fatal(err)
	}
	if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(redump)); err != nil {
		t.Fatal("native Restore rejected retired predecessor redump:", err)
	}
	if again := ltreeGiSTControlsDump(t, p); again != redump {
		t.Fatal("retired predecessor redump was not byte-stable")
	}
	check(t, c, b.Recorder)
	trimmed := ltreeGiSTControlsTrimOwner(t, string(image), "", 5, false)
	if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(trimmed)); err == nil || err.Error() != "stuntgres: invalid extension owner metadata" {
		t.Fatalf("incomplete retired predecessor was not rejected: %v", err)
	}
	if ltreeGiSTControlsDump(t, p) != redump {
		t.Fatal("failed retired predecessor Restore changed destination Dump")
	}
}
