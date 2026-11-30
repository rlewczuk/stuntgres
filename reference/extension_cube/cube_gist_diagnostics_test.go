package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceCubeGiSTDiagnostics(t *testing.T) {
	fixture.SchemaReferenceCleanup(t, "cube_idx")
	cubeScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
		run(fixture.Exec("CREATE SCHEMA cube_idx", 0))
		run(fixture.Exec("CREATE EXTENSION cube SCHEMA cube_idx", 0))
		run(fixture.Exec("SET search_path TO cube_idx,public", 0))
		run(fixture.Exec("CREATE TABLE public.cube_gist_values(id integer,v cube_idx.cube)", 0))
		run(fixture.Exec("INSERT INTO public.cube_gist_values VALUES (1,'(3,4)')", 1))

		cubeGiSTDDLErrors(t, p, b, c)
		cubeGiSTExecutionErrors(t, p, b, c)
	})
}

const (
	cubeGiSTBadIndex        = "INDEX cube_gist_bad_i ON public.cube_gist_values USING gist"
	cubeGiSTBadBuffering    = `invalid value for enum option "buffering": wrong`
	cubeGiSTBufferingDetail = `Valid values are "on", "off", and "auto".`
)

func cubeGiSTDDLErrors(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	const defaultClassHint = "You must specify an operator class for the index or define a default operator class for the data type."
	const fillfactorDetail = `Valid values are between "10" and "100".`
	const noClassOptions = "operator class cube_idx.gist_cube_ops has no options"
	noRelation := fixture.Select(`SELECT relname FROM pg_class WHERE relname='cube_gist_bad_i' AND relnamespace='public'::regnamespace::oid`,
		[]string{"relname"}, []string{"NAME"}, nil)
	noIndex := fixture.Select(`SELECT count(*) AS indexes FROM pg_index WHERE indrelid='public.cube_gist_values'::regclass::oid`,
		[]string{"indexes"}, []string{"INT8"}, [][]any{{int64(0)}})
	for _, tc := range []struct {
		name, suffix, code, message, detail, hint string
		unique, hidden                            bool
	}{
		{"btree_class", "(v cube_ops)", "42704", `operator class "cube_ops" does not exist for access method "gist"`, "", "", false, false},
		{"wrong_type", "(id cube_idx.gist_cube_ops)", "42804", `operator class "cube_idx.gist_cube_ops" does not accept data type integer`, "", "", false, false},
		{"no_default", "(id)", "42704", `data type integer has no default operator class for access method "gist"`, "", defaultClassHint, false, false},
		{"qualified_class_option", "(v cube_idx.gist_cube_ops(siglen=32))", "22023", noClassOptions, "", "", false, false},
		{"visible_class_option", "(v gist_cube_ops(siglen=32))", "22023", noClassOptions, "", "", false, false},
		{"off_path_class_option", "(v cube_idx.gist_cube_ops(siglen=32))", "22023", noClassOptions, "", "", false, true},
		{"unique", "(v)", "0A000", `access method "gist" does not support unique indexes`, "", "", true, false},
		{"desc", "(v DESC)", "0A000", `access method "gist" does not support ASC/DESC options`, "", "", false, false},
		{"nulls_first", "(v NULLS FIRST)", "0A000", `access method "gist" does not support NULLS FIRST/LAST options`, "", "", false, false},
		{"bad_buffering", "(v) WITH (buffering=wrong)", "22023", cubeGiSTBadBuffering, cubeGiSTBufferingDetail, "", false, false},
		{"fillfactor_low", "(v) WITH (fillfactor=9)", "22023", `value 9 out of bounds for option "fillfactor"`, fillfactorDetail, "", false, false},
		{"fillfactor_high", "(v) WITH (fillfactor=101)", "22023", `value 101 out of bounds for option "fillfactor"`, fillfactorDetail, "", false, false},
		{"unknown_relation_option", "(v) WITH (siglen=32)", "22023", `unrecognized parameter "siglen"`, "", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
			if tc.hidden {
				run(fixture.Exec("SET search_path TO public", 0))
				defer fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("SET search_path TO cube_idx,public", 0))
			}
			q := "CREATE "
			if tc.unique {
				q += "UNIQUE "
			}
			q += cubeGiSTBadIndex + tc.suffix
			want := fixture.ControlsReferenceDiagnostic(tc.code, tc.message)
			want.Detail, want.Hint = tc.detail, tc.hint
			for _, prepared := range []bool{false, true} {
				cubeError(t, p, b, c, q, prepared, false, false, want)
				run(noRelation)
				run(noIndex)
				create := fixture.Exec("CREATE "+cubeGiSTBadIndex+"(v)", 0)
				create.Prepared = prepared
				run(create)
				run(fixture.Exec("DROP INDEX public.cube_gist_bad_i", 0))
			}
		})
	}

	run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
	run(fixture.Exec("CREATE "+cubeGiSTBadIndex+"(v) WITH (buffering=off,fillfactor=80)", 0))
	options := fixture.Select(`SELECT reloptions::text AS options FROM pg_class WHERE oid='public.cube_gist_bad_i'::regclass::oid`,
		[]string{"options"}, []string{"TEXT"}, [][]any{{"{buffering=off,fillfactor=80}"}})
	run(options)
	want := fixture.ControlsReferenceDiagnostic("22023", cubeGiSTBadBuffering)
	want.Detail = cubeGiSTBufferingDetail
	for _, prepared := range []bool{false, true} {
		cubeError(t, p, b, c, "ALTER INDEX public.cube_gist_bad_i SET (fillfactor=75,buffering=wrong)", prepared, false, false, want)
		run(options)
	}
}

