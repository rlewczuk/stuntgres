package reference_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"stuntgres/pgserver"
	"stuntgres/reference/fixture"
)

// A CTE that several queries read has one producer, so every reader must find
// all the columns it uses. The cases run through the server because only its
// routes drop the outputs that the query around a subquery does not read.

const (
	cteSharedT = "1:t1:10 2:t2:20"
	cteSharedS = "1:t1 9:t9"
)

type cteSharedCase struct {
	name  string
	setup string // statement run first, in the same transaction
	query string
	rows  string // "a|b;c|d"; empty when the statement returns no rows
	code  string // expected SQLSTATE instead of rows
	t, s  string // table contents afterwards; empty when unchanged
}

// cteSharedHinted repeats every case without a hint, MATERIALIZED and NOT
// MATERIALIZED, in place of "{hint}".
func cteSharedHinted(cases ...cteSharedCase) []cteSharedCase {
	var hinted []cteSharedCase
	for _, c := range cases {
		for _, h := range []struct{ name, sql string }{
			{"default", ""}, {"materialized", "MATERIALIZED "}, {"not_materialized", "NOT MATERIALIZED "},
		} {
			v := c
			v.name += "/" + h.name
			v.setup = strings.ReplaceAll(v.setup, "{hint}", h.sql)
			v.query = strings.ReplaceAll(v.query, "{hint}", h.sql)
			hinted = append(hinted, v)
		}
	}
	return hinted
}

func runCTEShared(t *testing.T, cases []cteSharedCase) {
	t.Helper()
	cfg := pgserver.Config{Accounts: []pgserver.Account{{Username: fixture.ServerUser, Password: fixture.ServerPassword, Databases: []string{fixture.ServerDatabase}}}}
	f := fixture.NewEmbeddedServerFixture(t, cfg, fixture.ServerUser, fixture.ServerPassword, fixture.ServerDatabase)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			config, err := pgconn.ParseConfig(b.DSN)
			if err != nil {
				t.Fatal(err)
			}
			if b.DialFunc != nil {
				config.DialFunc = b.DialFunc
			}
			conn, err := pgconn.ConnectConfig(f.Ctx, config)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := conn.Close(ctx); err != nil {
					t.Errorf("close: %v", err)
				}
			})
			cteSharedExec(t, f.Ctx, conn, "CREATE TABLE t(id int PRIMARY KEY, tok text, n int); CREATE TABLE s(id int PRIMARY KEY, tok text)")
			cteSharedExec(t, f.Ctx, conn, "INSERT INTO t VALUES(1,'t1',10),(2,'t2',20); INSERT INTO s VALUES(1,'t1'),(9,'t9')")
			for _, c := range cases {
				for _, route := range []string{"simple", "extended", "plpgsql"} {
					t.Run(c.name+"/"+route, func(t *testing.T) {
						runCTESharedRoute(t, f.Ctx, conn, route, c)
					})
				}
			}
		})
	}
}

func cteSharedExec(t *testing.T, ctx context.Context, conn *pgconn.PgConn, sql string) []*pgconn.Result {
	t.Helper()
	results, err := conn.Exec(ctx, sql).ReadAll()
	if err != nil {
		t.Fatalf("%q: %v", sql, err)
	}
	return results
}

func cteSharedRows(result *pgconn.Result) string {
	rows := make([]string, len(result.Rows))
	for i, row := range result.Rows {
		cells := make([]string, len(row))
		for j, v := range row {
			cells[j] = string(v)
			if v == nil {
				cells[j] = "NULL"
			}
		}
		rows[i] = strings.Join(cells, "|")
	}
	return strings.Join(rows, ";")
}

