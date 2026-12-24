package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

// viewColumnRun runs the steps on every backend, with the DML direct and
// prepared.
func viewColumnRun(t *testing.T, steps ...fixture.Step) {
	t.Helper()
	for _, prepared := range []bool{false, true} {
		name := "direct"
		if prepared {
			name = "prepared"
		}
		t.Run(name, func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, step := range steps {
				step.Prepared = prepared
				p.Step(t, step)
			}
		})
	}
}

func viewColumnBag(step fixture.Step) fixture.Step {
	step.Bag = true
	return step
}

func TestReferenceViewColumnsConflictUpdate(t *testing.T) {
	viewColumnRun(t,
		fixture.Exec("CREATE TABLE b(k INT PRIMARY KEY, i INT)", 0),
		fixture.Exec("CREATE VIEW w AS SELECT i AS ii, k AS kk FROM b", 0),
		fixture.Exec("INSERT INTO b VALUES (1,5)", 1),
		fixture.Exec("INSERT INTO w(ii,kk) VALUES (0,1) ON CONFLICT (kk) DO UPDATE SET ii = 100", 1),
		fixture.Select("SELECT k,i FROM b", []string{"k", "i"}, []string{"INT4", "INT4"}, [][]any{{int64(1), int64(100)}}),
		fixture.Select("INSERT INTO w(ii,kk) VALUES (7,1) ON CONFLICT (kk) DO UPDATE SET ii = excluded.ii RETURNING ii, kk", []string{"ii", "kk"}, []string{"INT4", "INT4"}, [][]any{{int64(7), int64(1)}}),
		fixture.Select("INSERT INTO w(ii,kk) VALUES (7,1) ON CONFLICT (kk) DO UPDATE SET ii = w.ii + 1 RETURNING kk, ii, old.ii, new.ii", []string{"kk", "ii", "ii", "ii"}, []string{"INT4", "INT4", "INT4", "INT4"}, [][]any{{int64(1), int64(8), int64(7), int64(8)}}),
		fixture.Select("INSERT INTO w(ii,kk) VALUES (7,1) ON CONFLICT (kk) DO UPDATE SET (kk,ii) = (excluded.ii, w.kk) RETURNING *", []string{"ii", "kk"}, []string{"INT4", "INT4"}, [][]any{{int64(1), int64(7)}}),
		fixture.Exec("INSERT INTO w(ii,kk) VALUES (3,7) ON CONFLICT (kk) DO UPDATE SET ii = 0 WHERE w.ii > excluded.ii", 0),
		fixture.Exec("INSERT INTO w(ii,kk) VALUES (3,7) ON CONFLICT (kk) DO UPDATE SET ii = 9 WHERE w.ii < excluded.ii", 1),
		fixture.Exec("INSERT INTO w(ii,kk) VALUES (4,7),(5,8) ON CONFLICT (kk) DO UPDATE SET ii = excluded.ii * 10", 2),
		fixture.Exec("INSERT INTO w(ii,kk) VALUES (4,7) ON CONFLICT (kk) DO UPDATE SET ii = (SELECT max(x.k) + excluded.ii + w.kk FROM b x)", 1),
		fixture.ImplicitError("INSERT INTO w AS z(ii,kk) VALUES (4,8) ON CONFLICT ON CONSTRAINT b_pkey DO UPDATE SET ii = z.ii - excluded.ii", fixture.Diagnostic{Code: "42704", Message: "constraint \"b_pkey\" for table \"w\" does not exist"}),
		fixture.Exec("INSERT INTO w(ii,kk) VALUES (4,7) ON CONFLICT (kk) DO NOTHING", 0),
		fixture.ImplicitError("INSERT INTO w(ii,kk) VALUES (4,7) ON CONFLICT (ii) DO UPDATE SET ii = 1", fixture.Diagnostic{Code: "42P10", Message: "there is no unique or exclusion constraint matching the ON CONFLICT specification"}),
		fixture.ImplicitError("INSERT INTO w(ii,kk) VALUES (4,7) ON CONFLICT (kk) DO UPDATE SET ii = excluded.i", fixture.Diagnostic{Code: "42703", Message: "column excluded.i does not exist", Position: "71"}),
		fixture.Select("SELECT k,i FROM b ORDER BY k", []string{"k", "i"}, []string{"INT4", "INT4"}, [][]any{{int64(7), int64(19)}, {int64(8), int64(5)}}),
	)
}

