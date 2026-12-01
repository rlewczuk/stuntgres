package reference_test

import (
	"bytes"
	"database/sql"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

// Table t holds one row whose computed output fails, so each case shows whether
// PostgreSQL evaluates that output for a row the enclosing query rejects.
type projectionCase struct {
	query string
	rows  [][]any // Nil means division by zero.
	args  []any
}

func projectionRow(values ...any) []any {
	row := make([]any, len(values))
	for i, v := range values {
		if n, ok := v.(int); ok {
			row[i] = int64(n)
		}
	}
	return row
}

var (
	projectionOne  = [][]any{projectionRow(1)}
	projection100  = [][]any{projectionRow(100)}
	projectionNone = [][]any{}
)

func projectionScenario(t *testing.T, setup []string, body func(*testing.T, *fixture.Pair, fixture.Backend, *sql.Conn, func(...string))) {
	t.Helper()
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { c.Close() })
			exec := func(queries ...string) {
				t.Helper()
				for _, q := range queries {
					if _, err := c.ExecContext(p.Ctx, q); err != nil {
						t.Fatal(q, err)
					}
				}
			}
			exec("CREATE TABLE t(a smallint,k int,s text)", "INSERT INTO t VALUES (7,1,'x'),(-32768,0,'y')",
				"CREATE TABLE u(k int,n int)", "INSERT INTO u VALUES (0,10),(1,11),(2,12)")
			exec(setup...)
			body(t, p, b, c, exec)
		})
	}
}

func projectionCases(t *testing.T, setup []string, columns []string, cases []projectionCase) {
	t.Helper()
	types := make([]string, len(columns))
	for i := range types {
		types[i] = "INT4"
	}
	projectionScenario(t, setup, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, _ func(...string)) {
		for _, tc := range cases {
			t.Run(tc.query, func(t *testing.T) {
				s := fixture.ImplicitError(tc.query, fixture.Diagnostic{Code: "22012", Message: "division by zero"}, tc.args...)
				if tc.rows != nil {
					s = fixture.Select(tc.query, columns, types, tc.rows, tc.args...)
					s.Bag = true
				}
				fixture.RunStep(t, p.Ctx, c, b.Recorder, s)
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Prepared(s))
			})
		}
	})
}

// A simple view or FROM subquery is flattened: outputs are evaluated where read.
func TestReferenceProjectionDemandFlattened(t *testing.T) {
	projectionCases(t, []string{
		"CREATE VIEW w AS SELECT k,100/k AS d FROM t",
		"CREATE VIEW ww AS SELECT k,d,d+1 AS e FROM w",
		"CREATE VIEW wf AS SELECT k,100/k AS d FROM t WHERE k<5",
		"CREATE VIEW wsub AS SELECT k,(SELECT 100/t.k) AS d FROM t",
		"CREATE VIEW wvals AS SELECT x.k,100/x.k AS d FROM (VALUES (1),(0)) x(k)",
		"CREATE VIEW wfn AS SELECT g AS k,100/g AS d FROM generate_series(0,1) g",
		"CREATE VIEW wjoin AS SELECT t.k,100/t.k AS d,u.n FROM t JOIN u ON t.k=u.k",
		"CREATE VIEW wcase AS SELECT k,coalesce(100/k,0) AS d FROM t",
	}, []string{"d"}, []projectionCase{
		{query: "SELECT d FROM w WHERE k>0", rows: projection100},
		{query: "SELECT d FROM w WHERE k>$1::int", args: []any{int64(0)}, rows: projection100},
		{query: "SELECT d FROM w WHERE k>$1::int", args: []any{int64(-1)}},
		{query: "SELECT d FROM w", rows: nil},
		{query: "SELECT d FROM w WHERE d>0"},
		{query: "SELECT d FROM w WHERE k=0 OR d>0"},
		{query: "SELECT d FROM w WHERE k>0 AND d>0", rows: projection100},
		{query: "SELECT d FROM w WHERE d>0 AND k>0", rows: projection100},
		{query: "SELECT d FROM w WHERE d>0 AND k>0 FOR UPDATE", rows: projection100},
		{query: "SELECT d FROM w WHERE k>0 FOR UPDATE", rows: projection100},
		{query: "SELECT d FROM w WHERE k>0 AND EXISTS (SELECT 1 FROM u WHERE u.k<w.d)", rows: projection100},
		{query: "SELECT d FROM w WHERE EXISTS (SELECT 1 FROM u WHERE u.k<w.d) AND k>0", rows: projection100},
		{query: "SELECT d FROM w WHERE k>(SELECT 0)", rows: projection100},
		{query: "SELECT d FROM w WHERE random()<2 AND k>0", rows: projection100},
		{query: "SELECT d FROM (SELECT k,100/k d FROM t) s WHERE k>0", rows: projection100},
		{query: "SELECT d FROM (SELECT * FROM (SELECT k,100/k d FROM t) x) s WHERE k>0", rows: projection100},
		{query: "SELECT d FROM (SELECT k,$2::int/k AS d FROM t) s WHERE k>$1::int", args: []any{int64(0), int64(100)}, rows: projection100},
		{query: "SELECT k AS d FROM (SELECT k,100/k q FROM t) s WHERE k=0", rows: [][]any{projectionRow(0)}},
		{query: "SELECT d FROM ww WHERE k>0", rows: projection100},
		{query: "SELECT e-1 AS d FROM ww WHERE k>0", rows: projection100},
		{query: "SELECT k AS d FROM ww WHERE k=0", rows: [][]any{projectionRow(0)}},
		{query: "SELECT d FROM wf WHERE k>0", rows: projection100},
		{query: "SELECT d FROM wsub WHERE k>0", rows: projection100},
		{query: "SELECT d FROM wvals WHERE k>0", rows: projection100},
		{query: "SELECT d FROM wfn WHERE k>0", rows: projection100},
		{query: "SELECT d FROM wcase WHERE k>0", rows: projection100},
		{query: "SELECT d FROM wjoin WHERE k>0", rows: projection100},
		{query: "SELECT d FROM wjoin WHERE n>10", rows: projection100},
		{query: "WITH s AS (SELECT k,100/k d FROM t) SELECT d FROM s WHERE k>0", rows: projection100},
		// Readers above the filter.
		{query: "SELECT CASE WHEN k>0 THEN d END AS d FROM w ORDER BY k", rows: [][]any{projectionRow(nil), projectionRow(100)}},
		{query: "SELECT d FROM w WHERE k>0 ORDER BY k LIMIT 1", rows: projection100},
		{query: "SELECT d FROM w ORDER BY k DESC LIMIT 1"},
		{query: "SELECT d FROM w ORDER BY d"},
		{query: "SELECT d FROM w WHERE k>0 ORDER BY d DESC FETCH FIRST 1 ROW WITH TIES", rows: projection100},
		{query: "SELECT d FROM w LIMIT 1", rows: projection100},
		{query: "SELECT DISTINCT d FROM w WHERE k>0", rows: projection100},
		{query: "SELECT DISTINCT ON (d) d FROM w WHERE k>0", rows: projection100},
		{query: "SELECT d FROM w WHERE k>0 GROUP BY d", rows: projection100},
		{query: "SELECT max(d) AS d FROM w WHERE k>0", rows: projection100},
		{query: "SELECT max(d) AS d FROM w"},
		{query: "SELECT max(d) FILTER (WHERE k>0) AS d FROM w", rows: projection100},
		{query: "SELECT first_value(d) OVER (ORDER BY d) AS d FROM w WHERE k>0", rows: projection100},
		{query: "SELECT generate_series(100,d) AS d FROM w WHERE k>0", rows: projection100},
		{query: "SELECT d FROM w WHERE k>0 UNION SELECT d FROM w WHERE k>0", rows: projection100},
		{query: "SELECT (w).d FROM w WHERE k>0", rows: projection100},
		{query: "SELECT (w).k AS d FROM w WHERE k=0", rows: [][]any{projectionRow(0)}},
		{query: "WITH RECURSIVE r(d) AS (SELECT d FROM w WHERE k>0 UNION ALL SELECT r.d+w.d FROM r,w WHERE w.k>0 AND r.d<200) SELECT d FROM r",
			rows: [][]any{projectionRow(100), projectionRow(200)}},
	})
}

