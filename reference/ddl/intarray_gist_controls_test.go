package reference_test

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"stuntgres"
	"stuntgres/reference/fixture"
)

const (
	intarrayGiSTControlOriginal = "ia_gist_control"
	intarrayGiSTControlSchema   = "ia_gist_restored"
	intarrayGiSTControlRange    = "ia_gist_control_range"
	intarrayGiSTControlBig      = "ia_gist_control_big"
	intarrayGiSTControlTemp     = "ia_gist_control_temp"
)

func intarrayGiSTControlIDs(t *testing.T, p *fixture.Pair, c *sql.Conn, schema, rangeIndex, bigIndex string) map[string]int64 {
	t.Helper()
	exprs := map[string]string{
		"extension":      intarrayGiSTOID("pg_extension", "extname='intarray'"),
		"key type":       "'" + schema + ".intbig_gkey'::regtype::oid",
		"query type":     "'" + schema + ".query_int'::regtype::oid",
		"range class":    intarrayGiSTClassOID(schema, "gist__int_ops"),
		"range family":   intarrayGiSTFamilyOID(schema, "gist__int_ops"),
		"big class":      intarrayGiSTClassOID(schema, "gist__intbig_ops"),
		"big family":     intarrayGiSTFamilyOID(schema, "gist__intbig_ops"),
		"range options":  "'" + schema + ".g_int_options(internal)'::regprocedure::oid",
		"big options":    "'" + schema + ".g_intbig_options(internal)'::regprocedure::oid",
		"range compress": "'" + schema + ".g_int_compress(internal)'::regprocedure::oid",
		"big compress":   "'" + schema + ".g_intbig_compress(internal)'::regprocedure::oid",
		"range index":    "'public." + rangeIndex + "'::regclass::oid",
		"big index":      "'public." + bigIndex + "'::regclass::oid",
	}
	seen := make(map[int64]string, len(exprs))
	out := make(map[string]int64, len(exprs))
	for name, expr := range exprs {
		id := fixture.OwnershipID(t, p, c, "SELECT ("+expr+")::bigint")
		if other, ok := seen[id]; ok || id <= 0 {
			t.Fatalf("invalid %s identity %d (already used by %s)", name, id, other)
		}
		seen[id], out[name] = name, id
	}
	return out
}

func intarrayGiSTData(b fixture.Backend, table string, rows [][]any) fixture.Step {
	s := fixture.ArrayReferenceSelect("SELECT id,a FROM public."+table+" ORDER BY id", []string{"id", "a"}, []string{"INT4", "_INT4"}, []string{"INT4", "_INT4"}, rows, b.PG)
	arrayMetadata := s.CheckMetadata
	s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
		t.Helper()
		arrayMetadata(t, rows)
		cols, err := rows.ColumnTypes()
		if err != nil {
			t.Fatal(err)
		}
		fixture.TableDDLColumnTypes(t, b.PG, cols[:1], s.Columns[:1], s.Types[:1], []bool{false})
		if nullable, known := cols[1].Nullable(); nullable != !b.PG || known != !b.PG {
			t.Fatalf("array nullability = (%t,%t), postgres = %t", nullable, known, b.PG)
		}
	}
	return s
}

func intarrayGiSTControlRows(changed bool) [][]any {
	if changed {
		return [][]any{{int64(1), "{3}"}, {int64(3), "{}"}, {int64(4), nil}, {int64(10), "{2,5,6}"}}
	}
	return [][]any{{int64(1), "{2,1,2}"}, {int64(2), "[0:1]={1,2}"}, {int64(3), "{}"}, {int64(4), nil}}
}

func intarrayGiSTControlProbe(b fixture.Backend, table string, changed bool) fixture.Step {
	rows := [][]any{{int64(1)}, {int64(2)}}
	if changed {
		rows = [][]any{{int64(10)}}
	}
	return intarrayGiSTIDSelect(b, "SELECT id FROM public."+table+" WHERE a OPERATOR("+intarrayGiSTControlSchema+".&&) $1::integer[] ORDER BY id", rows, "{2}")
}