// runCTESharedRoute runs one case in a transaction that is rolled back. The
// PL/pgSQL route loops over the rows of the statement and returns them as
// records, or runs a statement without rows as it is.
func runCTESharedRoute(t *testing.T, ctx context.Context, conn *pgconn.PgConn, route string, c cteSharedCase) {
	cteSharedExec(t, ctx, conn, "BEGIN")
	defer cteSharedExec(t, ctx, conn, "ROLLBACK")
	if c.setup != "" {
		cteSharedExec(t, ctx, conn, c.setup)
	}
	query, want := c.query, c.rows
	var result *pgconn.Result
	var err error
	switch route {
	case "extended":
		result = conn.ExecParams(ctx, query, nil, nil, nil, nil).Read()
		err = result.Err
	case "plpgsql":
		body := "BEGIN " + query + "; RETURN ''; END"
		if c.rows != "" || c.code != "" {
			body = "DECLARE rec record; got text := ''; BEGIN FOR rec IN " + query + " LOOP got := got || rec::text || ';'; END LOOP; RETURN got; END"
		}
		if want != "" {
			want = "(" + strings.NewReplacer("|", ",", ";", ");(").Replace(want) + ");"
		}
		cteSharedExec(t, ctx, conn, "CREATE FUNCTION pf() RETURNS text LANGUAGE plpgsql AS $pf$ "+body+" $pf$")
		query = "SELECT pf()"
		fallthrough
	default:
		var results []*pgconn.Result
		results, err = conn.Exec(ctx, query).ReadAll()
		if err == nil {
			result = results[0]
		}
	}
	if c.code != "" {
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != c.code {
			t.Fatalf("%q: want SQLSTATE %s, got %v", c.query, c.code, err)
		}
		return
	}
	if err != nil {
		t.Fatalf("%q: %v", c.query, err)
	}
	if got := cteSharedRows(result); got != want {
		t.Errorf("%q: rows got %q want %q", c.query, got, want)
	}
	wantT, wantS := c.t, c.s
	if wantT == "" {
		wantT = cteSharedT
	}
	if wantS == "" {
		wantS = cteSharedS
	}
	state := cteSharedExec(t, ctx, conn, "SELECT (SELECT string_agg(id||':'||tok||':'||n, ' ' ORDER BY id) FROM t), (SELECT string_agg(id||':'||tok, ' ' ORDER BY id) FROM s)")
	if got := cteSharedRows(state[0]); got != wantT+"|"+wantS {
		t.Errorf("%q: tables got %q want %q", c.query, got, wantT+"|"+wantS)
	}
}