func TestReferenceProjectionDemandJoins(t *testing.T) {
	padded := [][]any{projectionRow(0, nil), projectionRow(1, 100), projectionRow(2, nil)}
	projectionCases(t, []string{
		"CREATE VIEW w AS SELECT k,100/k AS d FROM t",
		"CREATE VIEW wcase AS SELECT k,coalesce(100/k,0) AS d FROM t",
		"CREATE VIEW wleft AS SELECT u.k,100/t.k AS d FROM u LEFT JOIN t ON t.k=u.k",
	}, []string{"k", "d"}, []projectionCase{
		{query: "SELECT w.k,w.d FROM w JOIN u ON w.k=u.k WHERE w.k>0", rows: [][]any{projectionRow(1, 100)}},
		{query: "SELECT w.k,w.d FROM u JOIN w ON w.k=u.k WHERE w.k>0", rows: [][]any{projectionRow(1, 100)}},
		{query: "SELECT w.k,w.d FROM u JOIN w ON w.k=u.k WHERE u.k>0", rows: [][]any{projectionRow(1, 100)}},
		{query: "SELECT w.k,w.d FROM u JOIN w ON w.k=u.k AND u.k>0", rows: [][]any{projectionRow(1, 100)}},
		{query: "SELECT w.k,w.d FROM u,w WHERE w.k=u.k AND u.n>10", rows: [][]any{projectionRow(1, 100)}},
		{query: "SELECT w.k,w.d FROM u,w WHERE w.k=u.k AND w.d>0 AND u.n>10"},
		{query: "SELECT k,d FROM w NATURAL JOIN u WHERE n>10", rows: [][]any{projectionRow(1, 100)}},
		{query: "SELECT k,y.d FROM w x JOIN w y USING (k) WHERE k>0", rows: [][]any{projectionRow(1, 100)}},
		{query: "SELECT w.k,u.n AS d FROM u JOIN w ON w.k=u.k", rows: [][]any{projectionRow(0, 10), projectionRow(1, 11)}},
		{query: "SELECT w.k,w.d FROM w JOIN u ON w.k=u.k WHERE w.k>0 FOR UPDATE", rows: [][]any{projectionRow(1, 100)}},
		// Nullable side: strict outputs still follow the join.
		{query: "SELECT u.k,w.d FROM u LEFT JOIN w ON w.k=u.k"},
		{query: "SELECT u.k,w.d FROM u LEFT JOIN w ON w.k=u.k AND w.k>0", rows: padded},
		{query: "SELECT u.k,w.d FROM u LEFT JOIN w ON w.k=u.k AND u.k>0", rows: padded},
		{query: "SELECT u.k,w.d FROM u LEFT JOIN w ON w.k=u.k WHERE u.k>0", rows: padded[1:]},
		{query: "SELECT u.k,w.k AS d FROM u LEFT JOIN w ON w.k=u.k", rows: [][]any{projectionRow(0, 0), projectionRow(1, 1), projectionRow(2, nil)}},
		{query: "SELECT w.k,w.d FROM w LEFT JOIN u ON w.k=u.k WHERE w.k>0", rows: [][]any{projectionRow(1, 100)}},
		{query: "SELECT w.k,w.d FROM u RIGHT JOIN w ON w.k=u.k WHERE w.k>0", rows: [][]any{projectionRow(1, 100)}},
		{query: "SELECT w.k,w.d FROM u FULL JOIN w ON w.k=u.k WHERE w.k>0", rows: [][]any{projectionRow(1, 100)}},
		{query: "SELECT k,d FROM wleft WHERE k>0", rows: padded[1:]},
		{query: "SELECT k,k AS d FROM wleft WHERE k<1", rows: [][]any{projectionRow(0, 0)}},
		// Non-strict outputs are fixed below the join that could null-extend them.
		{query: "SELECT u.k,s.d FROM u LEFT JOIN wcase s ON s.k=u.k AND s.k>0", rows: padded},
		{query: "SELECT u.k,s.d FROM u LEFT JOIN wcase s ON s.k=u.k AND u.k>0"},
		{query: "SELECT u.k,s.k AS d FROM u LEFT JOIN wcase s ON s.k=u.k AND u.k>0", rows: [][]any{projectionRow(0, nil), projectionRow(1, 1), projectionRow(2, nil)}},
		{query: "SELECT u.k,s.d FROM u LEFT JOIN (SELECT k,coalesce(100/k,0) AS d FROM t) s ON s.k=u.k AND u.k>0"},
		{query: "SELECT u.k,s.k AS d FROM u LEFT JOIN (SELECT k,coalesce(100/k,0) AS q FROM t) s ON s.k=u.k AND u.k>0", rows: [][]any{projectionRow(0, nil), projectionRow(1, 1), projectionRow(2, nil)}},
		{query: "SELECT u.k,e AS d FROM u LEFT JOIN (SELECT k,d+1 AS e FROM wcase) s ON s.k=u.k AND u.k>0"},
		// A strict outer conjunct turns the outer join into an inner join.
		{query: "SELECT u.k,s.d FROM u LEFT JOIN wcase s ON s.k=u.k WHERE s.k>0", rows: [][]any{projectionRow(1, 100)}},
		{query: "SELECT u.k,s.d FROM wcase s RIGHT JOIN u ON s.k=u.k WHERE s.k>0", rows: [][]any{projectionRow(1, 100)}},
		{query: "SELECT u.k,s.d FROM u LEFT JOIN wcase s ON s.k=u.k WHERE s.k>0 OR s.k IS NULL"},
		// LATERAL and enclosing references.
		{query: "SELECT u.k,s.d FROM u,LATERAL (SELECT t.k,100/t.k d FROM t WHERE t.k=u.k) s WHERE s.k>0", rows: [][]any{projectionRow(1, 100)}},
		{query: "SELECT u.k,s.d FROM u,LATERAL (SELECT t.k,100/u.k d FROM t) s WHERE u.k>0 AND s.k>0", rows: [][]any{projectionRow(1, 100), projectionRow(2, 50)}},
		{query: "SELECT u.k,s.d FROM u,LATERAL (SELECT u.n,100/u.k d) s WHERE s.n>10", rows: [][]any{projectionRow(1, 100), projectionRow(2, 50)}},
		{query: "SELECT u.k,s.d FROM u,LATERAL (SELECT u.n,100/u.k d OFFSET 0) s WHERE s.n>10"},
		{query: "SELECT u.k,s.d FROM u LEFT JOIN LATERAL (SELECT 100/u.k AS d,u.k AS kk) s ON s.kk>0"},
		{query: "SELECT w.k,l.d FROM w,LATERAL (SELECT w.d AS d) l WHERE w.k>0", rows: [][]any{projectionRow(1, 100)}},
		{query: "SELECT w.k,g AS d FROM w,generate_series(100,w.d) g WHERE w.k>0", rows: [][]any{projectionRow(1, 100)}},
		{query: "SELECT u.k,(SELECT d FROM w WHERE w.k=u.k AND w.k>0) AS d FROM u", rows: padded},
		{query: "SELECT u.k,(SELECT d FROM w WHERE w.k=u.k) AS d FROM u WHERE u.k>0", rows: padded[1:]},
		{query: "SELECT u.k,(SELECT d FROM w WHERE w.k=u.k) AS d FROM u"},
		{query: "SELECT u.k,u.n AS d FROM u WHERE EXISTS (SELECT d FROM w WHERE w.k=u.k)", rows: [][]any{projectionRow(0, 10), projectionRow(1, 11)}},
		{query: "SELECT u.k,u.n AS d FROM u WHERE u.n IN (SELECT d FROM w WHERE k>0)", rows: projectionNone},
	})
}