func intarrayGiSTControlSetup(run func(fixture.Step)) {
	intarrayGiSTInstallSchema(run, intarrayGiSTControlOriginal)
	for _, tc := range []struct{ table, definition string }{
		{intarrayGiSTControlRange, "gist__int_ops(numranges='1.5')"},
		{intarrayGiSTControlBig, "gist__intbig_ops(siglen=1)"},
	} {
		run(fixture.Exec("CREATE TABLE public."+tc.table+"(id integer NOT NULL,a integer[])", 0))
		run(fixture.Exec("INSERT INTO public."+tc.table+" VALUES (1,'{2,1,2}'),(2,'[0:1]={1,2}'),(3,'{}'),(4,NULL)", 4))
		run(fixture.Prepared(fixture.Exec("CREATE INDEX "+tc.table+"_i ON public."+tc.table+" USING gist(a "+intarrayGiSTControlOriginal+"."+tc.definition+")", 0)))
	}
	run(fixture.Exec("CREATE SCHEMA "+intarrayGiSTControlSchema, 0))
	run(fixture.Exec("ALTER EXTENSION intarray SET SCHEMA "+intarrayGiSTControlSchema, 0))
}

func intarrayGiSTControlVerify(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, owner string, changed bool) {
	t.Helper()
	run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
	both := func(s fixture.Step) { run(s); run(fixture.Prepared(s)) }
	run(fixture.Exec("SET search_path TO pg_catalog,public", 0))
	intarrayGiSTGraph(run, intarrayGiSTControlSchema, owner)
	for _, tc := range []struct{ table, class, option, text string }{
		{intarrayGiSTControlRange, "gist__int_ops", "numranges", "1.5"},
		{intarrayGiSTControlBig, "gist__intbig_ops", "siglen", "1"},
	} {
		intarrayGiSTIndexProjection(run, intarrayGiSTControlSchema, tc.table, tc.table+"_i", tc.class, "{"+tc.option+"="+tc.text+"}")
		intarrayGiSTDefinition(run, tc.table, tc.table+"_i", "a "+intarrayGiSTControlSchema+"."+tc.class+" ("+tc.option+"='"+tc.text+"')")
		both(intarrayGiSTData(b, tc.table, intarrayGiSTControlRows(changed)))
		both(intarrayGiSTControlProbe(b, tc.table, changed))
	}
}

func intarrayGiSTControlMutate(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	for _, table := range []string{intarrayGiSTControlRange, intarrayGiSTControlBig} {
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
		probe := intarrayGiSTControlProbe(b, table, false)
		stmt, err := c.PrepareContext(p.Ctx, probe.Query)
		if err != nil {
			t.Fatal(err)
		}
		defer stmt.Close()
		held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: probe.Query}
		fixture.RunStep(t, p.Ctx, held, b.Recorder, probe)
		// A restored lexical numranges of '1.5' has effective value 2.
		run(fixture.Prepared(fixture.Exec("INSERT INTO public."+table+" VALUES (10,'{2,5,6}')", 1)))
		if table == intarrayGiSTControlRange {
			run(fixture.ErrorDiagnostic("INSERT INTO public."+table+" VALUES (11,'{2,5,6,8}')",
				fixture.ControlsReferenceDiagnostic("54000", "input array is too big (3 maximum allowed, 4 current), use gist__intbig_ops opclass instead")))
		}
		run(fixture.Exec("UPDATE public."+table+" SET a='{3}' WHERE id=1", 1))
		run(fixture.Exec("DELETE FROM public."+table+" WHERE id=2", 1))
		run(fixture.ErrorDiagnostic("INSERT INTO public."+table+" VALUES (11,'{NULL}')",
			fixture.ControlsReferenceDiagnostic("22004", "array must not contain nulls")))
		fixture.RunStep(t, p.Ctx, held, b.Recorder, intarrayGiSTControlProbe(b, table, true))
		run(intarrayGiSTData(b, table, intarrayGiSTControlRows(true)))
	}
}

