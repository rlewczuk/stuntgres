package reference_test

import (
	"context"
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceLtreeArrayGiSTLifecycle(t *testing.T) {
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		run(fixture.Exec("CREATE EXTENSION ltree", 0))
		run(fixture.Exec("CREATE TABLE la(id integer NOT NULL, v ltree[])", 0))
		run(fixture.Exec(laGiSTCommonInsert, 7))
		run(fixture.Exec("CREATE INDEX la_i ON la USING gist(v gist__ltree_ops(siglen=1))", 0))

		const matchSQL = "SELECT id FROM la WHERE v ~ $1::lquery ORDER BY id"
		held := classHeld(t, p, conn, matchSQL)
		fixture.RunStep(t, p.Ctx, held, b.Recorder, laGiSTIDsStep(matchSQL, []int64{1, 3, 7}, "Top.Z"))

		// Native eager rows outlive later mutations and TRUNCATE.
		const snapshotSQL = "SELECT id, v FROM la ORDER BY id"
		preStep := laGiSTCustomSelect(b, snapshotSQL, []string{"id", "v"}, []string{"INT4", "_LTREE"}, [][]any{
			{int64(1), "[0:2]={Top.Z,Top.A,Top.Z}"},
			{int64(2), "{Z.Top,A.Top}"},
			{int64(3), "{Top.Z,Z.Top}"},
			{int64(4), "{}"},
			{int64(5), nil},
			{int64(6), "{Other}"},
			{int64(7), "[0:2]={Top.Z,Top.A,Top.Z}"},
		})
		var preRows *sql.Rows
		if !b.PG {
			ctx := context.WithValue(p.Ctx, fixture.RecorderKey{}, b.Recorder)
			var err error
			preRows, err = b.DB.QueryContext(ctx, snapshotSQL)
			if err != nil {
				t.Fatal(err)
			}
			defer preRows.Close()
		}

		// DML maintenance: INSERT, UPDATE (reordered elements), DELETE, NULL->non-NULL, non-NULL->NULL.
		run(fixture.Exec("INSERT INTO la VALUES (8, '{Top.Z}')", 1))
		run(fixture.Exec("UPDATE la SET v = '{Top.A,Top.Z,Top.Z}' WHERE id = 1", 1))
		run(fixture.Exec("DELETE FROM la WHERE id = 3", 1))
		run(fixture.Exec("UPDATE la SET v = '{Top.Z}' WHERE id = 5", 1))
		run(fixture.Exec("UPDATE la SET v = NULL WHERE id = 7", 1))

		fixture.RunStep(t, p.Ctx, held, b.Recorder, laGiSTIDsStep(matchSQL, []int64{1, 5, 8}, "Top.Z"))
		firsts := laGiSTCustomSelect(b,
			"SELECT id, v ?~ 'Top.*'::lquery AS first_val FROM la WHERE v ~ 'Top.Z'::lquery ORDER BY id",
			[]string{"id", "first_val"}, []string{"INT4", "LTREE"},
			[][]any{{int64(1), "Top.A"}, {int64(5), "Top.Z"}, {int64(8), "Top.Z"}})
		classRoutes(t, p, b, conn, firsts)

		// Explicit transaction with SAVEPOINT: statement-time errors (before RETURNING/COMMIT), then rollback to savepoint.
		run(fixture.Exec("BEGIN", 0))
		defer conn.ExecContext(p.Ctx, "ROLLBACK")
		run(fixture.Exec("SAVEPOINT ready", 0))
		badInsert := fixture.ErrorDiagnostic(
			"INSERT INTO la VALUES (9, '{Top.Z}'), (10, '{Top.Z,NULL}') RETURNING id",
			fixture.ControlsReferenceDiagnostic("22004", "array must not contain nulls"))
		badInsert.SelectRows, badInsert.ErrorStage = true, "execute"
		run(badInsert)
		run(fixture.Exec("ROLLBACK TO SAVEPOINT ready", 0))

		badUpdate := fixture.ErrorDiagnostic(
			"UPDATE la SET v = '{{Top.Z,Top.A}}' WHERE id = 8",
			fixture.ControlsReferenceDiagnostic("2202E", "array must be one-dimensional"))
		badUpdate.ErrorStage = "execute"
		run(badUpdate)
		run(fixture.Exec("ROLLBACK TO SAVEPOINT ready", 0))
		run(fixture.Exec("COMMIT", 0))

		fixture.RunStep(t, p.Ctx, held, b.Recorder, laGiSTIDsStep(matchSQL, []int64{1, 5, 8}, "Top.Z"))
		classRoutes(t, p, b, conn, firsts)

		// Positive rollback-to-savepoint reverts membership cleanly.
		run(fixture.Exec("BEGIN", 0))
		run(fixture.Exec("SAVEPOINT sp", 0))
		run(fixture.Exec("INSERT INTO la VALUES (9, '{Top.Z}')", 1))
		fixture.RunStep(t, p.Ctx, held, b.Recorder, laGiSTIDsStep(matchSQL, []int64{1, 5, 8, 9}, "Top.Z"))
		run(fixture.Exec("ROLLBACK TO SAVEPOINT sp", 0))
		fixture.RunStep(t, p.Ctx, held, b.Recorder, laGiSTIDsStep(matchSQL, []int64{1, 5, 8}, "Top.Z"))
		run(fixture.Exec("COMMIT", 0))

		// TRUNCATE resets index membership; new insert indexes cleanly; pre-mutation cursor still sees old snapshot.
		run(fixture.Exec("TRUNCATE la", 0))
		fixture.RunStep(t, p.Ctx, held, b.Recorder, laGiSTIDsStep(matchSQL, nil, "Top.Z"))
		run(fixture.Exec("INSERT INTO la VALUES (11, '{Top.Z}')", 1))
		fixture.RunStep(t, p.Ctx, held, b.Recorder, laGiSTIDsStep(matchSQL, []int64{11}, "Top.Z"))
		if preRows != nil {
			laGiSTConsumeCursor(t, b, preRows, preStep)
		}

		// Partial, derived expression, and INCLUDE-only admission boundaries.
		laGiSTLifecyclePartialExprInclude(t, p, b, conn, run)
	})
}

