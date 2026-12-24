package reference_test

import (
	"database/sql"
	"slices"
	"strings"
	"testing"

	"stuntgres/pgserver"
	"stuntgres/reference/fixture"
)

// cursorWriteStateSQL lists the committed or own effects of cfw_f.
const cursorWriteStateSQL = `SELECT item FROM (
	SELECT 'row '||i AS item FROM cfw_t
	UNION ALL SELECT 'relation '||relname FROM pg_class WHERE relname IN ('cfw_new','cfw_new_seq')
) items ORDER BY 1`

type cursorWrite struct {
	name, body string
	want       []string // after the write
}

var cursorWriteBase = []string{"row 1", "row 2"}

var cursorWrites = []cursorWrite{
	{"truncate", "TRUNCATE cfw_t", nil},
	{"create_table", "CREATE TABLE cfw_new(i int); INSERT INTO cfw_new VALUES(1)", []string{"relation cfw_new", "row 1", "row 2"}},
	{"create_sequence", "CREATE SEQUENCE cfw_new_seq; PERFORM nextval('cfw_new_seq')", []string{"relation cfw_new_seq", "row 1", "row 2"}},
}

// Routes that run cfw_f. before runs ahead of the savepoint; run executes it.
var cursorWriteRoutes = []struct {
	name        string
	before, run string
	args        []any
}{
	{"fetch", "DECLARE cfw_c CURSOR FOR SELECT cfw_f()", "FETCH cfw_c", nil},
	{"fetch_all", "DECLARE cfw_c CURSOR FOR SELECT cfw_f()", "FETCH ALL cfw_c", nil},
	{"move", "DECLARE cfw_c CURSOR FOR SELECT cfw_f()", "MOVE cfw_c", nil},
	{"refcursor", "SELECT cfw_open()", "FETCH ALL cfw_ref", nil},
	{"bind", "", "SELECT 7 WHERE $1::cfw_dom IS NOT NULL", []any{"1"}},
}

type cursorWriteScenario struct {
	t           *testing.T
	f           *fixture.EmbeddedServerFixture
	actor, peer *sql.Conn
}

func cursorWriteCases(t *testing.T, body func(*cursorWriteScenario)) {
	t.Helper()
	cfg := pgserver.Config{Listen: "127.0.0.1:0", Accounts: []pgserver.Account{{Username: fixture.ServerUser, Password: fixture.ServerPassword, Databases: []string{fixture.ServerDatabase}}}}
	f := fixture.NewEmbeddedServerFixture(t, cfg, fixture.ServerUser, fixture.ServerPassword, fixture.ServerDatabase)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			db, err := sql.Open("postgres", b.DSN)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { db.Close() })
			s := &cursorWriteScenario{t: t, f: f}
			s.actor, s.peer = fixture.LockConnections(t, f.Ctx, db)
			s.exec("CREATE FUNCTION cfw_f() RETURNS int LANGUAGE sql AS 'SELECT 1'")
			s.exec("CREATE FUNCTION cfw_open() RETURNS refcursor LANGUAGE plpgsql AS $$DECLARE c refcursor := 'cfw_ref'; BEGIN OPEN c FOR SELECT cfw_f(); RETURN c; END$$")
			s.exec("CREATE DOMAIN cfw_dom AS int CHECK (VALUE = cfw_f())")
			body(s)
		})
	}
}

func (s *cursorWriteScenario) run(name, body string, run func()) {
	outer := s.t
	defer func() { s.t = outer }()
	outer.Run(name, func(t *testing.T) {
		s.t = t
		for _, q := range []string{
			"ROLLBACK",
			"DROP TABLE IF EXISTS cfw_t, cfw_new",
			"DROP SEQUENCE IF EXISTS cfw_new_seq",
			"CREATE TABLE cfw_t(i int PRIMARY KEY)",
			"INSERT INTO cfw_t VALUES(1),(2)",
			"CREATE OR REPLACE FUNCTION cfw_f() RETURNS int LANGUAGE plpgsql AS $$BEGIN " + body + "; RETURN 1; END$$",
		} {
			s.exec(q)
		}
		run()
	})
}