func intarrayGiSTControlRetire(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
	run(fixture.Exec("DROP INDEX public."+intarrayGiSTControlRange+"_i", 0))
	intarrayGiSTIndexProjection(run, intarrayGiSTControlSchema, intarrayGiSTControlBig, intarrayGiSTControlBig+"_i", "gist__intbig_ops", "{siglen=1}")
	run(fixture.Exec("DROP EXTENSION intarray CASCADE", 0))
	for _, q := range []string{
		"SELECT count(*) FROM pg_catalog.pg_opclass WHERE opcnamespace='" + intarrayGiSTControlSchema + "'::regnamespace AND opcmethod=783",
		"SELECT count(*) FROM pg_catalog.pg_opfamily WHERE opfnamespace='" + intarrayGiSTControlSchema + "'::regnamespace AND opfmethod=783",
		"SELECT count(*) FROM pg_catalog.pg_class WHERE relnamespace='public'::regnamespace AND relname IN ('" + intarrayGiSTControlRange + "_i','" + intarrayGiSTControlBig + "_i')",
	} {
		run(fixture.OwnershipCount(q, 0))
	}
	for _, table := range []string{intarrayGiSTControlRange, intarrayGiSTControlBig} {
		run(intarrayGiSTData(b, table, intarrayGiSTControlRows(true)))
	}
}

func intarrayGiSTControlDump(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) string {
	t.Helper()
	fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("CREATE TEMP TABLE "+intarrayGiSTControlTemp+"(v integer)", 0))
	tx, err := c.BeginTx(p.Ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	fixture.RunStep(t, p.Ctx, tx, b.Recorder, fixture.Exec("INSERT INTO public."+intarrayGiSTControlRange+" VALUES (99,'{987654321}')", 1))
	dump := fixture.ExtensionDump(t, p.Ctx, p.Native)
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	ext, table, index := strings.Index(dump, "CREATE EXTENSION"), strings.Index(dump, "CREATE TABLE"), strings.Index(dump, "CREATE INDEX")
	if ext < 0 || table <= ext || index <= table || strings.Count(dump, "CREATE EXTENSION") != 1 {
		t.Fatalf("extension must precede its table and index consumers:\n%s", dump)
	}
	for _, unexpected := range []string{"987654321", intarrayGiSTControlTemp, "CREATE TYPE", "CREATE FUNCTION", "CREATE OPERATOR"} {
		if strings.Contains(dump, unexpected) {
			t.Fatalf("Dump emitted private state or duplicate stock declarations: %q", unexpected)
		}
	}
	for line := range strings.SplitSeq(dump, "\n") {
		if strings.HasPrefix(line, "ALTER OPERATOR FAMILY ") && strings.Contains(line, " ADD ") {
			t.Fatalf("Dump repeated a stock family member: %s", line)
		}
	}
	for _, option := range []string{"numranges='1.5'", "siglen='1'"} {
		if !strings.Contains(dump, option) {
			t.Fatalf("Dump lost option text %q", option)
		}
	}
	return dump
}

func intarrayGiSTOwnerImage(t *testing.T, dump string, mutate func(map[string]json.RawMessage)) string {
	t.Helper()
	const prefix = "-- stuntgres-extension-owners-v3 "
	lines := strings.Split(dump, "\n")
	found := false
	for i, line := range lines {
		encoded, ok := strings.CutPrefix(line, prefix)
		if !ok {
			continue
		}
		data, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil {
			t.Fatal(err)
		}
		if string(fields["name"]) != `"intarray"` {
			continue
		}
		if found || string(fields["schema"]) != `"ia_gist_restored"` || string(fields["version"]) != `"1.5"` ||
			string(fields["owner"]) != `"postgres"` || string(fields["present"]) != "true" || string(fields["declarations"]) != "73" {
			t.Fatalf("unsealed current intarray owner record: %s", data)
		}
		found = true
		mutate(fields)
		data, err = json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		lines[i] = prefix + base64.StdEncoding.EncodeToString(data)
	}
	if !found {
		t.Fatal("current intarray owner record missing from Dump")
	}
	return strings.Join(lines, "\n")
}

