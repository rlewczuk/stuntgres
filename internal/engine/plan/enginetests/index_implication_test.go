package enginetests

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/plan"
)

func TestIndexImplication(t *testing.T) {
	e := engine.New()
	s := enginetest.StartSession(t, e, nil)
	for _, q := range []string{
		"CREATE TYPE pair AS (a int, b int)",
		`CREATE TABLE im(n int, b bigint, m numeric, r float8, x text, v varchar(9), c char(3), d bool, f bool, at timestamp, z timestamptz, w text COLLATE "C", p pair)`,
		`INSERT INTO im SELECT n, n, n + 0.5, n, x, x, left(x, 3), n % 2 = 0, n > 3, timestamp '2026-01-01' + n * interval '1 day', now(), x, NULL
			FROM (SELECT generate_series(-1, 9) UNION ALL SELECT NULL) AS i(n), (VALUES ('a'), ('b'), ('parent'), (NULL)) AS j(x)`,
		"INSERT INTO im(r, m) VALUES('NaN', 'NaN'), ('Infinity', 'Infinity')",
		"INSERT INTO im(p) VALUES(row(1, 2)), (row(1, NULL)), (row(NULL, NULL))",
		"CREATE SCHEMA own", "CREATE FUNCTION own.gt(int, int) RETURNS bool LANGUAGE sql IMMUTABLE AS 'SELECT $1 < $2'",
		"CREATE OPERATOR own.> (leftarg = int, rightarg = int, function = own.gt)", "CREATE OPERATOR own.<> (leftarg = int, rightarg = int, function = own.gt)",
	} {
		enginetest.SessionSQL(t, s, q)
	}
	list := "0"
	for i := range 100 {
		list += fmt.Sprint(", ", i)
	}
	for _, tc := range []struct {
		filter, predicate string
		implied           bool
	}{
		// The same expression.
		{"n > 5", "n > 5", true},
		{"n = 1 AND b > 5", "b > 5", true},
		{"b > 5 AND x = 'a' AND n > 5", "n > 5 AND b > 5", true},
		{"n > 5", "n > 5 AND b > 5", false},
		{"n <> 5", "n <> 5", true},
		{"lower(v) = 'a'", "lower(v) = 'a'", true},
		{"n = 1 OR b = 2", "n = 1 OR b = 2", true},
		{"n = 1", "n = 1 OR b = 2", false},
		{"n > 5 OR b > 5", "n > 5", false},
		{"n IS NULL", "n IS NULL", true},
		{"n IS NULL", "n > 7", false},
		{"n > 5", "b > 5", false},
		{"n OPERATOR(own.>) 5", "n > 5", false},
		{"n > 5", "n OPERATOR(own.>) 5", false},
		{"v = 'parent'", "v = 'parent'", true},
		{"m > 5", "m > 5", true},

		// NOT NULL.
		{"n = 5", "n IS NOT NULL", true},
		{"n <> 5", "n IS NOT NULL", true},
		{"$1 < n", "n IS NOT NULL", true},
		{"n = $1", "n IS NOT NULL", true},
		{"n = b", "n IS NOT NULL AND b IS NOT NULL", true},
		{"NOT n > 5", "n IS NOT NULL", true},
		{"v > 'a'", "v IS NOT NULL", true},
		{"n IN (1, 2)", "n IS NOT NULL", true},
		{"n = ANY ($1)", "n IS NOT NULL", true},
		{"n = ALL ($1)", "n IS NOT NULL", false},
		{"n <> ALL ('{}')", "n IS NOT NULL", false},
		{"NOT n = ANY ('{}')", "n IS NOT NULL", false},
		{"d", "d IS NOT NULL", true},
		{"NOT d", "d IS NOT NULL", true},
		{"d = false", "d IS NOT NULL", true},
		{"n IS NOT DISTINCT FROM $1", "n IS NOT NULL", false},
		{"n = 5 OR b = 5", "n IS NOT NULL", false},
		{"lower(x) = 'a'", "x IS NOT NULL", false},
		{"d IS NOT TRUE", "d IS NOT NULL", false},
		{"(n, b) > (1, 2)", "b IS NOT NULL", false},
		{"n > 5", "n IS NULL", false},
		// A row value with a NULL field equals another, but is not NOT NULL.
		{"p = row(1, NULL)::pair", "p IS NOT NULL", false},
		{"p IN (row(1, NULL)::pair)", "p IS NOT NULL", false},
		{"p IS NOT NULL", "p IS NOT NULL", true},

		// Bounds.
		{"n > 5", "n > 3", true},
		{"n > 5", "n > 7", false},
		{"n > 5", "n >= 5", true},
		{"n >= 5", "n > 5", false},
		{"n >= 7", "n > 7", false},
		{"n >= 5", "n >= 5", true},
		{"n >= 5", "n > 4", true},
		{"n < 5", "n < 7", true},
		{"n < 5", "n <= 5", true},
		{"n <= 5", "n < 5", false},
		{"n <= 5", "n <= 4", false},
		{"n <= 5", "n < 6", true},
		{"n > 5", "n < 7", false},
		{"n < 5", "n > 3", false},
		{"n < 5", "n = 4", false},
		{"5 < n", "n > 3", true},
		{"n > 5", "3 < n", true},
		{"5 >= n", "7 > n", true},
		{"n BETWEEN 4 AND 6", "n > 3 AND n < 7", true},
		{"n = 8", "n > 7", true},
		{"n = 7", "n > 7", false},
		{"n = 7", "n >= 7", true},
		{"n = 1", "n < 2", true},
		{"n = 2", "n <= 2", true},
		{"n = 3", "n <= 2", false},
		{"n > $1", "n > 3", false},
		{"n > 5 + $1", "n > 3", false},
		{"n > NULL", "n > 3", false},
		{"n + 1 > 5", "n + 1 > 3", true},
		{"n + 1 > 5", "n > 3", false},
		{"n > -1", "n > -3", true},
		{"n > -3", "n > -1", false},

		// Unequal.
		{"n > 5", "n <> 5", true},
		{"n > 5", "n <> 6", false},
		{"n > 5", "n <> 4", true},
		{"n >= 5", "n <> 5", false},
		{"n >= 5", "n <> 4", true},
		{"n < 5", "n <> 5", true},
		{"n < 5", "n <> 4", false},
		{"n <= 5", "n <> 5", false},
		{"n <= 5", "n <> 6", true},
		{"5 < n", "5 <> n", true},
		{"n = 5", "n <> 3", true},
		{"n = 3", "n <> 3", false},
		{"n IN (4, 5)", "n <> 3", true},
		{"n IN (3, 5)", "n <> 3", false},
		{"n IN (4, NULL)", "n <> 3", true},
		{"n <> 3", "3 <> n", true},
		{"n <> 3", "n <> 4", false},
		{"n <> 3", "n > 3", false},
		{"n <> 3", "n = 4", false},
		{"n > 5", "n <> NULL", false},
		{"n > $1", "n <> 3", false},
		{"n IS NULL", "n <> 3", false},
		{"NOT n = 3", "n <> 3", false},
		{"n > 5", "n OPERATOR(own.<>) 3", false},
		{"n OPERATOR(own.<>) 3", "n <> 3", false},
		{"b = 5", "b <> 3::smallint", true},
		{"b = 5::smallint", "b <> 5", false},
		{"x = 'a'", "x <> ''", true},
		{"x > ''", "x <> ''", true},
		{"v = 'parent'", "v <> ''", true},
		{"v = 'parent'", "v <> 'parent'", false},
		{`x = 'a'`, `x <> '' COLLATE "C"`, false},
		{"c = 'b'", "c <> 'b '", false},
		{"c = 'b'", "c <> 'a'", true},
		{"r > 5", "r <> 'NaN'", false},
		{"r < 'NaN'", "r <> 'NaN'", true},
		{"m = 5", "m <> 5.0", false},
		{"d = true", "d <> false", false},

		// Types and collations.
		{"b = 0", "b = 0", true},
		{"b = 0::bigint", "b = 0", true},
		{"b = 0::smallint", "b < 1::bigint", true},
		{"b > 3000000000", "b > 5", true},
		{"b > 5", "b > 3000000000", false},
		{"n::text = '1'", "n = 1", false},
		{"n::bigint = 1", "n = 1", false},
		{"n > 5.5", "n > 5", false},
		{"m > 5", "m > 3", true},
		{"m > 5", "m > 5.0", true},
		{"m > 5", "m > 5.01", false},
		{"r > 5", "r > 3", true},
		{"r = 'NaN'", "r > 5", true},
		{"r > 5", "r < 'NaN'", false},
		{"x = 'b'", "x > 'a'", true},
		{"v = 'b'", "v > 'a'", true},
		{"v = 'ab'::varchar(1)", "v = 'a'", true},
		{"v = 'ab'::varchar(1)", "v = 'ab'", false},
		{`x > 'b' COLLATE "C"`, "x > 'a'", false},
		{`x > 'b'`, `x > 'a' COLLATE "C"`, false},
		{`w > 'b'`, "w > 'a'", true},
		{`w > 'b' COLLATE "POSIX"`, "w > 'a'", false},
		{"c = 'b'", "c > 'a'", true},
		{"c::text = 'b'", "c > 'a'", false},
		{"at > '2026-01-05'", "at > '2026-01-03'", true},
		{"at > '2026-01-03'", "at > '2026-01-05'", false},
		{"at > '2026-01-05'::date", "at > '2026-01-03'", false},

		// Lists.
		{"n = 1", "n IN (1, 2)", true},
		{"n = 3", "n IN (1, 2)", false},
		{"n IN (1, 2)", "n IN (3, 2, 1)", true},
		{"n IN (1, 4)", "n IN (3, 2, 1)", false},
		{"n IN (1, NULL)", "n = 1", true},
		{"n IN (1, 2)", "n = 1", false},
		{"n IN (5, 6)", "n > 4", true},
		{"n IN (4, 6)", "n > 4", false},
		{"n > 4", "n IN (5, 6)", false},
		{"n = ANY ('{5,6}'::int[])", "n > 4", true},
		{"n = ANY (ARRAY[5, 6])", "n > 4", true},
		{"n = ANY (ARRAY[5, $1])", "n > 4", false},
		{"n IN (5, $1)", "n > 4", false},
		{"n = ANY ($1)", "n = 1", false},
		{"n <> ALL ('{1,2}')", "n = 1", false},
		{"n < ANY ('{1,2}')", "n < 5", false},
		{"x IN ('a', 'b')", "x IN ('a', 'b', 'c')", true},
		{"v IN ('a', 'b')", "v IN ('a', 'b', 'c')", true},
		{"m IN (5, 6)", "m > 4", true},
		{"b IN (0, 1)", "b >= 0", true},
		{"n IN (" + list + ")", "n >= 0", false}, // Too long.

		// Booleans.
		{"d", "d", true},
		{"d", "d = true", true},
		{"d = true", "d", true},
		{"true = d", "d", true},
		{"d = $1", "d", false},
		{"NOT d", "d = false", true},
		{"d = false", "NOT d", true},
		{"NOT d = true", "NOT d", true},
		{"d <> true", "NOT d", false},
		{"d", "NOT d", false},
		{"NOT d", "d", false},
		{"d", "f", false},
		{"d AND f", "f", true},
		{"d = f", "d", false},
		{"NOT (d AND f)", "NOT d", false},
		{"(n > 5) = true", "n > 3", true},
		{"(n > 5) = false", "n > 3", false},
		{"NOT n > 5", "n > 3", false},
		{"n > 5", "NOT n > 7", false},
		{"d IS NOT TRUE", "NOT d", false},
	} {
		t.Run(tc.filter+" implies "+tc.predicate, func(t *testing.T) {
			enginetest.SessionSQL(t, s, "CREATE INDEX im_partial ON im(n) WHERE "+tc.predicate)
			defer enginetest.SessionSQL(t, s, "DROP INDEX im_partial")
			op, _, err := s.AcquireCommand(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			q, source, release := enginetest.HashCaptureQuery(t, e, op, "SELECT 1 FROM im WHERE "+tc.filter)
			view := source.View.Catalog()
			relation, _ := view.Relation(source.Ref.Address)
			matcher := plan.IndexMatcher{Catalog: view, Relation: relation, Ref: source.Ref, Scope: 1, Frame: q.Root.(*plan.ProjectNode).Frame, Same: analyze.SameIndexExpression}
			conjuncts, _ := plan.Conjuncts(nil, exec.HashQueryFilter(q.Root).Predicate)
			var predicate *catalog.IndexPredicate
			for _, index := range view.Indexes() {
				if index.Name() == "im_partial" {
					predicate = index.SQLIndex.Predicate
				}
			}
			implied := matcher.Implies(conjuncts, predicate)
			release()
			op.Done()
			if implied != tc.implied {
				t.Fatal("implied:", implied)
			}
			if implied && !strings.Contains(tc.filter, "$") {
				if n := enginetest.SessionSQL(t, s, "SELECT 1 FROM im WHERE ("+tc.filter+") AND ("+tc.predicate+") IS NOT TRUE").Count; n != 0 {
					t.Fatal("rows that satisfy only the filter:", n)
				}
			}
		})
	}
}
