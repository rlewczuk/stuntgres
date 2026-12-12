package reference_test

import (
	"database/sql"
	"reflect"
	"testing"

	"stuntgres/reference/fixture"
)

const segGiSTBadIndex = "CREATE INDEX seg_bad_i ON public.seg_oracle USING gist"

func segGiSTNoIndex(name string) fixture.Step {
	return fixture.Select(`SELECT relname FROM pg_class WHERE relnamespace='public'::regnamespace::oid AND relname=`+queryIntLiteral(name),
		[]string{"relname"}, []string{"NAME"}, nil)
}

func segGiSTOldClassDiagnostic() fixture.Diagnostic {
	return fixture.ControlsReferenceDiagnostic("42704", `operator class "seg_idx.gist_seg_ops" does not exist for access method "gist"`)
}

func TestReferenceSegGiSTDiagnostics(t *testing.T) {
	segGiSTScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		segGiSTSeed(t, p, b, c)
		run := func(step fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, step) }
		run(fixture.Exec(segGiSTDefault, 0))
		class := segGiSTOriginal.indexIDs(t, p, c, segGiSTIndex)
		overlap := segGiSTFilter(b, "&&", segGiSTProbe, 1, 2, 3, 4, 5, 8)
		held := segGiSTHold(t, p, c, overlap.Query)
		defer held.Statement.Close()
		checkRows := func() {
			run(segGiSTDataStep(b, segGiSTData, "s", segGiSTSeedRows))
			fixture.RunStep(t, p.Ctx, held, b.Recorder, overlap)
		}
		checkDDL := func() {
			run(segGiSTNoIndex("seg_bad_i"))
			if got := segGiSTOriginal.indexIDs(t, p, c, segGiSTIndex); !reflect.DeepEqual(got, class) {
				t.Fatalf("failed DDL changed existing index/class/family/type: %v want %v", got, class)
			}
			segGiSTOriginal.indexChecks(run, segGiSTIndex, "seg_oracle", "s", false)
			checkRows()
		}
		for _, tc := range []struct {
			q, code, message, detail, hint string
		}{
			{segGiSTBadIndex + "(s seg_ops)", "42704", `operator class "seg_ops" does not exist for access method "gist"`, "", ""},
			{segGiSTBadIndex + "(id seg_idx.gist_seg_ops)", "42804", `operator class "seg_idx.gist_seg_ops" does not accept data type integer`, "", ""},
			{segGiSTBadIndex + "(id)", "42704", `data type integer has no default operator class for access method "gist"`, "", "You must specify an operator class for the index or define a default operator class for the data type."},
			{segGiSTBadIndex + "(s gist_seg_ops(siglen=32))", "22023", "operator class seg_idx.gist_seg_ops has no options", "", ""},
			{segGiSTBadIndex + "(s) WITH (siglen=32)", "22023", `unrecognized parameter "siglen"`, "", ""},
			{segGiSTBadIndex + "(s) WITH (buffering=wrong)", "22023", `invalid value for enum option "buffering": wrong`, `Valid values are "on", "off", and "auto".`, ""},
			{segGiSTBadIndex + "(s) WITH (fillfactor=9)", "22023", `value 9 out of bounds for option "fillfactor"`, `Valid values are between "10" and "100".`, ""},
			{"CREATE UNIQUE INDEX seg_bad_i ON public.seg_oracle USING gist(s)", "0A000", `access method "gist" does not support unique indexes`, "", ""},
			{segGiSTBadIndex + "(s DESC)", "0A000", `access method "gist" does not support ASC/DESC options`, "", ""},
			{segGiSTBadIndex + "(s NULLS FIRST)", "0A000", `access method "gist" does not support NULLS FIRST/LAST options`, "", ""},
			{"DROP OPERATOR CLASS seg_idx.gist_seg_ops USING gist", "2BP01", "cannot drop operator class gist_seg_ops for access method gist because extension seg requires it", "", "You can drop extension seg instead."},
		} {
			want := fixture.ControlsReferenceDiagnostic(tc.code, tc.message)
			want.Detail, want.Hint = tc.detail, tc.hint
			for _, prepared := range []bool{false, true} {
				queryIntError(t, p, b, c, tc.q, prepared, false, false, want)
				checkDDL()
			}
		}
		segGiSTOriginal.familyChecks(run)
		run(fixture.Prepared(fixture.Exec(segGiSTCreateExplicit("seg_bad_i", segGiSTTable, "s", "seg_idx.gist_seg_ops"), 0)))
		segGiSTOriginal.indexChecks(run, "seg_bad_i", "seg_oracle", "s", true)

		// The inferred seg parameter fails at Bind, not while preparing or
		// scanning. Check the complete adapter record on the held handle too.
		badBind := queryIntParameterDiagnostic("42601", "bad seg representation", "ABC", 1)
		badBind.Detail = `syntax error at or near "A"`
		queryIntError(t, p, b, c, overlap.Query, false, true, false, badBind, "ABC")
		for range 2 {
			step := fixture.ErrorDiagnostic(overlap.Query, badBind, "ABC")
			step.SelectRows, step.ErrorStage = true, "execute"
			fixture.RunStep(t, p.Ctx, held, b.Recorder, step)
			fixture.RunStep(t, p.Ctx, held, b.Recorder, overlap)
		}
		for _, tc := range []struct{ prefix, position string }{{"", "44"}, {"/*é*/ ", "50"}} {
			want := fixture.ControlsReferenceDiagnostic("22023", "swapped boundaries: 5 is greater than 2")
			want.Position = tc.position
			for _, prepared := range []bool{false, true} {
				queryIntError(t, p, b, c, tc.prefix+"INSERT INTO seg_oracle VALUES (11,'1'),(12,'5 .. 2');", prepared, false, true, want)
				checkRows() // Exact full row bag includes the absence of both 11 and 12.
			}
		}
	})
}
