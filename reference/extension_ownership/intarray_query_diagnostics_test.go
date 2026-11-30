package reference_test

import (
	"database/sql"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceIntarrayQueryDiagnostics(t *testing.T) {
	intarrayQueryScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("SET search_path=ia_provider,public", 0))
		t.Run("typed_text", func(t *testing.T) {
			for _, tc := range []struct {
				query, signature string
				position         int
			}{
				{"SELECT ARRAY[1] OPERATOR(ia_provider.@@) '1'::text AS hit", "integer[] ia_provider.@@ text", 17},
				{"SELECT '1'::text OPERATOR(ia_provider.~~) ARRAY[1] AS hit", "text ia_provider.~~ integer[]", 18},
			} {
				d := fixture.ControlsReferenceDiagnostic("42883", "operator does not exist: "+tc.signature)
				d.Hint = "No operator matches the given name and argument types. You might need to add explicit type casts."
				d.Position = fixture.Position(tc.position)
				intarrayQuerySelectError(t, p, b, c, true, tc.query, d)
			}
		})
		t.Run("malformed_literals", func(t *testing.T) {
			for _, tc := range []struct {
				query    string
				position int
			}{
				{"SELECT ARRAY[1] @@ '1&&2'::query_int AS hit", 20},
				{"/*é*/ SELECT ARRAY[1] @@ '1&&2'::query_int AS hit", 26},
				{"SELECT NULL::integer[] @@ '1&&2'::query_int AS hit", 27},
			} {
				d := fixture.ControlsReferenceDiagnostic("42601", "syntax error")
				d.Position = fixture.Position(tc.position)
				intarrayQuerySelectError(t, p, b, c, true, tc.query, d)
			}
		})
		t.Run("malformed_parameters", func(t *testing.T) {
			d := fixture.ControlsReferenceDiagnostic("42601", "syntax error")
			d.Context = "unnamed portal parameter $1 = '...'"
			intarrayQuerySelectError(t, p, b, c, false, "SELECT ARRAY[1] @@ $1 AS hit", d, "1&&2")
			intarrayQuerySelectError(t, p, b, c, false, "SELECT ARRAY[1] @@ $1::query_int AS hit", d, "1&&2")
			d.Context = "unnamed portal parameter $2 = '...'"
			intarrayQuerySelectError(t, p, b, c, false, "SELECT $2 ~~ $1::integer[] AS hit", d, nil, "1&&2")
			d = fixture.ControlsReferenceDiagnostic("54001", "statement too complex")
			d.Context = "unnamed portal parameter $1 = '...'"
			intarrayQuerySelectError(t, p, b, c, false, "SELECT ARRAY[1] @@ $1 AS hit", d, strings.Repeat("!", 17)+"1")
		})
		t.Run("null_elements", func(t *testing.T) {
			d := fixture.ControlsReferenceDiagnostic("22004", "array must not contain nulls")
			for _, q := range []string{
				"SELECT '{{1,NULL},{2,3}}'::integer[] @@ '1|2'::query_int AS hit",
				"SELECT '1|2'::query_int ~~ '{{1,NULL},{2,3}}'::integer[] AS hit",
				"SELECT ia_provider.boolop('{{1,NULL},{2,3}}'::integer[], '1|2'::query_int) AS hit",
				"SELECT ia_provider.rboolop('1|2'::query_int, '{{1,NULL},{2,3}}'::integer[]) AS hit",
			} {
				intarrayQuerySelectError(t, p, b, c, false, q, d)
			}
		})
		t.Run("row_effects", func(t *testing.T) {
			intarrayQueryRowEffects(t, p, b, c)
		})
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("RESET search_path", 0))
	})
}

func intarrayQuerySelectError(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, prepareFailure bool, query string, d fixture.Diagnostic, args ...any) {
	t.Helper()
	s := fixture.ErrorDiagnostic(query, d, args...)
	s.SelectRows, s.ErrorStage = true, "execute"
	fixture.RunStep(t, p.Ctx, c, b.Recorder, s)
	if prepareFailure {
		s.ErrorStage = "prepare"
	}
	fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Prepared(s))
}

func intarrayQueryRowEffects(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
	run(fixture.Exec("CREATE TABLE iq_diag(id integer NOT NULL,a integer[],hit boolean)", 0))
	run(fixture.Exec("INSERT INTO iq_diag VALUES (1,ARRAY[1,2],false),(2,ARRAY[1],true),(3,NULL,NULL)", 3))

	filter := fixture.Select("SELECT id,hit FROM iq_diag WHERE a @@ '1&!2' ORDER BY id", []string{"id", "hit"}, []string{"INT4", "BOOL"}, [][]any{{int64(2), true}})
	filter.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
		fixture.DriverBasicMetadata(t, rows, b.PG, filter.Types, []bool{false, true})
	}
	intarrayQueryBoth(t, p, b, c, filter)

	cols, types := []string{"id", "a", "hit"}, []string{"INT4", "_INT4", "BOOL"}
	read := func(rows [][]any) fixture.Step {
		return fixture.ArrayReferenceSelect("SELECT id,a,hit FROM iq_diag ORDER BY id", cols, types, types, rows, b.PG)
	}
	original := read([][]any{{int64(1), "{1,2}", false}, {int64(2), "{1}", true}, {int64(3), nil, nil}})
	run(original)

	d := fixture.ControlsReferenceDiagnostic("42601", "syntax error")
	d.Position = fixture.Position(29)
	badUpdate := fixture.ErrorDiagnostic("UPDATE iq_diag SET hit=a @@ '1&&2'::ia_provider.query_int", d)
	badUpdate.ErrorStage = "execute"
	d.Position, d.Context = "", "unnamed portal parameter $2 = '...'"
	badInsert := fixture.ErrorDiagnostic("INSERT INTO iq_diag VALUES (4,ARRAY[1],ARRAY[1] @@ $1),(5,ARRAY[2],ARRAY[2] @@ $2)", d, "1", "1&&2")
	badInsert.ErrorStage = "execute"
	run(badUpdate)
	run(original)
	run(badInsert)
	run(original)
	badUpdate.ErrorStage = "prepare"
	run(fixture.Prepared(badUpdate))
	run(original)
	run(fixture.Prepared(badInsert))
	run(original)

	const update = "UPDATE iq_diag SET hit=a @@ $1"
	run(fixture.Exec(update, 3, "1&2"))
	run(read([][]any{{int64(1), "{1,2}", true}, {int64(2), "{1}", false}, {int64(3), nil, nil}}))
	run(fixture.Prepared(fixture.Exec(update, 3, "!2")))
	run(read([][]any{{int64(1), "{1,2}", false}, {int64(2), "{1}", true}, {int64(3), nil, nil}}))
}
