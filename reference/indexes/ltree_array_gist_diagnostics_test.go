package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceLtreeArrayGiSTDiagnostics(t *testing.T) {
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		run(fixture.Exec("CREATE EXTENSION ltree", 0))
		run(fixture.Exec("CREATE TABLE la_bad(id integer, v ltree[])", 0))
		run(fixture.Exec("INSERT INTO la_bad VALUES (1, '{Top.Z}'), (2, '{{Top.Z,NULL}}'), (3, '{Top.Z,NULL}')", 3))

		laGiSTDiagBuildFailures(t, p, b, conn, run)
		laGiSTDiagOptions(t, p, b, conn, run)
		laGiSTDiagQueryArrays(t, p, b, conn, run)
	})
}

func laGiSTDiagNoIndex(run func(fixture.Step)) {
	run(fixture.Select("SELECT relname FROM pg_class WHERE relname='la_bad_i' AND relnamespace='public'::regnamespace::oid",
		[]string{"relname"}, []string{"NAME"}, nil))
	run(fixture.Select("SELECT count(*) AS n FROM pg_index WHERE indrelid='public.la_bad'::regclass::oid",
		[]string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))
}

func laGiSTDiagBuildFailures(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn, run func(fixture.Step)) {
	t.Helper()
	const createSQL = "CREATE INDEX la_bad_i ON la_bad USING gist(v)"

	// Rank > 1 error precedes element NULL error when both invalid rows exist.
	rankErr := fixture.ControlsReferenceDiagnostic("2202E", "array must be one-dimensional")
	for _, prepared := range []bool{false, true} {
		s := fixture.ErrorDiagnostic(createSQL, rankErr)
		s.Prepared, s.ErrorStage = prepared, "execute"
		run(s)
		laGiSTDiagNoIndex(run)
		run(laGiSTCustomSelect(b, "SELECT id, v FROM la_bad ORDER BY id",
			[]string{"id", "v"}, []string{"INT4", "_LTREE"},
			[][]any{{int64(1), "{Top.Z}"}, {int64(2), "{{Top.Z,NULL}}"}, {int64(3), "{Top.Z,NULL}"}}))
	}

	// Remove rank > 1 row; NULL element fails even though first element matches.
	run(fixture.Exec("DELETE FROM la_bad WHERE id = 2", 1))
	nullErr := fixture.ControlsReferenceDiagnostic("22004", "array must not contain nulls")
	for _, prepared := range []bool{false, true} {
		s := fixture.ErrorDiagnostic(createSQL, nullErr)
		s.Prepared, s.ErrorStage = prepared, "execute"
		run(s)
		laGiSTDiagNoIndex(run)
		run(laGiSTCustomSelect(b, "SELECT id, v FROM la_bad ORDER BY id",
			[]string{"id", "v"}, []string{"INT4", "_LTREE"},
			[][]any{{int64(1), "{Top.Z}"}, {int64(3), "{Top.Z,NULL}"}}))
	}

	// Delete remaining invalid row; same index name now succeeds, then drop for option tests.
	run(fixture.Exec("DELETE FROM la_bad WHERE id = 3", 1))
	run(fixture.Prepared(fixture.Exec(createSQL, 0)))
	run(fixture.Select("SELECT relname FROM pg_class WHERE relname='la_bad_i' AND relnamespace='public'::regnamespace::oid",
		[]string{"relname"}, []string{"NAME"}, [][]any{{"la_bad_i"}}))
	run(fixture.Exec("DROP INDEX la_bad_i", 0))
}

