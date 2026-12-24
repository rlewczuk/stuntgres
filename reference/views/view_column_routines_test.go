package reference_test

import (
	"bytes"
	"database/sql"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

// viewRoutineText reads the body in the text of a function, in lower case and
// without white space, quotes and the function's name before a parameter.
func viewRoutineText(name, body string) fixture.Step {
	return fixture.Select("SELECT lower(regexp_replace(replace(substring(pg_get_functiondef('"+name+"'::regproc) FROM 'ATOMIC(.*)END'), '"+name+".', ''), '[\\s\"]', '', 'g')) AS d", []string{"d"}, []string{"TEXT"}, [][]any{{body}})
}

func viewRoutineRows(rows ...[]any) fixture.Step {
	return fixture.Select("SELECT k, i FROM b ORDER BY k", []string{"k", "i"}, []string{"INT4", "INT4"}, rows)
}

// w is narrower than its table and in another order; o also has a computed
// column between the others.
func viewRoutineSetup() []fixture.Step {
	return []fixture.Step{
		fixture.Exec("CREATE TABLE b(k INT PRIMARY KEY, x INT, i INT, aa INT[])", 0),
		fixture.Exec("CREATE VIEW w AS SELECT i AS ii, k AS kk FROM b", 0),
		fixture.Exec("CREATE VIEW o AS SELECT i AS ii, 1 AS one, k AS kk, aa FROM b WHERE k < 100", 0),
		fixture.Exec("INSERT INTO b VALUES (1,2,5,'{1,2}')", 1),
		fixture.Exec("CREATE FUNCTION f_up() RETURNS void LANGUAGE sql BEGIN ATOMIC UPDATE w SET ii = ii + 1 WHERE kk = 1; END", 0),
		fixture.Exec("CREATE FUNCTION f_set() RETURNS SETOF int LANGUAGE sql BEGIN ATOMIC UPDATE o SET (kk, ii) = (o.kk + 1, 7), aa[2] = 9 WHERE o.one = 1 RETURNING ii; END", 0),
		fixture.Exec("CREATE FUNCTION f_ins(n int) RETURNS int LANGUAGE sql BEGIN ATOMIC INSERT INTO w(kk, ii) VALUES (n, 3) RETURNING ii; END", 0),
		fixture.Exec("CREATE FUNCTION f_con(n int) RETURNS void LANGUAGE sql BEGIN ATOMIC INSERT INTO w(kk) VALUES (n) ON CONFLICT (kk) DO UPDATE SET ii = 100; END", 0),
		fixture.Exec("CREATE FUNCTION f_exc(n int) RETURNS int LANGUAGE sql BEGIN ATOMIC INSERT INTO o(kk, ii) VALUES (n, 1) ON CONFLICT (kk) DO UPDATE SET ii = o.ii + excluded.ii WHERE o.kk = excluded.kk RETURNING ii; END", 0),
		fixture.Exec("CREATE FUNCTION f_cte(n int) RETURNS int LANGUAGE sql BEGIN ATOMIC WITH c AS (INSERT INTO w(kk) VALUES (n) ON CONFLICT (kk) DO UPDATE SET ii = 100 RETURNING ii, kk) SELECT ii FROM c; END", 0),
		fixture.Exec("CREATE FUNCTION f_del(n int) RETURNS void LANGUAGE sql BEGIN ATOMIC DELETE FROM w WHERE kk = n; END", 0),
	}
}

func TestReferenceViewColumnsRoutineText(t *testing.T) {
	viewColumnRun(t, append(viewRoutineSetup(),
		viewRoutineText("f_up", "updatewsetii=(w.ii+1)where(w.kk=1);"),
		viewRoutineText("f_set", "updateosetkk=(o.kk+1),ii=7,aa[2]=9where(o.one=1)returningo.ii;"),
		viewRoutineText("f_ins", "insertintow(kk,ii)values(n,3)returningw.ii;"),
		viewRoutineText("f_con", "insertintow(kk)values(n)onconflict(kk)doupdatesetii=100;"),
		viewRoutineText("f_exc", "insertintoo(kk,ii)values(n,1)onconflict(kk)doupdatesetii=(o.ii+excluded.ii)where(o.kk=excluded.kk)returningo.ii;"),
		viewRoutineText("f_cte", "withcas(insertintow(kk)values(n)onconflict(kk)doupdatesetii=100returningw.ii,w.kk)selectc.iifromc;"),
		viewRoutineText("f_del", "deletefromwwhere(w.kk=n);"),
		fixture.Exec("ALTER VIEW w RENAME COLUMN ii TO jj", 0),
		viewRoutineText("f_con", "insertintow(kk)values(n)onconflict(kk)doupdatesetjj=100;"),
	)...)
}

func TestReferenceViewColumnsRoutineDependencies(t *testing.T) {
	dependencies := func(name string, columns ...any) fixture.Step {
		rows := make([][]any, len(columns))
		for i, column := range columns {
			rows[i] = []any{column}
		}
		return fixture.Select("SELECT c.relname || '.' || a.attname AS c FROM pg_depend d JOIN pg_class c ON c.oid = d.refobjid JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum = d.refobjsubid WHERE d.classid = 'pg_proc'::regclass AND d.objid = '"+name+"'::regproc AND d.refclassid = 'pg_class'::regclass AND d.refobjsubid > 0 ORDER BY 1", []string{"c"}, []string{"TEXT"}, rows)
	}
	viewColumnRun(t, append(viewRoutineSetup(),
		fixture.Exec("CREATE FUNCTION f_one() RETURNS void LANGUAGE sql BEGIN ATOMIC UPDATE o SET ii = 100; END", 0),
		dependencies("f_one", "o.ii"),
		dependencies("f_up", "w.ii", "w.kk"),
		dependencies("f_set", "o.aa", "o.ii", "o.kk", "o.one"),
		dependencies("f_ins", "w.ii", "w.kk"),
		dependencies("f_con", "w.ii", "w.kk"),
		dependencies("f_exc", "o.aa", "o.ii", "o.kk", "o.one"),
		dependencies("f_cte", "w.ii", "w.kk"),
		dependencies("f_del", "w.kk"),
	)...)
}

// viewRoutineCalls calls every function, starting from the one row of the setup.
func viewRoutineCalls() []fixture.Step {
	value := func(query string, values ...any) fixture.Step {
		rows := make([][]any, len(values))
		for i, v := range values {
			rows[i] = []any{v}
		}
		return fixture.Select(query, []string{"v"}, []string{"INT4"}, rows)
	}
	return []fixture.Step{
		fixture.Exec("SELECT f_up()", 1),
		viewRoutineRows([]any{int64(1), int64(6)}),
		value("SELECT f_ins(2) AS v", int64(3)),
		fixture.Exec("SELECT f_con(2), f_con(3)", 1),
		viewRoutineRows([]any{int64(1), int64(6)}, []any{int64(2), int64(100)}, []any{int64(3), nil}),
		value("SELECT f_exc(2) AS v", int64(101)),
		value("SELECT f_exc(4) AS v", int64(1)),
		value("SELECT f_cte(4) AS v", int64(100)),
		value("SELECT f_cte(5) AS v", nil),
		viewRoutineRows([]any{int64(1), int64(6)}, []any{int64(2), int64(101)}, []any{int64(3), nil}, []any{int64(4), int64(100)}, []any{int64(5), nil}),
		fixture.Exec("SELECT f_del(2), f_del(3), f_del(4), f_del(5)", 1),
		value("SELECT f_set() AS v", int64(7)),
		fixture.Select("SELECT k, i, aa[1] AS a, aa[2] AS b FROM b", []string{"k", "i", "a", "b"}, []string{"INT4", "INT4", "INT4", "INT4"}, [][]any{{int64(2), int64(7), int64(1), int64(9)}}),
	}
}

// The functions keep writing the columns they name when the table and the view
// change under them.
func TestReferenceViewColumnsRoutineCalls(t *testing.T) {
	steps := append(viewRoutineSetup(), viewRoutineCalls()...)
	viewColumnRun(t, append(steps,
		fixture.Exec("ALTER TABLE b DROP COLUMN x", 0),
		fixture.Exec("ALTER TABLE b ADD COLUMN y INT DEFAULT 4", 0),
		fixture.Exec("CREATE OR REPLACE VIEW w AS SELECT i AS ii, k AS kk, y FROM b", 0),
		fixture.Exec("SELECT f_con(2), f_con(9), f_del(1)", 1),
		viewRoutineRows([]any{int64(2), int64(100)}, []any{int64(9), nil}),
		fixture.Exec("CREATE OR REPLACE VIEW w AS SELECT i AS ii, k AS kk, y FROM b WHERE k < 9", 0),
		fixture.Exec("SELECT f_del(9), f_del(2)", 1),
		viewRoutineRows([]any{int64(9), nil}),
		fixture.Exec("CREATE RULE r AS ON DELETE TO w DO INSTEAD UPDATE b SET i = old.kk + 1 WHERE k = old.kk", 0),
		fixture.Exec("INSERT INTO w VALUES (1, 1)", 1),
		fixture.Exec("SELECT f_del(1)", 1),
		viewRoutineRows([]any{int64(1), int64(2)}, []any{int64(9), nil}),
	)...)
}

// The view of a function body reads other tables in its WHERE clause.
func TestReferenceViewColumnsRoutineSubquery(t *testing.T) {
	viewColumnRun(t,
		fixture.Exec("CREATE TABLE b(k INT PRIMARY KEY, x INT, i INT)", 0),
		fixture.Exec("CREATE TABLE s(z INT, id INT)", 0),
		fixture.Exec("INSERT INTO b VALUES (1,0,5),(2,0,6),(3,0,7)", 3),
		fixture.Exec("INSERT INTO s VALUES (9,1),(9,3)", 2),
		fixture.Exec("CREATE VIEW w AS SELECT i AS ii, k AS kk FROM b WHERE k IN (SELECT id FROM s)", 0),
		fixture.Exec("CREATE VIEW n AS SELECT kk AS k2, ii AS i2 FROM w WHERE EXISTS (SELECT FROM s WHERE z = 9 AND id = kk)", 0),
		fixture.Exec("CREATE FUNCTION f_up() RETURNS SETOF int LANGUAGE sql BEGIN ATOMIC WITH c AS (UPDATE n SET i2 = i2 * 10 FROM s WHERE s.id = k2 AND k2 < 3 RETURNING k2) UPDATE w SET ii = ii + 1 FROM c WHERE kk = c.k2 + 2 RETURNING ii; END", 0),
		fixture.Exec("CREATE FUNCTION f_del() RETURNS SETOF int LANGUAGE sql BEGIN ATOMIC DELETE FROM n USING s WHERE s.id = k2 RETURNING i2; END", 0),
		fixture.Select("SELECT f_up() AS v", []string{"v"}, []string{"INT4"}, [][]any{{int64(8)}}),
		viewRoutineRows([]any{int64(1), int64(50)}, []any{int64(2), int64(6)}, []any{int64(3), int64(8)}),
		fixture.Exec("ALTER TABLE s DROP COLUMN z CASCADE", 0),
		viewRoutineRows([]any{int64(1), int64(50)}, []any{int64(2), int64(6)}, []any{int64(3), int64(8)}),
	)
}

// A function body takes DEFAULT from the view, fires the view's INSTEAD
// OF trigger, and works through a view over a view with its CHECK OPTION.
func TestReferenceViewColumnsRoutineLayers(t *testing.T) {
	viewColumnRun(t,
		fixture.Exec("CREATE TABLE b(k INT PRIMARY KEY, x INT, i INT, t TEXT DEFAULT 'd')", 0),
		fixture.Exec("CREATE TABLE lg(a INT, n INT)", 0),
		fixture.Exec("INSERT INTO b(k, i) VALUES (1,5),(2,6)", 2),
		fixture.Exec("CREATE VIEW w AS SELECT i AS ii, t AS tt, k AS kk FROM b WHERE k < 50 WITH CHECK OPTION", 0),
		fixture.Exec("CREATE VIEW n AS SELECT kk AS k2, upper(tt) AS up, ii AS i2, tt AS t2 FROM w", 0),
		fixture.Exec("CREATE FUNCTION f_con(n int) RETURNS SETOF int LANGUAGE sql BEGIN ATOMIC INSERT INTO n(k2, i2) VALUES (n, 1), (n + 1, DEFAULT) ON CONFLICT (k2) DO UPDATE SET (t2, i2) = (excluded.up || 'x', n.i2 + excluded.k2) RETURNING i2; END", 0),
		fixture.Exec("CREATE FUNCTION f_def() RETURNS void LANGUAGE sql BEGIN ATOMIC UPDATE n SET t2 = DEFAULT, i2 = 0 WHERE k2 = 1; END", 0),
		fixture.Exec("CREATE FUNCTION f_key() RETURNS void LANGUAGE sql BEGIN ATOMIC UPDATE w SET kk = kk + 100; END", 0),
		viewColumnBag(fixture.Select("SELECT f_con(2) AS v", []string{"v"}, []string{"INT4"}, [][]any{{int64(8)}, {nil}})),
		fixture.Exec("SELECT f_def()", 1),
		fixture.Error("SELECT f_key()", "44000"),
		fixture.Select("SELECT k, i, t FROM b ORDER BY k", []string{"k", "i", "t"}, []string{"INT4", "INT4", "TEXT"}, [][]any{{int64(1), int64(0), nil}, {int64(2), int64(8), "Dx"}, {int64(3), nil, "d"}}),
		fixture.Exec("CREATE VIEW v AS SELECT DISTINCT i AS ii, k AS kk FROM b", 0),
		fixture.Exec("CREATE FUNCTION log() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN INSERT INTO lg VALUES (new.kk, new.ii); RETURN new; END'", 0),
		fixture.Exec("CREATE TRIGGER tr INSTEAD OF UPDATE ON v FOR EACH ROW EXECUTE FUNCTION log()", 0),
		fixture.Exec("CREATE FUNCTION f_tri() RETURNS int LANGUAGE sql BEGIN ATOMIC UPDATE v SET ii = ii + 100 WHERE kk = 2 RETURNING ii; END", 0),
		fixture.Select("SELECT f_tri() AS v", []string{"v"}, []string{"INT4"}, [][]any{{int64(108)}}),
		fixture.Select("SELECT a, n FROM lg", []string{"a", "n"}, []string{"INT4", "INT4"}, [][]any{{int64(2), int64(108)}}),
	)
}

// A call checks the caller's rights on the view and the owner's on the tables.
func TestReferenceViewColumnsRoutineRights(t *testing.T) {
	const user, owner = "view_column_routine_user", "view_column_routine_owner"
	viewColumnRoles(t, []string{user, owner}, func(run func(steps ...fixture.Step)) {
		call := func(name string, value int) fixture.Step {
			return fixture.Select("SELECT "+name+"() AS v", []string{"v"}, []string{"INT4"}, [][]any{{int64(value)}})
		}
		run(
			fixture.Exec("CREATE ROLE "+user, 0),
			fixture.Exec("CREATE ROLE "+owner, 0),
			fixture.Exec("GRANT USAGE, CREATE ON SCHEMA public TO "+user+", "+owner, 0),
			fixture.Exec("CREATE TABLE b(x INT, k INT PRIMARY KEY, i INT)", 0),
			fixture.Exec("CREATE TABLE s(z INT, id INT)", 0),
			fixture.Exec("INSERT INTO b VALUES (0,1,5),(0,2,6)", 2),
			fixture.Exec("INSERT INTO s VALUES (9,1)", 1),
			fixture.Exec("CREATE VIEW w AS SELECT i AS ii, k AS kk FROM b WHERE k IN (SELECT id FROM s)", 0),
			fixture.Exec("ALTER VIEW w OWNER TO "+owner, 0),
			fixture.Exec("CREATE FUNCTION f_up() RETURNS int LANGUAGE sql BEGIN ATOMIC UPDATE w SET ii = ii + 1 RETURNING ii; END", 0),
			fixture.Exec("CREATE FUNCTION f_cte() RETURNS int LANGUAGE sql BEGIN ATOMIC WITH c AS (UPDATE w SET ii = ii + 1 RETURNING ii) SELECT ii FROM c; END", 0),
			fixture.Exec("GRANT SELECT (k, i), UPDATE (i) ON b TO "+owner, 0),
			fixture.Exec("GRANT SELECT (id) ON s TO "+owner, 0),
			fixture.Exec("GRANT UPDATE (kk), SELECT (ii) ON w TO "+user, 0),
			fixture.Exec("SET ROLE "+user, 0),
			fixture.Error("SELECT f_up()", "42501"),
			fixture.Error("SELECT f_cte()", "42501"),
			fixture.Exec("RESET ROLE", 0),
			fixture.Exec("GRANT UPDATE (ii) ON w TO "+user, 0),
			fixture.Exec("SET ROLE "+user, 0),
			call("f_up", 6),
			call("f_cte", 7),
			fixture.Exec("RESET ROLE", 0),
			fixture.Exec("REVOKE SELECT (id) ON s FROM "+owner, 0),
			fixture.Exec("SET ROLE "+user, 0),
			fixture.Error("SELECT f_up()", "42501"),
			fixture.Error("SELECT f_cte()", "42501"),
			fixture.Exec("RESET ROLE", 0),
			fixture.Exec("DROP VIEW w CASCADE", 0),
			fixture.Exec("DROP TABLE b, s", 0),
		)
	})
}

func TestReferenceViewColumnsRoutineErrors(t *testing.T) {
	viewColumnRun(t, append(viewRoutineSetup(),
		fixture.Exec("CREATE VIEW dv AS SELECT DISTINCT k FROM b", 0),
		fixture.Error("CREATE FUNCTION g() RETURNS void LANGUAGE sql BEGIN ATOMIC DELETE FROM dv; END", "55000"),
		fixture.Error("CREATE FUNCTION g() RETURNS void LANGUAGE sql BEGIN ATOMIC UPDATE o SET one = 1; END", "0A000"),
		fixture.Error("CREATE FUNCTION g() RETURNS int LANGUAGE sql BEGIN ATOMIC WITH c AS (DELETE FROM dv RETURNING k) SELECT k FROM c; END", "55000"),
	)...)
}

func TestReferenceViewColumnsRoutinePersistence(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, step := range viewRoutineSetup() {
		p.Step(t, step)
	}
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			db := b.DB
			if !b.PG {
				var dump bytes.Buffer
				if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
					t.Fatal(err)
				}
				if err := stuntgres.Restore(p.Ctx, p.Native, &dump); err != nil {
					t.Fatal(err)
				}
			}
			conn, err := db.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func(conn *sql.Conn) { _ = conn.Close() }(conn)
			for _, step := range viewRoutineCalls() {
				fixture.RunStep(t, p.Ctx, conn, b.Recorder, step)
			}
		})
	}
}