// Every shape has its readers in both orders.
func TestReferenceQueryCTESharedOutputs(t *testing.T) {
	const (
		d       = "WITH d AS {hint}(SELECT id, tok FROM t)"
		dn      = "WITH d AS {hint}(SELECT id, tok, n FROM t)"
		scalars = " SELECT (SELECT max(tok) FROM d) a, (SELECT max(id) FROM d) b"
		reverse = " SELECT (SELECT max(id) FROM d) a, (SELECT max(tok) FROM d) b"
		concat  = " SELECT (SELECT max(tok) FROM d) || (SELECT max(id) FROM d)"
		back    = " SELECT (SELECT max(id) FROM d) || (SELECT max(tok) FROM d)"
		body    = "CREATE FUNCTION ff() RETURNS text LANGUAGE sql AS $$ "
		count   = " SELECT count(*) FROM t WHERE "
		byTok   = "tok IN (SELECT tok FROM d)"
		byID    = "id IN (SELECT id FROM d)"
		exists  = "EXISTS (SELECT 1 FROM d WHERE d.id = t.id)"
	)
	runCTEShared(t, cteSharedHinted(
		cteSharedCase{name: "scalars", query: d + scalars, rows: "t2|2"},
		cteSharedCase{name: "scalars_reversed", query: d + reverse, rows: "2|t2"},
		cteSharedCase{name: "in_in", query: d + count + byTok + " AND " + byID, rows: "2"},
		cteSharedCase{name: "in_in_reversed", query: d + count + byID + " AND " + byTok, rows: "2"},
		cteSharedCase{name: "in_exists", query: d + count + byTok + " AND " + exists, rows: "2"},
		cteSharedCase{name: "in_exists_reversed", query: d + count + exists + " AND " + byTok, rows: "2"},
		cteSharedCase{name: "from_in", query: d + " SELECT count(*) FROM d WHERE " + byID, rows: "2"},
		cteSharedCase{name: "from_in_reversed", query: d + " SELECT max(id) FROM d WHERE " + byTok, rows: "2"},
		cteSharedCase{name: "from_in_other_column", query: dn + " SELECT max(tok) FROM d WHERE n IN (SELECT n FROM d)", rows: "t2"},
		cteSharedCase{name: "from_in_other_column_reversed", query: dn + " SELECT max(n) FROM d WHERE " + byTok, rows: "20"},
		cteSharedCase{name: "two_from_items", query: d + " SELECT max(a.id), max(b.tok) FROM d a, d b", rows: "2|t2"},
		cteSharedCase{name: "two_from_items_reversed", query: d + " SELECT max(a.tok), max(b.id) FROM d a, d b", rows: "t2|2"},
		cteSharedCase{name: "two_ctes", query: d + ", x AS (SELECT tok FROM d), y AS (SELECT id FROM d) SELECT (SELECT max(tok) FROM x), (SELECT max(id) FROM y)", rows: "t2|2"},
		cteSharedCase{name: "two_ctes_reversed", query: d + ", y AS (SELECT id FROM d), x AS (SELECT tok FROM d) SELECT (SELECT max(id) FROM y), (SELECT max(tok) FROM x)", rows: "2|t2"},
		cteSharedCase{name: "cte_and_query", query: d + ", x AS (SELECT tok FROM d) SELECT max(id), (SELECT max(tok) FROM x) FROM d", rows: "2|t2"},
		cteSharedCase{name: "cte_and_query_reversed", query: d + ", x AS (SELECT tok FROM d) SELECT (SELECT max(tok) FROM x), max(id) FROM d", rows: "t2|2"},
		cteSharedCase{name: "union", query: d + " SELECT max(id)::text FROM d UNION ALL SELECT max(tok) FROM d", rows: "2;t2"},
		cteSharedCase{name: "union_reversed", query: d + " SELECT max(tok) FROM d UNION ALL SELECT max(id)::text FROM d", rows: "t2;2"},
		cteSharedCase{name: "view", setup: "CREATE VIEW v AS " + d + scalars, query: "SELECT a, b FROM v", rows: "t2|2"},
		cteSharedCase{name: "view_reversed", setup: "CREATE VIEW v AS " + d + reverse, query: "SELECT a, b FROM v", rows: "2|t2"},
		cteSharedCase{name: "sql_function", setup: body + d + concat + " $$", query: "SELECT ff()", rows: "t22"},
		cteSharedCase{name: "sql_function_reversed", setup: body + d + back + " $$", query: "SELECT ff()", rows: "2t2"},
	))
}