func TestReferenceViewColumnsComputedAndDropped(t *testing.T) {
	viewColumnRun(t,
		fixture.Exec("CREATE TABLE b(k INT PRIMARY KEY, junk TEXT, i INT DEFAULT 42, u INT UNIQUE, hidden INT DEFAULT 7)", 0),
		fixture.Exec("ALTER TABLE b DROP COLUMN junk", 0),
		fixture.Exec("CREATE VIEW w AS SELECT u AS uu, i*2 AS dbl, i AS ii, k AS kk FROM b", 0),
		fixture.Exec("INSERT INTO b VALUES (1,5,10),(2,6,20)", 2),
		fixture.Select("INSERT INTO w(ii,kk) VALUES (9,1) ON CONFLICT (kk) DO UPDATE SET ii = excluded.dbl, uu = w.dbl RETURNING *", []string{"uu", "dbl", "ii", "kk"}, []string{"INT4", "INT4", "INT4", "INT4"}, [][]any{{int64(10), int64(36), int64(18), int64(1)}}),
		fixture.Select("INSERT INTO w(ii,kk) VALUES (9,1) ON CONFLICT (kk) DO UPDATE SET ii = w.dbl + 1 WHERE w.dbl > excluded.dbl RETURNING ii, old.dbl, new.dbl", []string{"ii", "dbl", "dbl"}, []string{"INT4", "INT4", "INT4"}, [][]any{{int64(37), int64(36), int64(74)}}),
		fixture.Select("INSERT INTO w(ii,kk,uu) VALUES (9,3,20) ON CONFLICT (uu) DO UPDATE SET ii = excluded.kk RETURNING *", []string{"uu", "dbl", "ii", "kk"}, []string{"INT4", "INT4", "INT4", "INT4"}, [][]any{{int64(20), int64(6), int64(3), int64(2)}}),
		fixture.ImplicitError("INSERT INTO w(ii,kk) VALUES (9,1) ON CONFLICT (kk) DO UPDATE SET dbl = 3", fixture.Diagnostic{Code: "0A000", Message: "cannot insert into column \"dbl\" of view \"w\"", Detail: "View columns that are not columns of their base relation are not updatable."}),
		fixture.ImplicitError("INSERT INTO w(dbl,kk) VALUES (9,1) ON CONFLICT (kk) DO NOTHING", fixture.Diagnostic{Code: "0A000", Message: "cannot insert into column \"dbl\" of view \"w\"", Detail: "View columns that are not columns of their base relation are not updatable."}),
		fixture.Select("INSERT INTO w(ii,kk) VALUES (9,1) ON CONFLICT (kk) DO UPDATE SET ii = DEFAULT RETURNING *", []string{"uu", "dbl", "ii", "kk"}, []string{"INT4", "INT4", "INT4", "INT4"}, [][]any{{int64(10), nil, nil, int64(1)}}),
		fixture.Select("UPDATE w SET ii = dbl + uu, uu = kk + 1000 WHERE kk = 2 RETURNING *", []string{"uu", "dbl", "ii", "kk"}, []string{"INT4", "INT4", "INT4", "INT4"}, [][]any{{int64(1002), int64(52), int64(26), int64(2)}}),
		fixture.Select("UPDATE w SET (uu,ii) = (ii,uu) WHERE dbl > 1 RETURNING old.uu, new.uu, new.dbl", []string{"uu", "uu", "dbl"}, []string{"INT4", "INT4", "INT4"}, [][]any{{int64(1002), int64(26), int64(2004)}}),
		fixture.Select("UPDATE w SET ii = DEFAULT WHERE kk = 2 RETURNING *", []string{"uu", "dbl", "ii", "kk"}, []string{"INT4", "INT4", "INT4", "INT4"}, [][]any{{int64(26), nil, nil, int64(2)}}),
		fixture.Select("UPDATE w SET ii = x.kk + x.uu FROM w x WHERE x.kk = w.kk AND x.kk = 2 RETURNING w.ii, x.uu", []string{"ii", "uu"}, []string{"INT4", "INT4"}, [][]any{{int64(28), int64(26)}}),
		fixture.Select("UPDATE w SET ii = x.hidden + x.k FROM b x WHERE x.k = w.kk AND w.uu = 10 RETURNING w.*", []string{"uu", "dbl", "ii", "kk"}, []string{"INT4", "INT4", "INT4", "INT4"}, [][]any{{int64(10), int64(16), int64(8), int64(1)}}),
		fixture.ImplicitError("UPDATE w SET dbl = 1", fixture.Diagnostic{Code: "0A000", Message: "cannot update column \"dbl\" of view \"w\"", Detail: "View columns that are not columns of their base relation are not updatable."}),
		fixture.Select("INSERT INTO w(uu,ii,kk) VALUES (501,3,45) RETURNING kk, dbl", []string{"kk", "dbl"}, []string{"INT4", "INT4"}, [][]any{{int64(45), int64(6)}}),
		fixture.Select("DELETE FROM w USING w x WHERE x.kk = w.kk AND w.dbl = 6 RETURNING w.kk, x.uu", []string{"kk", "uu"}, []string{"INT4", "INT4"}, [][]any{{int64(45), int64(501)}}),
		fixture.Select("SELECT k,i,u,hidden FROM b ORDER BY k", []string{"k", "i", "u", "hidden"}, []string{"INT4", "INT4", "INT4", "INT4"}, [][]any{{int64(1), int64(8), int64(10), int64(7)}, {int64(2), int64(28), int64(26), int64(7)}}),
	)
}