func intarrayGiSTDeleteOwnerSlot(t *testing.T, fields map[string]json.RawMessage, slot int) {
	t.Helper()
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
		if identity.Declaration == nil || *identity.Declaration != slot {
			kept = append(kept, member)
		}
	}
	if len(kept) != len(members)-1 {
		t.Fatalf("current owner record missing or duplicated survivor %d", slot)
	}
	data, err := json.Marshal(kept)
	if err != nil {
		t.Fatal(err)
	}
	fields["members"] = data
}

func intarrayGiSTControlNative(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, dump string) {
	t.Helper()
	ids := func(c *sql.Conn) map[string]int64 {
		return intarrayGiSTControlIDs(t, p, c, intarrayGiSTControlSchema, intarrayGiSTControlRange+"_i", intarrayGiSTControlBig+"_i")
	}
	source := ids(c)
	reader, err := b.DB.Conn(p.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	old := intarrayGiSTData(b, intarrayGiSTControlRange, intarrayGiSTControlRows(false))
	retained, err := reader.QueryContext(p.Ctx, old.Query)
	if err != nil {
		t.Fatal(err)
	}
	defer retained.Close()
	old.CheckMetadata(t, retained)
	metadata, err := retained.ColumnTypes()
	if err != nil {
		t.Fatal(err)
	}
	if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
		t.Fatal("reset incumbent:", err)
	}
	fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.OwnershipCount("SELECT count(*) FROM pg_catalog.pg_extension WHERE extname='intarray'", 0))
	if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(dump)); err != nil {
		t.Fatal("restore incumbent:", err)
	}
	intarrayGiSTControlVerify(t, p, b, c, "postgres", false)
	if current, err := retained.ColumnTypes(); err != nil || !reflect.DeepEqual(current, metadata) {
		t.Fatalf("retained column metadata changed: %v", err)
	}
	fixture.RangeConsumeHeld(t, retained, old)
	sourceRestored := ids(c)
	sourceDump := fixture.ExtensionDump(t, p.Ctx, p.Native)

	connector, err := stuntgres.NewDriver().OpenConnector("intarray_gist_control_destination")
	if err != nil {
		t.Fatal(err)
	}
	control := sql.OpenDB(connector)
	defer control.Close()
	pool, recorder := fixture.RecordedNativePool(t, connector)
	dc, err := pool.Conn(p.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer dc.Close()
	dest := fixture.Backend{DB: pool, Recorder: recorder}
	run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, dc, recorder, s) }
	run(fixture.Exec("CREATE TEMP TABLE "+intarrayGiSTControlTemp+"(v integer)", 0))
	run(fixture.Exec("INSERT INTO pg_temp."+intarrayGiSTControlTemp+" VALUES (73)", 1))
	const spacer = "SELECT 'pg_temp." + intarrayGiSTControlTemp + "'::regclass::bigint"
	tempOID := fixture.OwnershipID(t, p, dc, spacer)
	// Displace the destination's permanent namespace/table allocations as well.
	run(fixture.Exec("CREATE SCHEMA ia_gist_displacement", 0))
	run(fixture.Exec("CREATE TABLE ia_gist_displacement.spacer(v integer)", 0))
	if err := stuntgres.Restore(p.Ctx, control, strings.NewReader(dump)); err != nil {
		t.Fatal("restore independent driver:", err)
	}
	mapped := ids(dc)
	for name, id := range source {
		if mapped[name] == id {
			t.Fatalf("destination did not remint %s around retained allocations: %d", name, id)
		}
	}
	checkTemp := func() {
		if id := fixture.OwnershipID(t, p, dc, spacer); id != tempOID {
			t.Fatalf("destination TEMP identity changed: %d -> %d", tempOID, id)
		}
		run(fixture.Select("SELECT v FROM pg_temp."+intarrayGiSTControlTemp, []string{"v"}, []string{"INT4"}, [][]any{{int64(73)}}))
	}
	checkTemp()
	intarrayGiSTControlVerify(t, p, dest, dc, "postgres", false)
	intarrayGiSTControlMutate(t, p, dest, dc)
	fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Prepared(intarrayGiSTControlProbe(b, intarrayGiSTControlRange, false)))
	if !reflect.DeepEqual(ids(c), sourceRestored) || fixture.ExtensionDump(t, p.Ctx, p.Native) != sourceDump {
		t.Fatal("destination DML changed the source catalog or data")
	}

	pending := intarrayGiSTData(dest, intarrayGiSTControlBig, intarrayGiSTControlRows(true))
	rows, err := dc.QueryContext(p.Ctx, pending.Query)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	pending.CheckMetadata(t, rows)
	incumbent := fixture.ExtensionDump(t, p.Ctx, control)
	unchanged := func() {
		if !reflect.DeepEqual(ids(dc), mapped) || fixture.ExtensionDump(t, p.Ctx, control) != incumbent {
			t.Fatal("failed Restore replaced incumbent catalog or data")
		}
		for _, table := range []string{intarrayGiSTControlRange, intarrayGiSTControlBig} {
			run(fixture.Prepared(intarrayGiSTControlProbe(dest, table, true)))
		}
	}
	badRows := dump + "\nINSERT INTO public." + intarrayGiSTControlBig + " VALUES (98,'{1,NULL}');\n"
	want := fixture.ControlsReferenceDiagnostic("22004", "array must not contain nulls")
	fixture.AssertDiagnostic(t, stuntgres.Restore(p.Ctx, control, strings.NewReader(badRows)), &want)
	unchanged()
	for _, tc := range []struct {
		name   string
		mutate func(map[string]json.RawMessage)
	}{
		{"missing_current_survivor", func(f map[string]json.RawMessage) { intarrayGiSTDeleteOwnerSlot(t, f, 68) }},
		{"unmarked_new_slots", func(f map[string]json.RawMessage) { delete(f, "declarations"); intarrayGiSTDeleteOwnerSlot(t, f, 68) }},
		{"explicit_zero", func(f map[string]json.RawMessage) { f["declarations"] = json.RawMessage("0") }},
		{"explicit_old_count", func(f map[string]json.RawMessage) { f["declarations"] = json.RawMessage("49") }},
		{"unknown_count", func(f map[string]json.RawMessage) { f["declarations"] = json.RawMessage("74") }},
	} {
		bad := intarrayGiSTOwnerImage(t, dump, tc.mutate)
		err := stuntgres.Restore(p.Ctx, control, strings.NewReader(bad))
		if err == nil || err.Error() != "stuntgres: invalid extension owner metadata" {
			t.Fatalf("%s: malformed owner image gave %v", tc.name, err)
		}
		unchanged()
	}
	checkTemp()
	fixture.RangeConsumeHeld(t, rows, pending)
	intarrayGiSTControlRetire(t, p, dest, dc)
}