// Auxiliary and main statements that change data read one CTE, and the body of
// a CTE that changes data is read twice.
func TestReferenceQueryCTESharedOutputsMutation(t *testing.T) {
	const d = "WITH d AS {hint}(SELECT id, tok FROM t)"
	var cases []cteSharedCase

	// Two auxiliary statements on different columns: byTok changes s, byID changes s or t.
	for _, v := range []struct{ name, byTok, tokResult, byID, idResult, rows, t, s string }{
		{"delete",
			"DELETE FROM s WHERE tok IN (SELECT tok FROM d)", " RETURNING tok",
			"DELETE FROM t WHERE id IN (SELECT id FROM d)", " RETURNING id",
			"t1|2", "NULL", "9:t9"},
		{"update",
			"UPDATE s SET tok = 'q' WHERE tok IN (SELECT tok FROM d)", " RETURNING tok",
			"UPDATE t SET n = 0 WHERE id IN (SELECT id FROM d)", " RETURNING id",
			"q|2", "1:t1:0 2:t2:0", "1:q 9:t9"},
		{"insert",
			"INSERT INTO s SELECT right(tok, 1)::int + 200, tok FROM d", " RETURNING tok",
			"INSERT INTO s SELECT id + 100, 'x' FROM d", " RETURNING id",
			"t2|102", "", "1:t1 9:t9 101:x 102:x 201:t1 202:t2"},
		{"merge",
			"MERGE INTO s USING (SELECT tok FROM d) q ON s.tok = q.tok WHEN MATCHED THEN DELETE", " RETURNING s.tok",
			"MERGE INTO t USING (SELECT id FROM d) q ON t.id = q.id WHEN MATCHED THEN UPDATE SET n = 5", " RETURNING t.id",
			"t1|2", "1:t1:5 2:t2:5", "9:t9"},
	} {
		returningX := "x AS (" + v.byTok + v.tokResult + ")"
		returningY := "y AS (" + v.byID + v.idResult + ")"
		results := " SELECT (SELECT max(tok) FROM x), (SELECT max(id) FROM y)"
		x, y := "x AS ("+v.byTok+")", "y AS ("+v.byID+")"
		cases = append(cases,
			cteSharedCase{name: v.name, query: d + ", " + x + ", " + y + " SELECT 1", rows: "1", t: v.t, s: v.s},
			cteSharedCase{name: v.name + "_reversed", query: d + ", " + y + ", " + x + " SELECT 1", rows: "1", t: v.t, s: v.s},
			cteSharedCase{name: v.name + "_returning", query: d + ", " + returningX + ", " + returningY + results, rows: v.rows, t: v.t, s: v.s},
			cteSharedCase{name: v.name + "_returning_reversed", query: d + ", " + returningY + ", " + returningX + results, rows: v.rows, t: v.t, s: v.s},
		)
	}

	// An auxiliary statement and the main statement, with the columns swapped
	// between them in the second run.
	for _, order := range []struct {
		name, aux, s string
		main         []struct{ name, sql, result, rows, t, s string }
	}{
		{"main_by_id", "INSERT INTO s SELECT 50, max(tok) FROM d", " 50:t2", []struct{ name, sql, result, rows, t, s string }{
			{"delete", "DELETE FROM t WHERE id IN (SELECT id FROM d)", " RETURNING id", "1;2", "NULL", ""},
			{"update", "UPDATE t SET n = d.id FROM d WHERE t.id = d.id", " RETURNING t.n", "1;2", "1:t1:1 2:t2:2", ""},
			{"insert", "INSERT INTO s SELECT id + 50, 'w' FROM d", " RETURNING id", "51;52", "", " 51:w 52:w"},
			{"merge", "MERGE INTO t USING (SELECT id FROM d) q ON q.id = t.id WHEN MATCHED THEN UPDATE SET n = q.id", " RETURNING t.n", "1;2", "1:t1:1 2:t2:2", ""},
		}},
		{"main_by_tok", "INSERT INTO s SELECT max(id) + 48, 'a' FROM d", " 50:a", []struct{ name, sql, result, rows, t, s string }{
			{"delete", "DELETE FROM t WHERE tok IN (SELECT tok FROM d)", " RETURNING id", "1;2", "NULL", ""},
			{"update", "UPDATE t SET n = right(d.tok, 1)::int FROM d WHERE t.tok = d.tok", " RETURNING t.n", "1;2", "1:t1:1 2:t2:2", ""},
			{"insert", "INSERT INTO s SELECT right(tok, 1)::int + 60, tok FROM d", " RETURNING id", "61;62", "", " 61:t1 62:t2"},
			{"merge", "MERGE INTO t USING (SELECT tok FROM d) q ON q.tok = t.tok WHEN MATCHED THEN UPDATE SET n = right(q.tok, 1)::int", " RETURNING t.n", "1;2", "1:t1:1 2:t2:2", ""},
		}},
	} {
		for _, v := range order.main {
			query := d + ", x AS (" + order.aux + ") " + v.sql
			s := cteSharedS + order.s + v.s
			cases = append(cases,
				cteSharedCase{name: order.name + "_" + v.name, query: query, t: v.t, s: s},
				cteSharedCase{name: order.name + "_" + v.name + "_returning", query: query + v.result, rows: v.rows, t: v.t, s: s},
			)
		}
	}

	const (
		deleted = "WITH d AS {hint}(DELETE FROM t RETURNING id, tok)"
		updated = "WITH d AS {hint}(UPDATE t SET n = n + 1 RETURNING id, tok, n)"
		bumped  = "1:t1:11 2:t2:21"

		byTok = "x AS (DELETE FROM s WHERE tok IN (SELECT tok FROM d))"
		byID  = "y AS (DELETE FROM t WHERE id IN (SELECT id FROM d) RETURNING id)"
		ids   = "x AS (INSERT INTO s SELECT id + 100, 'x' FROM d RETURNING id)"
		toks  = "y AS (INSERT INTO s SELECT 200 + length(tok), tok FROM d LIMIT 1 RETURNING tok)"
		added = "1:t1 9:t9 101:x 102:x 202:t1"
	)
	cases = append(cases,
		cteSharedCase{name: "two_deletes", query: d + ", " + byTok + ", " + byID + " SELECT count(*) FROM y", rows: "2", t: "NULL", s: "9:t9"},
		cteSharedCase{name: "two_deletes_reversed", query: d + ", " + byID + ", " + byTok + " SELECT count(*) FROM y", rows: "2", t: "NULL", s: "9:t9"},
		cteSharedCase{name: "insert_from_both", query: d + ", " + ids + ", " + toks + " SELECT (SELECT count(*) FROM x), (SELECT tok FROM y)", rows: "2|t1", s: added},
		cteSharedCase{name: "insert_from_both_reversed", query: d + ", " + toks + ", " + ids + " SELECT (SELECT tok FROM y), (SELECT count(*) FROM x)", rows: "t1|2", s: added},
		cteSharedCase{name: "delete_then_read", query: d + ", x AS (DELETE FROM s WHERE tok IN (SELECT tok FROM d) RETURNING id) SELECT (SELECT count(*) FROM x), (SELECT max(id) FROM d)", rows: "1|2", s: "9:t9"},
		cteSharedCase{name: "delete_then_read_reversed", query: d + ", x AS (DELETE FROM s WHERE tok IN (SELECT tok FROM d) RETURNING id) SELECT (SELECT max(id) FROM d), (SELECT count(*) FROM x)", rows: "2|1", s: "9:t9"},
		cteSharedCase{name: "joined", query: d + ", x AS (UPDATE s SET tok = d.tok || 'z' FROM d WHERE s.tok = d.tok), y AS (DELETE FROM t USING d WHERE t.id = d.id RETURNING t.id) SELECT count(*) FROM y", rows: "2", t: "NULL", s: "1:t1z 9:t9"},
		cteSharedCase{name: "joined_merge", query: d + ", x AS (MERGE INTO s USING d ON s.tok = d.tok WHEN MATCHED THEN DELETE), y AS (MERGE INTO t USING d ON t.id = d.id WHEN MATCHED THEN UPDATE SET n = 5 RETURNING t.id) SELECT count(*) FROM y", rows: "2", t: "1:t1:5 2:t2:5", s: "9:t9"},
		cteSharedCase{name: "body_delete", query: deleted + " SELECT (SELECT max(tok) FROM d), (SELECT max(id) FROM d)", rows: "t2|2", t: "NULL"},
		cteSharedCase{name: "body_delete_reversed", query: deleted + " SELECT (SELECT max(id) FROM d), (SELECT max(tok) FROM d)", rows: "2|t2", t: "NULL"},
		cteSharedCase{name: "body_update", query: updated + " SELECT (SELECT max(tok) FROM d), (SELECT max(n) FROM d), (SELECT max(id) FROM d)", rows: "t2|21|2", t: bumped},
		cteSharedCase{name: "body_update_reversed", query: updated + " SELECT (SELECT max(id) FROM d), (SELECT max(n) FROM d), (SELECT max(tok) FROM d)", rows: "2|21|t2", t: bumped},
	)
	runCTEShared(t, cteSharedHinted(cases...))
}