func TestReferenceViewColumnsNestedView(t *testing.T) {
	viewColumnRun(t,
		fixture.Exec("CREATE TABLE b(junk INT, k INT PRIMARY KEY, i INT, u INT)", 0),
		fixture.Exec("ALTER TABLE b DROP COLUMN junk", 0),
		fixture.Exec("CREATE VIEW w AS SELECT u AS uu, i*2 AS dbl, i AS ii, k AS kk FROM b", 0),
		fixture.Exec("CREATE VIEW n AS SELECT kk AS k3, dbl+1 AS d3, ii AS i3, uu AS u3 FROM w WHERE ii > 0", 0),
		fixture.Exec("INSERT INTO b VALUES (1,5,10),(2,-6,20)", 2),
		fixture.Select("INSERT INTO n(k3,i3) VALUES (1,50) ON CONFLICT (k3) DO UPDATE SET i3 = excluded.i3 + excluded.d3 RETURNING *", []string{"k3", "d3", "i3", "u3"}, []string{"INT4", "INT4", "INT4", "INT4"}, [][]any{{int64(1), int64(303), int64(151), int64(10)}}),
		fixture.Select("INSERT INTO n(k3,i3) VALUES (1,50) ON CONFLICT (k3) DO UPDATE SET i3 = n.i3 + n.d3, u3 = excluded.k3 RETURNING *", []string{"k3", "d3", "i3", "u3"}, []string{"INT4", "INT4", "INT4", "INT4"}, [][]any{{int64(1), int64(909), int64(454), int64(1)}}),
		viewColumnBag(fixture.Select("INSERT INTO n(k3,i3) VALUES (1,50),(3,51) ON CONFLICT (k3) DO UPDATE SET (u3,i3) = (excluded.i3, n.u3) WHERE n.k3 = excluded.k3 RETURNING *", []string{"k3", "d3", "i3", "u3"}, []string{"INT4", "INT4", "INT4", "INT4"}, [][]any{{int64(1), int64(3), int64(1), int64(50)}, {int64(3), int64(103), int64(51), nil}})),
		// The view does not show row 2, but the row is still the one in conflict.
		fixture.Select("INSERT INTO n(k3,i3) VALUES (2,50) ON CONFLICT (k3) DO UPDATE SET u3 = n.i3 RETURNING *", []string{"k3", "d3", "i3", "u3"}, []string{"INT4", "INT4", "INT4", "INT4"}, [][]any{{int64(2), int64(-11), int64(-6), int64(-6)}}),
		fixture.ImplicitError("INSERT INTO n(k3,i3) VALUES (1,50) ON CONFLICT (k3) DO UPDATE SET d3 = 3", fixture.Diagnostic{Code: "0A000", Message: "cannot insert into column \"d3\" of view \"n\"", Detail: "View columns that are not columns of their base relation are not updatable."}),
		fixture.Select("UPDATE n SET i3 = u3, u3 = d3 WHERE d3 > 100 RETURNING *", []string{"k3", "d3", "i3", "u3"}, []string{"INT4", "INT4", "INT4", "INT4"}, [][]any{{int64(3), nil, nil, int64(103)}}),
		fixture.Select("UPDATE n SET i3 = s.g FROM generate_series(1,1) s(g) WHERE k3 = s.g RETURNING *", []string{"k3", "d3", "i3", "u3", "g"}, []string{"INT4", "INT4", "INT4", "INT4", "INT4"}, [][]any{{int64(1), int64(3), int64(1), int64(50), int64(1)}}),
		fixture.Select("DELETE FROM n WHERE d3 = 3 RETURNING *", []string{"k3", "d3", "i3", "u3"}, []string{"INT4", "INT4", "INT4", "INT4"}, [][]any{{int64(1), int64(3), int64(1), int64(50)}}),
		fixture.Select("SELECT k,i,u FROM b ORDER BY k", []string{"k", "i", "u"}, []string{"INT4", "INT4", "INT4"}, [][]any{{int64(2), int64(-6), int64(-6)}, {int64(3), nil, int64(103)}}),
	)
}