// A subquery with its own evaluation boundary keeps whole rows, but admits the
// conjuncts that PostgreSQL pushes below that boundary.
func TestReferenceProjectionDemandBoundaries(t *testing.T) {
	const s = "SELECT k,100/k AS d"
	views := map[string]string{
		"wo": s + " FROM t ORDER BY k", "wl": s + " FROM t LIMIT 10", "woff": s + " FROM t OFFSET 0", "wdist": "SELECT DISTINCT k,100/k AS d FROM t",
		"wdon": "SELECT DISTINCT ON (k) k,s,100/k AS d FROM t ORDER BY k", "wdon2": "SELECT DISTINCT ON (k) k,s,100/k AS d FROM t",
		"wgrp":  s + ",count(*) AS c FROM t GROUP BY k",
		"whav":  s + ",count(*) AS c FROM t GROUP BY k HAVING count(*)>0",
		"wagg":  s + ",sum(100/k) AS q FROM t GROUP BY k",
		"wall":  "SELECT count(*) AS c,100/min(k) AS d FROM t",
		"wroll": s + " FROM t GROUP BY ROLLUP(k)",
		"wuni":  s + " FROM t UNION ALL SELECT k,100/k FROM t", "wuniq": s + " FROM t UNION SELECT k,100/k FROM t",
		"wint": s + " FROM t INTERSECT SELECT k,100/k FROM t", "wexc": s + " FROM t EXCEPT SELECT 5,5",
		"wmix": "SELECT k,100/k AS d FROM t UNION ALL SELECT 5::bigint,5",
		"wwin": s + ",row_number() OVER (PARTITION BY k) AS r FROM t", "wwin2": s + ",row_number() OVER (ORDER BY k) AS r FROM t",
		"wwin3": s + ",row_number() OVER (PARTITION BY k) AS r,sum(k) OVER () AS q FROM t",
		"wsrf":  s + ",generate_series(1,2) AS g FROM t", "wvol": s + ",random() AS r FROM t", "wlock": s + " FROM t FOR UPDATE",
		"wcte": "WITH c AS (SELECT k FROM t) SELECT k,100/k AS d FROM c", "wmat": "WITH c AS MATERIALIZED (SELECT k,100/k AS d FROM t) SELECT k,d FROM c",
		"wbar": "SELECT k,s,100/k AS d FROM t",
	}
	var setup []string
	for name, body := range views {
		option := ""
		if name == "wbar" {
			option = " WITH (security_barrier)"
		}
		setup = append(setup, "CREATE VIEW "+name+option+" AS "+body)
	}
	setup = append(setup, "CREATE VIEW wnest AS SELECT k,d FROM wgrp", "CREATE VIEW wbarnest AS SELECT k,d FROM wbar",
		"CREATE FUNCTION fv(int) RETURNS int LANGUAGE sql VOLATILE AS 'SELECT 100/$1'", "CREATE VIEW wfv AS SELECT k,fv(k) AS d FROM t")
	var cases []projectionCase
	for _, name := range []string{"wo", "wdist", "wdon", "wdon2", "wgrp", "whav", "wagg", "wuniq", "wint", "wwin", "wvol", "wlock", "wcte", "wbar", "wnest", "wbarnest"} {
		cases = append(cases, projectionCase{query: "SELECT d FROM " + name + " WHERE k>0", rows: projection100},
			projectionCase{query: "SELECT d FROM " + name + " WHERE k>$1::int", args: []any{int64(0)}, rows: projection100},
			projectionCase{query: "SELECT d FROM " + name + " WHERE d>0 AND k>0", rows: projection100},
			projectionCase{query: "SELECT d FROM " + name + " WHERE d>0"},
			projectionCase{query: "SELECT d FROM " + name})
	}
	for _, name := range []string{"wl", "woff", "wroll", "wexc", "wwin2", "wwin3", "wmat"} {
		cases = append(cases, projectionCase{query: "SELECT d FROM " + name + " WHERE k>0"})
	}
	twice := [][]any{projectionRow(100), projectionRow(100)}
	projectionCases(t, setup, []string{"d"}, append(cases, []projectionCase{
		{query: "SELECT d FROM wfv WHERE k>0", rows: projection100},
		{query: "SELECT k AS d FROM wfv WHERE d>0 AND k>0", rows: projectionOne},
		{query: "SELECT d FROM wuni WHERE k>0", rows: twice},
		{query: "SELECT d FROM wmix WHERE k=1"},
		{query: "SELECT d FROM wsrf WHERE k>0", rows: twice},
		{query: "SELECT k AS d FROM wsrf WHERE g>1 AND k>0", rows: projectionOne},
		{query: "SELECT d FROM wsrf WHERE g>1"},
		{query: "SELECT d FROM wdon WHERE s='x'"},
		{query: "SELECT d FROM wgrp WHERE c>0"},
		{query: "SELECT d FROM wgrp WHERE c>0 AND k>0", rows: projection100},
		{query: "SELECT d FROM wall WHERE c>5", rows: projectionNone},
		{query: "SELECT d FROM wall WHERE c>0"},
		{query: "SELECT d FROM wwin WHERE r=1 AND k>0", rows: projection100},
		{query: "SELECT d FROM wwin2 WHERE r=2"},
		{query: "SELECT d FROM wvol WHERE r<2 AND k>0", rows: projection100},
		{query: "SELECT d FROM wvol WHERE r>2"},
		{query: "SELECT d FROM wo WHERE k>0 FOR UPDATE", rows: projection100},
		{query: "SELECT d FROM wo WHERE abs(k)>0", rows: projection100},
		{query: "SELECT d FROM wo WHERE k>0 AND random()<2", rows: projection100},
		{query: "SELECT d FROM wo WHERE k>(SELECT min(u.k) FROM u)", rows: projection100},
		{query: "SELECT d FROM wo WHERE k IN (SELECT n-10 FROM u WHERE n>10)"},
		{query: "SELECT d FROM wo WHERE EXISTS (SELECT 1 FROM u WHERE u.k=wo.k AND u.n>10)"},
		{query: "SELECT wo.d FROM u JOIN wo ON u.k=wo.k WHERE u.k>0"},
		{query: "SELECT wo.d FROM u JOIN wo ON u.k=wo.k WHERE wo.k>0", rows: projection100},
		{query: "SELECT wo.d FROM wo JOIN u ON u.k=wo.k WHERE abs(wo.k)>0", rows: projection100},
		{query: "SELECT wo.d FROM u LEFT JOIN wo ON u.k=wo.k AND wo.k>0", rows: [][]any{projectionRow(nil), projectionRow(100), projectionRow(nil)}},
		{query: "SELECT wo.d FROM u LEFT JOIN wo ON u.k=wo.k AND u.k>0"},
		{query: "SELECT wo.d FROM u LEFT JOIN wo ON u.k=wo.k WHERE wo.k>0", rows: projection100},
		{query: "SELECT wo.d FROM u FULL JOIN wo ON u.k=wo.k WHERE wo.k>0", rows: projection100},
		{query: "SELECT wo.d FROM u LEFT JOIN wo ON u.k=wo.k WHERE wo.k>0 IS NOT FALSE"},
		{query: "SELECT k AS d FROM wo WHERE k=0", rows: [][]any{projectionRow(0)}},
		{query: "SELECT d FROM (SELECT k,100/k AS d FROM t GROUP BY GROUPING SETS ((k))) s WHERE k>0", rows: projection100},
		{query: "SELECT d FROM (SELECT k,100/k d FROM t OFFSET 0) s WHERE k>0"},
		{query: "SELECT d FROM (SELECT DISTINCT ON (k) k,100/k d FROM t) s WHERE k>0", rows: projection100},
		{query: "SELECT d FROM (SELECT * FROM (SELECT DISTINCT k,100/k d FROM t) x) s WHERE k>0", rows: projection100},
		{query: "SELECT d FROM (SELECT k,100/k d,generate_series(1,k) g FROM t) s WHERE k>0", rows: projection100},
		{query: "SELECT d FROM (SELECT k,100/k d FROM (SELECT k FROM t WHERE k>0 LIMIT 1) z) s", rows: projection100},
		{query: "WITH c AS MATERIALIZED (SELECT k,100/k d FROM t) SELECT d FROM c WHERE k>0"},
		{query: "WITH c AS (SELECT k,100/k d FROM t) SELECT x.d FROM c x,c y WHERE x.k>0 AND y.k=x.k"},
		{query: "WITH c AS NOT MATERIALIZED (SELECT k,100/k d FROM t) SELECT x.d FROM c x,c y WHERE x.k>0 AND y.k=x.k", rows: projection100},
		// Only leakproof conjuncts precede a security barrier.
		{query: "SELECT d FROM wbar WHERE abs(k)>0"},
		{query: "SELECT d FROM wbar WHERE k+1>1"},
		{query: "SELECT d FROM wbar WHERE s LIKE 'x%'"},
		{query: "SELECT d FROM wbar WHERE s='x'", rows: projection100},
		{query: "SELECT d FROM wbar WHERE s>'w' AND s<'y'", rows: projection100},
		{query: "SELECT d FROM wbar WHERE k::bigint>0", rows: projection100},
		{query: "SELECT d FROM wbar WHERE k IN (1,2)", rows: projection100},
		{query: "SELECT d FROM wbar WHERE k IS NOT NULL AND k<>0", rows: projection100},
		{query: "SELECT d FROM wbar WHERE abs(k)>0 AND k>0", rows: projection100},
		{query: "SELECT wbar.d FROM u JOIN wbar ON u.k=wbar.k WHERE u.k>0"},
	}...))
}