func intarrayGiSTControlReplay(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, emitted string) {
	t.Helper()
	clean := []string{"DROP SCHEMA IF EXISTS public CASCADE", "DROP SCHEMA IF EXISTS " + intarrayGiSTControlSchema + " CASCADE",
		"DROP SCHEMA IF EXISTS " + intarrayGiSTControlOriginal + " CASCADE", "CREATE SCHEMA public"}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		for _, q := range append([]string{"ROLLBACK", "RESET SESSION AUTHORIZATION", "RESET ROLE"}, clean...) {
			if _, err := c.ExecContext(ctx, q); err != nil {
				t.Errorf("GiST replay cleanup %q: %v", q, err)
			}
		}
	}()
	for _, q := range clean {
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
	}
	if _, err := c.ExecContext(p.Ctx, emitted); err != nil {
		t.Fatal("PostgreSQL rejected actual intarray GiST Dump:", err)
	}
	for _, q := range []string{"RESET SESSION AUTHORIZATION", "RESET ROLE"} {
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
	}
	intarrayGiSTControlVerify(t, p, b, c, "postgres", false)
	intarrayGiSTControlMutate(t, p, b, c)
	intarrayGiSTControlRetire(t, p, b, c)
}

func TestReferenceIntarrayGiSTControls(t *testing.T) {
	fixture.SchemaReferenceCleanup(t, intarrayGiSTControlOriginal, intarrayGiSTControlSchema)
	p := fixture.NewScenario(t)
	var emitted string
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			intarrayGiSTControlSetup(func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) })
			intarrayGiSTControlVerify(t, p, b, c, intarrayGiSTOwner(b), false)
			if b.PG {
				intarrayGiSTControlMutate(t, p, b, c)
				intarrayGiSTControlRetire(t, p, b, c)
			} else {
				emitted = intarrayGiSTControlDump(t, p, b, c)
				intarrayGiSTControlNative(t, p, b, c, emitted)
			}
		})
	}
	if p.Postgres != nil {
		t.Run("emitted-replay", func(t *testing.T) {
			if emitted == "" {
				// This leaf can also be selected alone, without running the memory control phases.
				memory := p.Backends()[0]
				c, err := memory.DB.Conn(p.Ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer c.Close()
				intarrayGiSTControlSetup(func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, memory.Recorder, s) })
				emitted = fixture.ExtensionDump(t, p.Ctx, p.Native)
			}
			pg := fixture.Backend{PG: true, DB: p.Postgres, Recorder: p.PostgresRecord}
			c, err := pg.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			intarrayGiSTControlReplay(t, p, pg, c, emitted)
		})
	}
}