func TestReferenceViewColumnsCheckOption(t *testing.T) {
	viewColumnRun(t,
		fixture.Exec("CREATE TABLE b(k INT PRIMARY KEY, i INT, u INT)", 0),
		fixture.Exec("CREATE VIEW c AS SELECT u AS uu, k AS kk, i AS ii FROM b WHERE i < 100", 0),
		fixture.Exec("CREATE VIEW l AS SELECT ii AS i2, kk AS k2, uu AS u2 FROM c WHERE uu < 50 WITH LOCAL CHECK OPTION", 0),
		fixture.Exec("CREATE VIEW a AS SELECT k2 AS k3, u2 AS u3, i2 AS i3 FROM l WHERE i2 > -10 WITH CASCADED CHECK OPTION", 0),
		fixture.Exec("INSERT INTO b VALUES (1,1,1)", 1),
		fixture.Select("INSERT INTO l(i2,k2) VALUES (0,1) ON CONFLICT (k2) DO UPDATE SET i2 = 1000 RETURNING *", []string{"i2", "k2", "u2"}, []string{"INT4", "INT4", "INT4"}, [][]any{{int64(1000), int64(1), int64(1)}}),
		fixture.ImplicitError("INSERT INTO l(i2,k2) VALUES (0,1) ON CONFLICT (k2) DO UPDATE SET u2 = 50", fixture.Diagnostic{Code: "44000", Message: "new row violates check option for view \"l\"", Detail: "Failing row contains (1, 1000, 50)."}),
		fixture.Exec("INSERT INTO b VALUES (1,1,1) ON CONFLICT (k) DO UPDATE SET i = 1", 1),
		fixture.ImplicitError("INSERT INTO a(i3,k3) VALUES (9,1) ON CONFLICT (k3) DO UPDATE SET i3 = 1000", fixture.Diagnostic{Code: "44000", Message: "new row violates check option for view \"c\"", Detail: "Failing row contains (1, 1000, 1)."}),
		fixture.ImplicitError("INSERT INTO a(i3,k3) VALUES (9,1) ON CONFLICT (k3) DO UPDATE SET i3 = -excluded.i3 - 2", fixture.Diagnostic{Code: "44000", Message: "new row violates check option for view \"a\"", Detail: "Failing row contains (1, -11, 1)."}),
		fixture.ImplicitError("INSERT INTO a(i3,k3) VALUES (9,1) ON CONFLICT (k3) DO UPDATE SET u3 = excluded.i3 + 41", fixture.Diagnostic{Code: "44000", Message: "new row violates check option for view \"l\"", Detail: "Failing row contains (1, 1, 50)."}),
		fixture.ImplicitError("INSERT INTO a(i3,k3) VALUES (1000,2) ON CONFLICT (k3) DO UPDATE SET u3 = 3", fixture.Diagnostic{Code: "44000", Message: "new row violates check option for view \"c\"", Detail: "Failing row contains (2, 1000, null)."}),
		fixture.Select("INSERT INTO a(i3,k3) VALUES (9,1) ON CONFLICT (k3) DO UPDATE SET (u3,i3) = (excluded.i3, a.u3 + 30) RETURNING *", []string{"k3", "u3", "i3"}, []string{"INT4", "INT4", "INT4"}, [][]any{{int64(1), int64(9), int64(31)}}),
		fixture.ImplicitError("UPDATE a SET u3 = i3 + 19", fixture.Diagnostic{Code: "44000", Message: "new row violates check option for view \"l\"", Detail: "Failing row contains (1, 31, 50)."}),
		fixture.Select("UPDATE a SET (i3,u3) = (u3,i3) RETURNING *", []string{"k3", "u3", "i3"}, []string{"INT4", "INT4", "INT4"}, [][]any{{int64(1), int64(31), int64(9)}}),
		fixture.Select("SELECT k,i,u FROM b", []string{"k", "i", "u"}, []string{"INT4", "INT4", "INT4"}, [][]any{{int64(1), int64(9), int64(31)}}),
	)
}