func laGiSTLifecyclePartialExprInclude(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn, run func(fixture.Step)) {
	t.Helper()

	// Partial index: nonmember rows skip compression admission; moving into predicate enforces it.
	run(fixture.Exec("CREATE TABLE la_partial(id integer NOT NULL, v ltree[])", 0))
	run(fixture.Exec("CREATE INDEX la_partial_i ON la_partial USING gist(v) WHERE id > 0", 0))
	run(fixture.Exec("INSERT INTO la_partial VALUES (0, '{Top.Z,NULL}'), (-1, '{{Top.Z,Top.A}}'), (1, '{Top.Z}')", 3))
	run(fixture.ErrorDiagnostic("UPDATE la_partial SET id = 2 WHERE id = 0",
		fixture.ControlsReferenceDiagnostic("22004", "array must not contain nulls")))
	run(fixture.ErrorDiagnostic("UPDATE la_partial SET id = 3 WHERE id = -1",
		fixture.ControlsReferenceDiagnostic("2202E", "array must be one-dimensional")))
	run(laGiSTCustomSelect(b, "SELECT id, v FROM la_partial ORDER BY id",
		[]string{"id", "v"}, []string{"INT4", "_LTREE"},
		[][]any{{int64(-1), "{{Top.Z,Top.A}}"}, {int64(0), "{Top.Z,NULL}"}, {int64(1), "{Top.Z}"}}))

	// Derived expression index: same compression admission on evaluated keys.
	run(fixture.Exec("CREATE TABLE la_expr(id integer NOT NULL, v ltree[])", 0))
	run(fixture.Exec("CREATE INDEX la_expr_i ON la_expr USING gist((CASE WHEN id > 0 THEN v ELSE NULL::ltree[] END))", 0))
	run(fixture.Exec("INSERT INTO la_expr VALUES (0, '{Top.Z,NULL}'), (1, '{Top.Z}')", 2))
	run(fixture.ErrorDiagnostic("INSERT INTO la_expr VALUES (2, '{Top.Z,NULL}')",
		fixture.ControlsReferenceDiagnostic("22004", "array must not contain nulls")))
	run(fixture.ErrorDiagnostic("INSERT INTO la_expr VALUES (3, '{{Top.Z,Top.A}}')",
		fixture.ControlsReferenceDiagnostic("2202E", "array must be one-dimensional")))
	run(fixture.Select("SELECT id FROM la_expr ORDER BY id", []string{"id"}, []string{"INT4"}, [][]any{{int64(0)}, {int64(1)}}))

	// INCLUDE-only column does not run array compression.
	run(fixture.Exec("CREATE TABLE la_inc(id integer NOT NULL, k ltree[], extra ltree[])", 0))
	run(fixture.Exec("CREATE INDEX la_inc_i ON la_inc USING gist(k) INCLUDE(extra)", 0))
	run(fixture.Exec("INSERT INTO la_inc VALUES (1, '{Top.Z}', '{Top.Z,NULL}'), (2, '{Top.A}', '{{Top.Z,Top.A}}')", 2))
	run(laGiSTCustomSelect(b, "SELECT id, k, extra FROM la_inc ORDER BY id",
		[]string{"id", "k", "extra"}, []string{"INT4", "_LTREE", "_LTREE"},
		[][]any{
			{int64(1), "{Top.Z}", "{Top.Z,NULL}"},
			{int64(2), "{Top.A}", "{{Top.Z,Top.A}}"},
		}))
}