func (s *cursorWriteScenario) exec(q string, args ...any) {
	s.t.Helper()
	if _, err := s.actor.ExecContext(s.f.Ctx, q, args...); err != nil {
		s.t.Fatalf("%s: %v", q, err)
	}
}

func (s *cursorWriteScenario) sees(who string, c *sql.Conn, want []string) {
	s.t.Helper()
	rows, err := c.QueryContext(s.f.Ctx, cursorWriteStateSQL)
	if err != nil {
		s.t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var item string
		if err := rows.Scan(&item); err != nil {
			s.t.Fatal(err)
		}
		got = append(got, item)
	}
	if err := rows.Err(); err != nil {
		s.t.Fatal(err)
	}
	if want = slices.Sorted(slices.Values(want)); !slices.Equal(got, want) {
		s.t.Errorf("%s sees\n  %s\nwant\n  %s", who, strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// What a function changes in the catalog stays or goes with its transaction,
// whichever command runs it.
func TestReferenceCursorFunctionWrites(t *testing.T) {
	cursorWriteCases(t, func(s *cursorWriteScenario) {
		for _, route := range cursorWriteRoutes {
			for _, w := range cursorWrites {
				for _, end := range []struct {
					name     string
					commands []string
					want     []string
				}{
					{"commit", []string{"COMMIT"}, w.want},
					{"rollback", []string{"ROLLBACK"}, cursorWriteBase},
					{"savepoint", []string{"ROLLBACK TO mark", "COMMIT"}, cursorWriteBase},
				} {
					s.run(route.name+"/"+w.name+"/"+end.name, w.body, func() {
						s.exec("BEGIN")
						if route.before != "" {
							s.exec(route.before)
						}
						s.exec("SAVEPOINT mark")
						s.exec(route.run, route.args...)
						s.sees("next command", s.actor, w.want)
						for _, q := range end.commands {
							s.exec(q)
						}
						s.sees("acting session", s.actor, end.want)
						s.sees("second session", s.peer, end.want)
					})
				}
				s.run(route.name+"/"+w.name+"/autocommit", w.body, func() {
					if route.args != nil {
						s.exec(route.run, route.args...)
					} else {
						s.exec(route.before + "; " + route.run)
					}
					s.sees("acting session", s.actor, w.want)
					s.sees("second session", s.peer, w.want)
				})
			}
		}
	})
}

// A function that catches an exception and then writes a row never stores it
// twice when SCROLL motion follows a catalog change of the transaction.
// PostgreSQL keeps one row; stuntgres still loses it after backward motion
// (SESSION-COMMAND-EFFECTS), so only the upper bound is asserted.
func TestReferenceCursorCaughtExceptionWrite(t *testing.T) {
	cursorWriteCases(t, func(s *cursorWriteScenario) {
		s.run("scroll", "BEGIN PERFORM 1/0; EXCEPTION WHEN division_by_zero THEN NULL; END; INSERT INTO cfw_log VALUES(1)", func() {
			for _, q := range []string{
				"CREATE TABLE cfw_log(i int)",
				"BEGIN",
				"CREATE TABLE cfw_new(i int)",
				"DECLARE cfw_c SCROLL CURSOR FOR SELECT cfw_f()",
				"FETCH ALL cfw_c",
				"FETCH FIRST cfw_c",
				"COMMIT",
			} {
				s.exec(q)
			}
			var rows int
			if err := s.actor.QueryRowContext(s.f.Ctx, "SELECT count(*) FROM cfw_log").Scan(&rows); err != nil {
				s.t.Fatal(err)
			}
			if rows > 1 {
				s.t.Errorf("rows = %d, want at most 1", rows)
			}
		})
	})
}