const intarrayGiSTFamilyControlSchema = "ia_gist_family_control"

func intarrayGiSTEditFamily(run func(fixture.Step)) {
	const ns = intarrayGiSTFamilyControlSchema
	intarrayGiSTInstallSchema(run, ns)
	for _, sql := range []string{
		"CREATE DOMAIN " + ns + ".probe_type AS integer",
		"CREATE FUNCTION " + ns + ".overlap_replacement(integer[],integer[]) RETURNS boolean LANGUAGE SQL IMMUTABLE AS 'SELECT $1 = $2'",
		"CREATE OPERATOR " + ns + ".## (LEFTARG=integer[], RIGHTARG=integer[], FUNCTION=" + ns + ".overlap_replacement)",
		"ALTER OPERATOR FAMILY " + ns + ".gist__int_ops USING gist DROP OPERATOR 20 (integer[]," + ns + ".query_int)",
		"ALTER OPERATOR FAMILY " + ns + ".gist__int_ops USING gist DROP OPERATOR 3 (integer[],integer[])",
		"ALTER OPERATOR FAMILY " + ns + ".gist__int_ops USING gist ADD OPERATOR 3 " + ns + ".## (integer[],integer[])",
		"ALTER OPERATOR FAMILY " + ns + ".gist__intbig_ops USING gist DROP FUNCTION 4 (integer[],integer[])",
		"ALTER OPERATOR FAMILY " + ns + ".gist__intbig_ops USING gist ADD FUNCTION 10 (" + ns + ".probe_type) " + ns + ".g_intbig_options(internal)",
	} {
		run(fixture.Exec(sql, 0))
	}
}