// Overflow in a released function, consumers that own the rows, and lifetimes.
func TestReferenceProjectionDemandConsumers(t *testing.T) {
	projectionScenario(t, []string{"CREATE VIEW v AS SELECT a,abs(a) AS d FROM t", "CREATE VIEW w AS SELECT k,100/k AS d FROM t", "CREATE SEQUENCE sq",
		"CREATE VIEW vs AS SELECT k,nextval('sq') AS n,100/k AS d FROM t"},
		func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, exec func(...string)) {
			run := func(s fixture.Step) {
				t.Helper()
				fixture.RunStep(t, p.Ctx, c, b.Recorder, s)
			}
			both := func(s fixture.Step) {
				t.Helper()
				run(s)
				run(fixture.Prepared(s))
			}
			overflow := fixture.Diagnostic{Code: "22003", Message: "smallint out of range"}
			division := fixture.Diagnostic{Code: "22012", Message: "division by zero"}
			stored := func() {
				t.Helper()
				both(fixture.Select("SELECT d FROM v WHERE a>0", []string{"d"}, []string{"INT2"}, [][]any{{int64(7)}}))
				both(fixture.Select("SELECT d FROM (SELECT a,abs(a) d FROM t) s WHERE a>0", []string{"d"}, []string{"INT2"}, [][]any{{int64(7)}}))
				both(fixture.ImplicitError("SELECT d FROM v WHERE a<0", overflow))
				both(fixture.Select("SELECT d FROM w WHERE k>0", []string{"d"}, []string{"INT4"}, projection100))
			}
			stored()

			// Volatile outputs run once per row that reaches the subquery's target list.
			sequence := func(want int) {
				t.Helper()
				run(fixture.Select("SELECT last_value FROM sq", []string{"last_value"}, []string{"INT8"}, [][]any{projectionRow(want)}))
			}
			run(fixture.Select("SELECT k FROM vs WHERE k>0", []string{"k"}, []string{"INT4"}, projectionOne))
			sequence(1)
			run(fixture.Select("SELECT d FROM vs WHERE k>0", []string{"d"}, []string{"INT4"}, projection100))
			sequence(2)
			run(fixture.Select("SELECT n FROM vs WHERE k>0", []string{"n"}, []string{"INT8"}, [][]any{projectionRow(3)}))
			sequence(3)
			run(fixture.Select("SELECT s.k FROM (SELECT k,nextval('sq') n FROM t) s JOIN u ON u.k=s.k WHERE u.n>10", []string{"k"}, []string{"INT4"}, projectionOne))
			sequence(5)

			// Writers read only what their qualified rows demand.
			contents := func(rows ...[]any) {
				t.Helper()
				run(fixture.Select("SELECT k,n FROM u ORDER BY k,n", []string{"k", "n"}, []string{"INT4", "INT4"}, rows))
			}
			run(fixture.Exec("UPDATE u SET n=w.d FROM w WHERE w.k=u.k AND w.k>0", 1))
			contents(projectionRow(0, 10), projectionRow(1, 100), projectionRow(2, 12))
			run(fixture.Exec("UPDATE u SET n=w.d+1 FROM w WHERE w.k=u.k AND u.k>0", 1))
			run(fixture.ImplicitError("UPDATE u SET n=w.d FROM w WHERE w.k=u.k", division))
			contents(projectionRow(0, 10), projectionRow(1, 101), projectionRow(2, 12))
			run(fixture.Exec("UPDATE u SET n=n FROM w WHERE EXISTS (SELECT 1 FROM u x WHERE x.k<w.d) AND w.k>0 AND w.k=u.k", 1))
			run(fixture.Exec("DELETE FROM u USING w WHERE w.k=u.k AND w.k>5 AND w.d>0", 0))
			exec("MERGE INTO u USING w ON u.k=w.k AND w.k>0 WHEN MATCHED THEN UPDATE SET n=w.d+2")
			exec("MERGE INTO u USING w ON u.k=w.k WHEN MATCHED AND w.k>0 THEN UPDATE SET n=u.n+w.d")
			contents(projectionRow(0, 10), projectionRow(1, 202), projectionRow(2, 12))
			run(fixture.ImplicitError("MERGE INTO u USING w ON u.k=w.k WHEN MATCHED THEN UPDATE SET n=w.d", division))
			run(fixture.Exec("INSERT INTO u SELECT d,k FROM w WHERE k>0", 1))
			run(fixture.Exec("DELETE FROM u WHERE n IN (SELECT k FROM w WHERE d>0 AND k>0)", 1))
			contents(projectionRow(0, 10), projectionRow(1, 202), projectionRow(2, 12))
			exec("CREATE MATERIALIZED VIEW mv AS SELECT d FROM w WHERE k>0", "REFRESH MATERIALIZED VIEW mv")
			run(fixture.Select("SELECT d FROM mv", []string{"d"}, []string{"INT4"}, projection100))
			run(fixture.Select("SELECT row_to_json(w)::text AS d FROM w WHERE k>0", []string{"d"}, []string{"TEXT"}, [][]any{{`{"k":1,"d":100}`}}))

			// Cursors evaluate at their own reads and keep held rows.
			exec("BEGIN", "DECLARE c SCROLL CURSOR FOR SELECT k,d FROM w WHERE k>0", "DECLARE h CURSOR WITH HOLD FOR SELECT d FROM w WHERE k>0")
			for _, move := range []string{"FETCH 1 FROM c", "FETCH FIRST FROM c"} {
				run(fixture.Select(move, []string{"k", "d"}, []string{"INT4", "INT4"}, [][]any{projectionRow(1, 100)}))
			}
			exec("COMMIT")
			run(fixture.Select("FETCH ALL FROM h", []string{"d"}, []string{"INT4"}, projection100))
			exec("CLOSE h")

			// Held plans follow their parameters and later data.
			stmt, err := c.PrepareContext(p.Ctx, "SELECT d FROM w WHERE k>$1")
			if err != nil {
				t.Fatal(err)
			}
			defer stmt.Close()
			held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: "SELECT d FROM w WHERE k>$1"}
			fixture.RunStep(t, p.Ctx, held, b.Recorder, fixture.Select(held.SQL, []string{"d"}, []string{"INT4"}, projection100, int64(0)))
			fixture.RunStep(t, p.Ctx, held, b.Recorder, fixture.ImplicitError(held.SQL, division, int64(-1)))
			exec("INSERT INTO t VALUES (3,4,'z')")
			s := fixture.Select(held.SQL, []string{"d"}, []string{"INT4"}, [][]any{projectionRow(100), projectionRow(25)}, int64(0))
			s.Bag = true
			fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
			exec("DELETE FROM t WHERE k=4")

			// Both plans filter below the sort, which then emits the one kept row.
			var text strings.Builder
			rows, err := c.QueryContext(p.Ctx, "EXPLAIN (ANALYZE,COSTS OFF,TIMING OFF,SUMMARY OFF,BUFFERS OFF) SELECT d FROM (SELECT k,100/k AS d FROM t ORDER BY k) s WHERE k>0")
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			for rows.Next() {
				var line string
				if err := rows.Scan(&line); err != nil {
					t.Fatal(err)
				}
				text.WriteString(line + "\n")
			}
			if err := rows.Err(); err != nil || !strings.Contains(text.String(), "Sort (actual rows=1.00 loops=1)") || strings.Contains(text.String(), "never executed") {
				t.Fatal(text.String(), err)
			}

			if !b.PG {
				var dump bytes.Buffer
				if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
					t.Fatal(err)
				}
				if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(dump.Bytes())); err != nil {
					t.Fatal(err)
				}
				stored()
			}
		})
}

