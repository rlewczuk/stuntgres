package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

// A rule on a view computes only the view columns that the statement and the
// rule read: q fails for the row k = 1.
func TestReferenceViewColumnsRuleReads(t *testing.T) {
	for _, tc := range []struct{ name, query string }{
		{"distinct", "SELECT DISTINCT ON (k) k, i, 1/(k-1) AS q FROM b ORDER BY k, i"},
		{"limit", "SELECT k, i, 1/(k-1) AS q FROM b LIMIT 10"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log := func(rows ...[]any) fixture.Step {
				return viewColumnBag(fixture.Select("DELETE FROM lg RETURNING a, n", []string{"a", "n"}, []string{"INT4", "INT4"}, rows))
			}
			viewColumnRun(t,
				fixture.Exec("CREATE TABLE b(k INT, i INT)", 0),
				fixture.Exec("INSERT INTO b VALUES (1,5),(2,6)", 2),
				fixture.Exec("CREATE TABLE lg(a INT, n INT)", 0),
				fixture.Exec("CREATE VIEW v AS "+tc.query, 0),
				fixture.Exec("CREATE RULE upd AS ON UPDATE TO v DO INSTEAD INSERT INTO lg VALUES (old.k, new.i)", 0),
				fixture.Exec("CREATE RULE del AS ON DELETE TO v DO INSTEAD INSERT INTO lg VALUES (old.k)", 0),
				fixture.Exec("UPDATE v SET i = 9", 0),
				log([]any{int64(1), int64(9)}, []any{int64(2), int64(9)}),
				fixture.Exec("UPDATE v SET i = 9 WHERE k > 0", 0),
				log([]any{int64(1), int64(9)}, []any{int64(2), int64(9)}),
				fixture.Exec("DELETE FROM v", 0),
				log([]any{int64(1), nil}, []any{int64(2), nil}),
				fixture.Exec("DELETE FROM v WHERE k > 0", 0),
				log([]any{int64(1), nil}, []any{int64(2), nil}),
				fixture.Error("UPDATE v SET i = 9 WHERE q > 0", "22012"),
			)
		})
	}
}

// SET of one element reads the other elements of the old array.
func TestReferenceViewColumnsRulePartialAssignment(t *testing.T) {
	viewColumnRun(t,
		fixture.Exec("CREATE TABLE b(k INT, aa INT[])", 0),
		fixture.Exec("INSERT INTO b VALUES (1,'{3,4}')", 1),
		fixture.Exec("CREATE TABLE lg(a INT, b INT)", 0),
		fixture.Exec("CREATE VIEW v AS SELECT aa, k, 1/(k-1) AS q FROM b LIMIT 5", 0),
		fixture.Exec("CREATE RULE upd AS ON UPDATE TO v DO INSTEAD INSERT INTO lg VALUES (new.aa[1], new.aa[2])", 0),
		fixture.Exec("UPDATE v SET aa[1] = 8", 0),
		fixture.Exec("UPDATE v SET aa[2] = 9 WHERE k = 1", 0),
		viewColumnBag(fixture.Select("SELECT a, b FROM lg", []string{"a", "b"}, []string{"INT4", "INT4"}, [][]any{{int64(8), int64(4)}, {int64(3), int64(9)}})),
	)
}