func intarrayGiSTEditedFamilyFacts(run func(fixture.Step)) {
	const ns = intarrayGiSTFamilyControlSchema
	rangeFamily := intarrayGiSTFamilyOID(ns, "gist__int_ops")
	bigFamily := intarrayGiSTFamilyOID(ns, "gist__intbig_ops")
	const array = "1007::oid"
	rangeMembers := ` FROM pg_catalog.pg_amop a WHERE a.amopfamily=` + rangeFamily
	bigSupports := ` FROM pg_catalog.pg_amproc p WHERE p.amprocfamily=` + bigFamily
	run(fixture.OwnershipCount(`SELECT count(*)`+rangeMembers+` AND a.amopstrategy=20`, 0))
	run(fixture.OwnershipCount(`SELECT count(*)`+rangeMembers+` AND a.amopstrategy=3 AND a.amoplefttype=`+array+` AND a.amoprighttype=`+array+`
		AND a.amopopr='`+ns+`.##(integer[],integer[])'::regoperator::oid`, 1))
	run(fixture.OwnershipCount(`SELECT count(*)`+rangeMembers+` AND a.amopstrategy IN (6,7)`, 2))
	run(fixture.OwnershipCount(`SELECT count(*)`+bigSupports+` AND p.amprocnum=4`, 0))
	run(fixture.OwnershipCount(`SELECT count(*)`+bigSupports+` AND p.amprocnum=10 AND p.amproclefttype='`+ns+`.probe_type'::regtype::oid
		AND p.amprocrighttype=p.amproclefttype AND p.amproc='`+ns+`.g_intbig_options(internal)'::regprocedure::oid`, 1))
	run(fixture.OwnershipCount(`SELECT count(*)`+bigSupports+` AND p.amprocnum=10 AND p.amproclefttype=`+array+` AND p.amprocrighttype=`+array+`
		AND p.amproc='`+ns+`.g_intbig_options(internal)'::regprocedure::oid`, 1))
}

func TestReferenceIntarrayGiSTFamilyControls(t *testing.T) {
	const ns = intarrayGiSTFamilyControlSchema
	fixture.SchemaReferenceCleanup(t, ns)
	p := fixture.NewScenario(t)
	dumpEdited := func() string { return fixture.ExtensionDump(t, p.Ctx, p.Native) }
	var emitted string
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
			intarrayGiSTEditFamily(run)
			intarrayGiSTEditedFamilyFacts(run)
			if b.PG {
				run(fixture.Exec("DROP SCHEMA "+ns+" CASCADE", 0))
				return
			}
			emitted = dumpEdited()
			for _, item := range []string{" DROP OPERATOR 20 ", " DROP OPERATOR 3 ", " ADD OPERATOR 3 ", " DROP FUNCTION 4 ", " ADD FUNCTION 10 "} {
				if strings.Count(emitted, item) != 1 {
					t.Fatalf("Dump did not emit exactly one family delta %q:\n%s", item, emitted)
				}
			}
			if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
				t.Fatal(err)
			}
			if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(emitted)); err != nil {
				t.Fatal(err)
			}
			intarrayGiSTEditedFamilyFacts(run)
		})
	}
	if p.Postgres != nil {
		t.Run("emitted-replay", func(t *testing.T) {
			if emitted == "" {
				b := p.Backends()[0]
				c, err := b.DB.Conn(p.Ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer c.Close()
				intarrayGiSTEditFamily(func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) })
				emitted = dumpEdited()
			}
			c, err := p.Postgres.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			defer func() {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				for _, q := range []string{"ROLLBACK", "RESET SESSION AUTHORIZATION", "RESET ROLE", "DROP SCHEMA IF EXISTS " + ns + " CASCADE", "CREATE SCHEMA IF NOT EXISTS public"} {
					if _, err := c.ExecContext(ctx, q); err != nil {
						t.Errorf("family replay cleanup %q: %v", q, err)
					}
				}
			}()
			for _, q := range []string{"DROP SCHEMA IF EXISTS public CASCADE", "CREATE SCHEMA public"} {
				if _, err := c.ExecContext(p.Ctx, q); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := c.ExecContext(p.Ctx, emitted); err != nil {
				t.Fatal("PostgreSQL rejected actual edited-family Dump:", err)
			}
			intarrayGiSTEditedFamilyFacts(func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, p.PostgresRecord, s) })
		})
	}
}
