package reference_test

import (
	"database/sql"
	"stuntgres/reference/fixture"
	"testing"
)

func driverCursorStep(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, prepared bool, s fixture.Step) {
	t.Helper()
	if prepared {
		s = fixture.Prepared(s)
	}
	sqlCursorStep(t, p, b, c, s)
}

// Source: psycopg/psycopg, psycopg/psycopg/_server_cursor_base.py (_declare_gen, _fetch_gen, scroll, _close_gen), tag 3.3.9.
func TestReferenceDriverPsycopgServerCursor(t *testing.T) {
	cols := []string{"generate_series"}
	types := []string{"INT4"}
	firstTwo := [][]any{{int64(1)}, {int64(2)}}
	restThree := [][]any{{int64(3)}, {int64(4)}, {int64(5)}}
	afterMove := [][]any{{int64(2)}, {int64(3)}}

	pgcScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		for _, mode := range []struct {
			name     string
			prepared bool
		}{
			{"direct", false},
			{"prepared", true},
		} {
			t.Run("no-scroll-in-tx/"+mode.name, func(t *testing.T) {
				driverCursorStep(t, p, b, c, mode.prepared, fixture.Exec("BEGIN", 0))
				driverCursorStep(t, p, b, c, mode.prepared, fixture.Exec(`DECLARE "c" NO SCROLL CURSOR FOR select generate_series(1,5)`, 0))
				driverCursorStep(t, p, b, c, mode.prepared, fixture.Select(`FETCH FORWARD 2 FROM "c"`, cols, types, firstTwo))
				driverCursorStep(t, p, b, c, mode.prepared, fixture.Select(`FETCH FORWARD ALL FROM "c"`, cols, types, restThree))
				driverCursorStep(t, p, b, c, mode.prepared, fixture.Exec(`CLOSE "c"`, 0))
				driverCursorStep(t, p, b, c, mode.prepared, fixture.Exec("COMMIT", 0))
			})
			t.Run("scroll-move-absolute/"+mode.name, func(t *testing.T) {
				driverCursorStep(t, p, b, c, mode.prepared, fixture.Exec("BEGIN", 0))
				driverCursorStep(t, p, b, c, mode.prepared, fixture.Exec(`DECLARE "c" SCROLL CURSOR FOR select generate_series(1,5)`, 0))
				driverCursorStep(t, p, b, c, mode.prepared, fixture.Exec(`MOVE ABSOLUTE 1 FROM "c"`, 1))
				driverCursorStep(t, p, b, c, mode.prepared, fixture.Select(`FETCH FORWARD 2 FROM "c"`, cols, types, afterMove))
				driverCursorStep(t, p, b, c, mode.prepared, fixture.Exec(`CLOSE "c"`, 0))
				driverCursorStep(t, p, b, c, mode.prepared, fixture.Exec("COMMIT", 0))
			})
			t.Run("with-hold-outside-tx/"+mode.name, func(t *testing.T) {
				driverCursorStep(t, p, b, c, mode.prepared, fixture.Exec(`DECLARE "c" NO SCROLL CURSOR WITH HOLD FOR select generate_series(1,5)`, 0))
				driverCursorStep(t, p, b, c, mode.prepared, fixture.Select(`FETCH FORWARD 2 FROM "c"`, cols, types, firstTwo))
				driverCursorStep(t, p, b, c, mode.prepared, fixture.Select(`FETCH FORWARD ALL FROM "c"`, cols, types, restThree))
				driverCursorStep(t, p, b, c, mode.prepared, fixture.Exec(`CLOSE "c"`, 0))
			})
		}
	})
}

// Source: psycopg/psycopg, psycopg/psycopg/_server_cursor_base.py (_close_gen), tag 3.3.9.
func TestReferenceDriverPsycopgCursorExists(t *testing.T) {
	const q = "SELECT 1 FROM pg_catalog.pg_cursors WHERE name = $1"
	cols := []string{"?column?"}
	types := []string{"INT4"}
	absent := fixture.Select(q, cols, types, [][]any{}, "c")
	present := fixture.Select(q, cols, types, [][]any{{int64(1)}}, "c")

	pgcScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		sqlCursorStep(t, p, b, c, absent)
		sqlCursorStep(t, p, b, c, fixture.Prepared(absent))

		sqlCursorStep(t, p, b, c, fixture.Exec("BEGIN", 0))
		sqlCursorStep(t, p, b, c, fixture.Exec(`DECLARE "c" NO SCROLL CURSOR FOR select generate_series(1,5)`, 0))
		sqlCursorStep(t, p, b, c, present)
		sqlCursorStep(t, p, b, c, fixture.Prepared(present))

		sqlCursorStep(t, p, b, c, fixture.Exec(`CLOSE "c"`, 0))
		sqlCursorStep(t, p, b, c, absent)
		sqlCursorStep(t, p, b, c, fixture.Prepared(absent))
		sqlCursorStep(t, p, b, c, fixture.Exec("COMMIT", 0))
	})
}