func cubeGiSTExecutionErrors(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	badCube := cubeSyntaxDiagnostic(`syntax error at or near ")"`)
	const coord = `SELECT id,v ~> $1::integer AS score FROM public.cube_gist_values ORDER BY score`
	const overlap = `SELECT id FROM public.cube_gist_values WHERE v && $1::cube_idx.cube ORDER BY id`
	for _, tc := range []struct {
		name string
		good fixture.Step
		want fixture.Diagnostic
		arg  any
	}{
		{"zero_coordinate", cubeSpatialSelect(b, coord, []string{"id", "score"}, []string{"INT4", "FLOAT8"}, [][]any{{int64(1), float64(-3)}}, -2),
			fixture.ControlsReferenceDiagnostic("2202E", "zero cube index is not defined"), 0},
		{"bad_bound_cube", fixture.Select(overlap, []string{"id"}, []string{"INT4"}, [][]any{{int64(1)}}, "(3,4)"),
			cubeParameterDiagnostic(badCube, "(1,)", 1), "(1,)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, prepared := range []bool{false, true} {
				cubeError(t, p, b, c, tc.good.Query, prepared, true, false, tc.want, tc.arg)
			}
			stmt, err := c.PrepareContext(p.Ctx, tc.good.Query)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := stmt.Close(); err != nil {
					t.Error(err)
				}
			}()
			held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: tc.good.Query}
			fixture.RunStep(t, p.Ctx, held, b.Recorder, tc.good)
			bad := fixture.ErrorDiagnostic(tc.good.Query, tc.want, tc.arg)
			bad.SelectRows, bad.ErrorStage = true, "execute"
			fixture.RunStep(t, p.Ctx, held, b.Recorder, bad)
			fixture.RunStep(t, p.Ctx, held, b.Recorder, tc.good)
		})
	}

	baseline := fixture.CubeSelect(b, "SELECT id,v FROM public.cube_gist_values ORDER BY id", []string{"id", "v"}, [][]any{{int64(1), "(3, 4)"}})
	const invalidInsert = "/*é*/ INSERT INTO cube_gist_values VALUES (11,'(0,0)'),(12,'(1,)')"
	badCube.Position = "60" // Second opening quote; the non-ASCII comment is counted in characters.
	for _, prepared := range []bool{false, true} {
		cubeError(t, p, b, c, invalidInsert, prepared, false, true, badCube)
		fixture.RunStep(t, p.Ctx, c, b.Recorder, baseline)
	}
}