// Several readers, or several invocations of one reader, share captured sources.
func TestReferenceProjectionDemandSharedSources(t *testing.T) {
	const multi = "WITH c AS NOT MATERIALIZED (SELECT k,d FROM vo) "
	projectionCases(t, []string{
		"DELETE FROM t", "INSERT INTO t(k) VALUES (1),(2),(3)", "CREATE VIEW vo AS SELECT k,100/k AS d FROM t ORDER BY k",
		"CREATE VIEW w AS SELECT k,100/k AS d FROM t", "CREATE VIEW ww AS SELECT k,d FROM w", "CREATE TABLE o(k int)", "INSERT INTO o VALUES (3),(1)",
		"CREATE SEQUENCE sq", "CREATE VIEW v1 AS SELECT nextval('sq')::int AS k", "CREATE VIEW v2 AS SELECT k,100/k AS d FROM v1",
	}, []string{"k", "d"}, []projectionCase{
		{query: multi + "SELECT (SELECT count(*) FROM c WHERE k=1)::int AS k,(SELECT count(*) FROM c WHERE k>1)::int AS d", rows: [][]any{projectionRow(1, 2)}},
		{query: multi + "SELECT (SELECT count(*) FROM c WHERE k=1)::int AS k,(SELECT count(*) FROM c)::int AS d", rows: [][]any{projectionRow(1, 3)}},
		{query: multi + "SELECT k,d FROM c WHERE k=1 UNION ALL SELECT k,d FROM c WHERE k=2", rows: [][]any{projectionRow(1, 100), projectionRow(2, 50)}},
		{query: multi + "SELECT x.k,y.d FROM c x,c y WHERE x.k=1 AND y.k=2", rows: [][]any{projectionRow(1, 50)}},
		{query: "SELECT o.k,(SELECT d FROM w WHERE w.k>=o.k ORDER BY d LIMIT 1) AS d FROM o", rows: [][]any{projectionRow(3, 33), projectionRow(1, 33)}},
		{query: "SELECT o.k,(SELECT d FROM ww WHERE ww.k>=o.k ORDER BY d DESC LIMIT 1) AS d FROM o", rows: [][]any{projectionRow(3, 33), projectionRow(1, 100)}},
		{query: "SELECT o.k,(SELECT d FROM (SELECT k,d FROM w) s WHERE s.k>=o.k ORDER BY d LIMIT 1) AS d FROM o", rows: [][]any{projectionRow(3, 33), projectionRow(1, 33)}},
		{query: "SELECT o.k,(SELECT d FROM w WHERE w.k>=o.k ORDER BY d FETCH FIRST 1 ROW WITH TIES) AS d FROM o", rows: [][]any{projectionRow(3, 33), projectionRow(1, 33)}},
		{query: "SELECT o.k,(SELECT count(*)::int FROM o p LEFT JOIN w ON w.k=p.k WHERE w.d>=o.k) AS d FROM o", rows: [][]any{projectionRow(3, 2), projectionRow(1, 2)}},
		{query: "SELECT o.k,(SELECT max(d) FROM (SELECT DISTINCT k,100/k AS d FROM t) s WHERE s.k>1 AND s.k>=o.k) AS d FROM o", rows: [][]any{projectionRow(3, 33), projectionRow(1, 50)}},
		{query: "SELECT o.k,(s.d=100/s.k)::int AS d FROM o,LATERAL (SELECT v2.k,v2.d FROM v2) s WHERE s.k>0", rows: [][]any{projectionRow(3, 1), projectionRow(1, 1)}},
		{query: "SELECT s.k,s.d FROM o,LATERAL (SELECT y.k,100/y.k AS d FROM (SELECT x.k+0 AS k FROM (VALUES (o.k),(o.k+1)) x(k)) y) s WHERE s.k>0",
			rows: [][]any{projectionRow(3, 33), projectionRow(4, 25), projectionRow(1, 100), projectionRow(2, 50)}},
	})
}