func TestReferenceQueryCTESharedOutputsBoundaries(t *testing.T) {
	var cases []cteSharedCase

	for _, union := range []struct{ name, sql string }{{"union", "UNION"}, {"union_all", "UNION ALL"}} {
		r := "WITH RECURSIVE r(a, b) AS (SELECT 1, 10 " + union.sql + " SELECT a + 1, b + 10 FROM r WHERE a < 3)"
		cases = append(cases,
			cteSharedCase{name: "recursive_" + union.name, query: r + " SELECT (SELECT max(b) FROM r), (SELECT max(a) FROM r)", rows: "30|3"},
			cteSharedCase{name: "recursive_" + union.name + "_reversed", query: r + " SELECT (SELECT max(a) FROM r), (SELECT max(b) FROM r)", rows: "3|30"},
			cteSharedCase{name: "recursive_through_cte_" + union.name, query: r + ", x AS (SELECT a FROM r) SELECT max(b), (SELECT max(a) FROM x) FROM r", rows: "30|3"},
			cteSharedCase{name: "recursive_through_cte_" + union.name + "_reversed", query: r + ", x AS (SELECT b FROM r) SELECT max(a), (SELECT max(b) FROM x) FROM r", rows: "3|30"},
		)
	}

	// The CTE body reads columns of an enclosing FROM subquery, which therefore
	// must stay, or has a FROM subquery of its own.
	const lateral = "FROM (SELECT id AS a, n + 1 AS k FROM t) o, LATERAL (WITH d AS MATERIALIZED (SELECT o.k AS k, o.a AS z) "
	cases = append(cases,
		cteSharedCase{name: "correlated_scalar", query: "SELECT o.a, (WITH d AS MATERIALIZED (SELECT o.k AS k, o.m AS m) SELECT max(d.k) FROM d) FROM (SELECT id AS a, n + 1 AS k, 100 / (id - 1) AS m FROM t WHERE id > 1) o", rows: "2|21"},
		cteSharedCase{name: "correlated_lateral_scalars", query: "SELECT o.a, l.k " + lateral + "SELECT (SELECT k FROM d) AS k, (SELECT z FROM d) AS z) l", rows: "1|11;2|21"},
		cteSharedCase{name: "correlated_lateral", query: "SELECT l.k " + lateral + "SELECT k FROM d) l", rows: "11;21"},
	)
	cases = append(cases, cteSharedHinted(
		cteSharedCase{name: "from_subquery", query: "WITH d AS {hint}(SELECT q.id, q.tok, q.n FROM (SELECT id, tok, n FROM t OFFSET 0) q) SELECT (SELECT max(tok) FROM d), (SELECT max(id) FROM d), (SELECT max(n) FROM d)", rows: "t2|2|20"},
	)...)

	// PostgreSQL evaluates every output of a CTE that it does not inline.
	const (
		bad  = "(SELECT id, 1 / (id - 1) AS bad FROM t)"
		one  = " SELECT max(id) FROM d"
		both = " SELECT (SELECT max(id) FROM d), (SELECT count(*) FROM d)"
	)
	cases = append(cases,
		cteSharedCase{name: "unread_materialized_one_reader", query: "WITH d AS MATERIALIZED " + bad + one, code: "22012"},
		cteSharedCase{name: "unread_two_readers", query: "WITH d AS " + bad + both, code: "22012"},
		cteSharedCase{name: "unread_one_reader", query: "WITH d AS " + bad + one, rows: "2"},
		cteSharedCase{name: "unread_not_materialized", query: "WITH d AS NOT MATERIALIZED " + bad + both, rows: "2|2"},
	)
	runCTEShared(t, cases)
}