func laGiSTDiagOptions(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn, run func(fixture.Step)) {
	t.Helper()
	const prefix = "CREATE INDEX la_bad_i ON la_bad USING gist"
	const bounds = `Valid values are between "1" and "2024".`
	for _, tc := range []struct {
		name, suffix, code, msg, detail string
	}{
		{"siglen_zero", "(v gist__ltree_ops(siglen=0))", "22023", `value 0 out of bounds for option "siglen"`, bounds},
		{"siglen_over", "(v gist__ltree_ops(siglen=2025))", "22023", `value 2025 out of bounds for option "siglen"`, bounds},
		{"siglen_bogus", "(v gist__ltree_ops(siglen=bogus))", "22023", `invalid value for integer option "siglen": bogus`, ""},
		{"siglen_dup", "(v gist__ltree_ops(siglen=1,siglen=2))", "22023", `parameter "siglen" specified more than once`, ""},
		{"unknown_opt", "(v gist__ltree_ops(bogus=1))", "22023", `unrecognized parameter "bogus"`, ""},
		{"rel_siglen", "(v) WITH (siglen=1)", "22023", `unrecognized parameter "siglen"`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := fixture.ControlsReferenceDiagnostic(tc.code, tc.msg)
			want.Detail = tc.detail
			for _, prepared := range []bool{false, true} {
				s := fixture.ErrorDiagnostic(prefix+tc.suffix, want)
				s.Prepared, s.ErrorStage = prepared, "execute"
				fixture.RunStep(t, p.Ctx, conn, b.Recorder, s)
				laGiSTDiagNoIndex(func(st fixture.Step) { fixture.RunStep(t, p.Ctx, conn, b.Recorder, st) })
			}
		})
	}
}

func laGiSTDiagQueryArrays(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn, run func(fixture.Step)) {
	t.Helper()
	run(fixture.Exec("INSERT INTO la_bad VALUES (5, NULL)", 1))
	run(fixture.Exec("CREATE INDEX la_bad_i ON la_bad USING gist(v gist__ltree_ops(siglen=1))", 0))

	// Whole-NULL row (id=5) projects NULL without tripping invalid RHS lquery[].
	nullRow := fixture.Select("SELECT v ? '{NULL}'::lquery[] AS m FROM la_bad WHERE id = 5",
		[]string{"m"}, []string{"BOOL"}, [][]any{{nil}})
	classRoutes(t, p, b, conn, nullRow)

	nullErr := fixture.ControlsReferenceDiagnostic("22004", "array must not contain nulls")
	rankErr := fixture.ControlsReferenceDiagnostic("2202E", "array must be one-dimensional")

	// Direct and fresh prepared errors on non-NULL row id=1.
	for _, tc := range []struct {
		q    string
		want fixture.Diagnostic
	}{
		{"SELECT v ? '{NULL}'::lquery[] AS m FROM la_bad WHERE id = 1", nullErr},
		{"SELECT v ? '{{Top.Z,NULL}}'::lquery[] AS m FROM la_bad WHERE id = 1", rankErr},
	} {
		for _, prepared := range []bool{false, true} {
			s := fixture.ErrorDiagnostic(tc.q, tc.want)
			s.SelectRows, s.Prepared, s.ErrorStage = true, prepared, "execute"
			run(s)
		}
	}

	// Held same typed parameter recovers cleanly after execution errors.
	const heldSQL = "SELECT id FROM la_bad WHERE id = 1 AND v ? $1::lquery[] ORDER BY id"
	held := classHeld(t, p, conn, heldSQL)
	okStep := laGiSTIDsStep(heldSQL, []int64{1}, "{Top.Z}")
	fixture.RunStep(t, p.Ctx, held, b.Recorder, okStep)

	badNull := fixture.ErrorDiagnostic(heldSQL, nullErr, "{NULL}")
	badNull.SelectRows, badNull.ErrorStage = true, "execute"
	fixture.RunStep(t, p.Ctx, held, b.Recorder, badNull)

	badRank := fixture.ErrorDiagnostic(heldSQL, rankErr, "{{Top.Z,NULL}}")
	badRank.SelectRows, badRank.ErrorStage = true, "execute"
	fixture.RunStep(t, p.Ctx, held, b.Recorder, badRank)

	// Connection and held statement remain healthy after errors.
	fixture.RunStep(t, p.Ctx, held, b.Recorder, okStep)
}