func TestReferenceProjectionDemandAuthority(t *testing.T) {
	const role = "projection_demand_reader"
	fixture.RoleReferenceCleanup(t, []string{role})
	projectionScenario(t, []string{
		"CREATE ROLE " + role, "GRANT USAGE ON SCHEMA public TO " + role,
		"CREATE VIEW w AS SELECT k,100/k AS d FROM t", "GRANT SELECT ON w TO " + role,
		"CREATE FUNCTION fp(int) RETURNS int LANGUAGE sql IMMUTABLE AS 'SELECT 100/$1'", "REVOKE EXECUTE ON FUNCTION fp(int) FROM PUBLIC",
		"CREATE VIEW wp AS SELECT k,fp(k) AS d FROM t", "GRANT SELECT ON wp TO " + role,
		"CREATE TABLE rt(k int,o text)", "INSERT INTO rt VALUES (1,'" + role + "'),(0,'x')", "ALTER TABLE rt ENABLE ROW LEVEL SECURITY",
		"CREATE POLICY p ON rt USING (o=current_user)", "GRANT SELECT ON rt TO " + role,
		"CREATE VIEW rv WITH (security_invoker) AS SELECT k,100/k AS d FROM rt", "GRANT SELECT ON rv TO " + role,
	}, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, exec func(...string)) {
		both := func(s fixture.Step) {
			t.Helper()
			fixture.RunStep(t, p.Ctx, c, b.Recorder, s)
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Prepared(s))
		}
		rows := func(q string, want [][]any) {
			t.Helper()
			both(fixture.Select(q, []string{"d"}, []string{"INT4"}, want))
		}
		exec("SET ROLE " + role)
		rows("SELECT d FROM w WHERE k>0", projection100)
		both(fixture.ImplicitError("SELECT k FROM t", fixture.Diagnostic{Code: "42501", Message: "permission denied for table t"}))
		for _, q := range []string{"SELECT d FROM wp WHERE k>0", "SELECT d FROM wp WHERE k>5", "SELECT k FROM wp WHERE d>5", "SELECT s.d FROM (SELECT k,fp(k) AS d FROM w) s WHERE k>5"} {
			both(fixture.ImplicitError(q, fixture.Diagnostic{Code: "42501", Message: "permission denied for function fp"}))
		}
		rows("SELECT d FROM rv", projection100)
		rows("SELECT d FROM rv WHERE d>0", projection100)
		rows("SELECT s.d FROM (SELECT k,100/k AS d FROM rt) s WHERE k>=0", projection100)
		exec("RESET ROLE")
		rows("SELECT d FROM rv WHERE k>0", projection100)
		both(fixture.ImplicitError("SELECT d FROM rv", fixture.Diagnostic{Code: "22012", Message: "division by zero"}))
		exec("DROP VIEW rv,wp,w", "DROP TABLE rt", "DROP FUNCTION fp(int)", "REVOKE ALL ON SCHEMA public FROM "+role)
	})
}