func TestReferenceViewColumnsGeneratedAndInference(t *testing.T) {
	viewColumnRun(t,
		fixture.Exec("CREATE TABLE b(k INT PRIMARY KEY, i INT, v INT GENERATED ALWAYS AS (i*10) VIRTUAL, s INT GENERATED ALWAYS AS (i+k) STORED, a TEXT, live BOOL DEFAULT true)", 0),
		fixture.Exec("CREATE UNIQUE INDEX b_a ON b(lower(a)) WHERE live", 0),
		fixture.Exec("CREATE VIEW w AS SELECT live AS l, lower(a) AS la, a AS aa, s AS ss, v AS vv, i AS ii, k AS kk FROM b", 0),
		fixture.Exec("INSERT INTO w(kk,ii,aa) VALUES (1,5,'X')", 1),
		fixture.Select("INSERT INTO w(ii,kk) VALUES (3,1) ON CONFLICT (kk) DO UPDATE SET ii = excluded.vv + w.vv + excluded.ss RETURNING *", []string{"l", "la", "aa", "ss", "vv", "ii", "kk"}, []string{"BOOL", "TEXT", "TEXT", "INT4", "INT4", "INT4", "INT4"}, [][]any{{true, "x", "X", int64(85), int64(840), int64(84), int64(1)}}),
		fixture.ImplicitError("INSERT INTO w(ii,kk) VALUES (3,1) ON CONFLICT (kk) DO UPDATE SET vv = 1", fixture.Diagnostic{Code: "428C9", Message: "column \"v\" can only be updated to DEFAULT", Detail: "Column \"v\" is a generated column."}),
		fixture.ImplicitError("INSERT INTO w(ii,kk) VALUES (3,1) ON CONFLICT (kk) DO UPDATE SET ss = 1", fixture.Diagnostic{Code: "428C9", Message: "column \"s\" can only be updated to DEFAULT", Detail: "Column \"s\" is a generated column."}),
		fixture.Select("INSERT INTO w(kk,ii,aa) VALUES (2,6,'x') ON CONFLICT (lower(aa)) WHERE l DO UPDATE SET ii = excluded.ii, aa = w.aa || excluded.aa RETURNING *", []string{"l", "la", "aa", "ss", "vv", "ii", "kk"}, []string{"BOOL", "TEXT", "TEXT", "INT4", "INT4", "INT4", "INT4"}, [][]any{{true, "xx", "Xx", int64(7), int64(60), int64(6), int64(1)}}),
		fixture.Select("INSERT INTO w(kk,ii,aa) VALUES (2,8,'xX') ON CONFLICT (la) WHERE l DO UPDATE SET ii = excluded.ii RETURNING *", []string{"l", "la", "aa", "ss", "vv", "ii", "kk"}, []string{"BOOL", "TEXT", "TEXT", "INT4", "INT4", "INT4", "INT4"}, [][]any{{true, "xx", "Xx", int64(9), int64(80), int64(8), int64(1)}}),
		fixture.ImplicitError("INSERT INTO w(kk,ii,aa) VALUES (2,8,'xX') ON CONFLICT (lower(aa)) DO UPDATE SET ii = 0", fixture.Diagnostic{Code: "42P10", Message: "there is no unique or exclusion constraint matching the ON CONFLICT specification"}),
		fixture.Select("UPDATE w SET ii = x.vv + x.kk FROM w x WHERE x.kk = w.kk RETURNING w.ii, w.vv, x.vv", []string{"ii", "vv", "vv"}, []string{"INT4", "INT4", "INT4"}, [][]any{{int64(81), int64(810), int64(80)}}),
		fixture.ImplicitError("UPDATE w SET ss = 1", fixture.Diagnostic{Code: "428C9", Message: "column \"s\" can only be updated to DEFAULT", Detail: "Column \"s\" is a generated column."}),
		fixture.Select("SELECT k,i,v,s,a FROM b", []string{"k", "i", "v", "s", "a"}, []string{"INT4", "INT4", "INT4", "INT4", "TEXT"}, [][]any{{int64(1), int64(81), int64(810), int64(82), "Xx"}}),
	)
}