// A row that its refreshed version disqualifies is dropped before any output of
// that version is evaluated.
func TestReferenceProjectionDemandRecheck(t *testing.T) {
	for _, tc := range []struct {
		name, source string
	}{
		{"view", "rv"}, {"nested", "rvv"}, {"subquery", "(SELECT id,v,100/v AS d FROM t) r"},
	} {
		for _, prepared := range []bool{false, true} {
			for value, want := range map[string][]int64{"0": nil, "20": {5}} {
				t.Run(tc.name+"/"+value+map[bool]string{true: "/prepared", false: "/direct"}[prepared], func(t *testing.T) {
					fixture.QueryLockScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, a, peer *sql.Conn) {
						fixture.LockExec(t, p.Ctx, a, "CREATE SEQUENCE s", 0)
						fixture.LockExec(t, p.Ctx, a, "CREATE VIEW rv AS SELECT id,v,100/v AS d FROM t", 0)
						fixture.LockExec(t, p.Ctx, a, "CREATE VIEW rvv AS SELECT id,v,d FROM rv", 0)
						ap, bp := 0, 0
						if b.PG {
							ap, bp = fixture.RowPIDs(t, p.Ctx, a, peer)
						}
						holder := fixture.QueryLockBegin(t, p.Ctx, a)
						fixture.RowAffected(t, p.Ctx, holder, "UPDATE t SET v="+value+" WHERE id=1", false, 1)
						q := "SELECT d+nextval('s')::int*0 AS v FROM " + tc.source + " WHERE id=1 AND v>0 ORDER BY v FOR UPDATE"
						done := fixture.RowAsync(t, p.Ctx, peer, q, prepared, true, b.Recorder.RawBackend)
						if b.PG {
							fixture.RowWait(t, p.Ctx, bp, ap)
						} else {
							fixture.LimitSequenceCapture(t, p.Ctx, holder)
						}
						if err := holder.Commit(); err != nil {
							t.Fatal(err)
						}
						fixture.LimitLockValues(t, fixture.LockResult(t, done), b.PG, want...)
					})
				})
			}
		}
	}
}