func TestReferenceViewColumnsRuleOnInnerView(t *testing.T) {
	viewColumnRun(t,
		fixture.Exec("CREATE TABLE b(k INT PRIMARY KEY, i INT, u INT)", 0),
		fixture.Exec("CREATE TABLE lg(a INT, b INT)", 0),
		fixture.Exec("CREATE VIEW rv AS SELECT i AS ii, u AS uu, k AS kk FROM b", 0),
		fixture.Exec("CREATE VIEW n AS SELECT kk AS k3, uu AS u3, ii AS i3 FROM rv", 0),
		fixture.Exec("CREATE RULE upd AS ON UPDATE TO rv DO ALSO INSERT INTO lg VALUES (old.ii, new.ii)", 0),
		fixture.Exec("CREATE RULE del AS ON DELETE TO rv DO ALSO INSERT INTO lg VALUES (old.kk, old.uu)", 0),
		fixture.Exec("INSERT INTO b VALUES (1,5,10),(2,6,20)", 2),
		fixture.Exec("UPDATE n SET i3 = 7 WHERE k3 = 1", 1),
		fixture.Exec("UPDATE n SET i3 = u3 WHERE u3 = 20", 1),
		fixture.Exec("DELETE FROM n WHERE u3 = 10", 1),
		fixture.Select("SELECT a,b FROM lg ORDER BY a,b", []string{"a", "b"}, []string{"INT4", "INT4"}, [][]any{{int64(1), int64(10)}, {int64(5), int64(7)}, {int64(6), int64(20)}}),
		fixture.Select("SELECT k,i,u FROM b", []string{"k", "i", "u"}, []string{"INT4", "INT4", "INT4"}, [][]any{{int64(2), int64(20), int64(20)}}),
	)
}

func TestReferenceViewColumnsMergeSource(t *testing.T) {
	viewColumnRun(t,
		fixture.Exec("CREATE TABLE b(k INT PRIMARY KEY, junk INT, i INT, u INT)", 0),
		fixture.Exec("ALTER TABLE b DROP COLUMN junk", 0),
		fixture.Exec("CREATE VIEW w AS SELECT u AS uu, i*2 AS dbl, i AS ii, k AS kk FROM b", 0),
		fixture.Exec("CREATE TABLE d(k INT PRIMARY KEY, n INT)", 0),
		fixture.Exec("INSERT INTO b VALUES (1,5,10),(2,6,20)", 2),
		fixture.Exec("INSERT INTO d VALUES (1,0)", 1),
		viewColumnBag(fixture.Select("MERGE INTO d USING w ON d.k = w.kk WHEN MATCHED THEN UPDATE SET n = w.dbl + w.uu WHEN NOT MATCHED THEN INSERT VALUES (w.kk, w.ii) RETURNING d.k, d.n, w.uu", []string{"k", "n", "uu"}, []string{"INT4", "INT4", "INT4"}, [][]any{{int64(1), int64(20), int64(10)}, {int64(2), int64(6), int64(20)}})),
		fixture.Select("SELECT k,n FROM d ORDER BY k", []string{"k", "n"}, []string{"INT4", "INT4"}, [][]any{{int64(1), int64(20)}, {int64(2), int64(6)}}),
		fixture.Select("MERGE INTO b USING w ON b.k = w.kk AND w.dbl = 10 WHEN MATCHED THEN UPDATE SET i = w.uu, u = w.ii RETURNING b.k, b.i, b.u", []string{"k", "i", "u"}, []string{"INT4", "INT4", "INT4"}, [][]any{{int64(1), int64(10), int64(5)}}),
		fixture.Select("SELECT k,i,u FROM b ORDER BY k", []string{"k", "i", "u"}, []string{"INT4", "INT4", "INT4"}, [][]any{{int64(1), int64(10), int64(5)}, {int64(2), int64(6), int64(20)}}),
	)
}
