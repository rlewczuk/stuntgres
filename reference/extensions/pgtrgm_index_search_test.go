package reference_test

import (
	"database/sql"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

const pgTrgmSearchRows = `INSERT INTO docs VALUES
	(1,'cat'),(2,'CAT'),(3,'cat cat'),(4,'dog cat'),(5,'dog'),(6,'!'),
	(7,''),(8,NULL),(9,'a'),(10,'aa'),(11,'catalog'),(12,'scatter')`

func TestReferencePgTrgmIndexSearch(t *testing.T) {
	for _, method := range []string{"GiST", "Gin"} {
		t.Run(method, func(t *testing.T) {
			pgTrgmCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, _ *[]fixture.Diagnostic) {
				run := pgTrgmRun(t, p, b, c)
				run(fixture.Exec("CREATE EXTENSION pg_trgm", 0))
				run(fixture.Exec("CREATE TABLE docs(id integer,s text,CONSTRAINT trgm_positive CHECK (id>0))", 0))
				run(fixture.Exec(pgTrgmSearchRows, 12))
				am := strings.ToLower(method)
				class := am + "_trgm_ops"
				if am == "gist" {
					class += "(siglen=1)"
					// Keep the GiST witness an index scan, not a bitmap path.
					run(fixture.Exec("SET enable_bitmapscan=off", 0))
				}
				index := "trgm_" + am
				run(fixture.Prepared(fixture.Exec("CREATE INDEX "+index+" ON docs USING "+am+" (s "+class+")", 0)))
				pgTrgmIndexPredicates(t, p, b, c, run, am, index)
				pgTrgmIndexDistances(t, p, b, c, run, am, index)
				pgTrgmIndexWrites(t, p, b, c, run)
				pgTrgmIndexEscapedLike(t, p, b, c, run, am, class)
			})
		})
	}
	t.Run("SimilarityAdmission", func(t *testing.T) {
		pgTrgmCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, _ *[]fixture.Diagnostic) {
			run := pgTrgmRun(t, p, b, c)
			run(fixture.Exec("CREATE EXTENSION pg_trgm", 0))
			run(fixture.Exec("CREATE TABLE docs(id integer,s text)", 0))
			run(fixture.Exec("INSERT INTO docs VALUES (1,'cat'),(2,NULL)", 2))
			run(fixture.Exec("CREATE INDEX trgm_gin ON docs USING gin(s gin_trgm_ops)", 0))
			run(fixture.Exec("CREATE ROLE trgm_reader", 0))
			run(fixture.Exec("GRANT USAGE ON SCHEMA public TO trgm_reader", 0))
			run(fixture.Exec("GRANT SELECT ON docs TO trgm_reader", 0))
			run(fixture.Exec("REVOKE EXECUTE ON FUNCTION similarity_op(text,text) FROM PUBLIC", 0))
			run(fixture.Exec("SET ROLE trgm_reader", 0))
			run(fixture.Exec("SET enable_seqscan=off", 0))
			// The lookup has no shared keys, but that cannot hide an error
			// from the installed scalar operator on a non-NULL row.
			denied := pgTrgmFailure("SELECT id FROM docs WHERE s % $1::text", fixture.Diagnostic{
				Code: "42501", Message: "permission denied for function similarity_op",
			}, "dog")
			run(denied)
			run(fixture.Prepared(denied))
			null := pgTrgmIndexIDs(denied.Query, nil, nil)
			run(null)
			run(fixture.Prepared(null))
			run(fixture.Exec("RESET ROLE", 0))
		})
	})
}

func pgTrgmIndexEscapedLike(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, run func(fixture.Step), am, class string) {
	t.Helper()
	run(fixture.Exec("CREATE TABLE escaped_docs(id integer,s text)", 0))
	run(fixture.Exec("INSERT INTO escaped_docs VALUES (1,'c_t'),(2,'cat')", 2))
	run(fixture.Exec("CREATE INDEX escaped_docs_i ON escaped_docs USING "+am+"(s "+class+")", 0))
	const literal = `SELECT id FROM escaped_docs WHERE s LIKE 'c\_t' ORDER BY id`
	pgTrgmIndexPath(t, p, b, c, literal, am, "escaped_docs_i", "")
	run(pgTrgmIndexIDs(literal, []int64{1}))
	for _, tc := range []struct{ query, pattern string }{
		{`SELECT id FROM escaped_docs WHERE s LIKE $1::text ORDER BY id`, `c\_t`},
		{`SELECT id FROM escaped_docs WHERE s LIKE $1::text ESCAPE '!' ORDER BY id`, "c!_t"},
	} {
		step := pgTrgmIndexIDs(tc.query, []int64{1}, tc.pattern)
		run(step)
		run(fixture.Prepared(step))
	}
}

func pgTrgmIndexIDs(q string, ids []int64, args ...any) fixture.Step {
	var rows [][]any
	for _, id := range ids {
		rows = append(rows, []any{id})
	}
	return fixture.Select(q, []string{"id"}, []string{"INT4"}, rows, args...)
}

func pgTrgmIndexHold(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, q string) func(fixture.Step) {
	t.Helper()
	stmt, err := c.PrepareContext(p.Ctx, q)
	if err != nil {
		t.Fatal("prepare indexed query:", err)
	}
	t.Cleanup(func() { stmt.Close() })
	return pgTrgmRun(t, p, b, fixture.HeldStatement{Executor: c, Statement: stmt, SQL: q})
}

func pgTrgmIndexPredicates(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, run func(fixture.Step), am, index string) {
	t.Helper()
	const prefix = "SELECT id FROM docs WHERE "
	const ordered = " ORDER BY id"
	all := []int64{1, 2, 3, 4, 5, 6, 7, 9, 10, 11, 12}
	// The no-key fallback, extractable restriction and equality recheck must
	// exercise the selected method, not just return the same scalar answers.
	run(pgTrgmIndexIDs(prefix+"s % 'cat'"+ordered, []int64{1, 2, 3, 4, 11}))
	run(fixture.Exec("SET enable_seqscan=off", 0))
	for _, query := range []string{"s LIKE '%cat%'", "s LIKE '%'", "s = 'cat'"} {
		pgTrgmIndexPath(t, p, b, c, prefix+query+ordered, am, index, "")
	}
	for _, tc := range []struct {
		predicate string
		arg       any
		ids       []int64
	}{
		{"s % $1::text", "cat", []int64{1, 2, 3, 4, 11}},
		{"s %> $1::text", "cat", []int64{1, 2, 3, 4, 11}},
		{"s %>> $1::text", "cat", []int64{1, 2, 3, 4}},
		{"s % $1::text", "", nil},
		{"s = $1::text", "cat", []int64{1}}, // CAT, cat cat and dog cat share all query keys.
		{"s = $1::text", "", []int64{7}},
		{"s = $1::text", nil, nil},
		{"s LIKE $1::text", "%cat%", []int64{1, 3, 4, 11, 12}},
		{"s ILIKE $1::text", "%cat%", []int64{1, 2, 3, 4, 11, 12}},
		{"s ~ $1::text", "^cat$", []int64{1}},
		{"s ~* $1::text", "^cat$", []int64{1, 2}},
		{"s LIKE $1::text", "%", all},
		{"s LIKE $1::text", "%_%", []int64{1, 2, 3, 4, 5, 6, 9, 10, 11, 12}},
		{"s LIKE $1::text ESCAPE '!'", "cat!_%", nil},
		{"s LIKE $1::text ESCAPE '!'", "cat_%", []int64{3, 11}},
		{"s ILIKE $1::text", "%A%", []int64{1, 2, 3, 4, 9, 10, 11, 12}},
		{"s ~ $1::text", "^.$", []int64{6, 9}},
		{"s ~ $1::text", "^(cat|dog)$", []int64{1, 5}},
	} {
		q := pgTrgmIndexIDs(prefix+tc.predicate+ordered, tc.ids, tc.arg)
		run(q)
		run(fixture.Prepared(q))
	}
	const nullable = `SELECT s=$1::text AS eq,s LIKE $1::text AS pattern,s ~ $1::text AS regex,
		s % $1::text AS similarity,s <-> $1::text AS distance FROM docs WHERE id=$2::integer`
	for _, args := range [][]any{{nil, int64(1)}, {"cat", int64(8)}, {"[", int64(8)}} {
		q := pgTrgmSelect(b, nullable, []string{"eq", "pattern", "regex", "similarity", "distance"}, []string{"BOOL", "BOOL", "BOOL", "BOOL", "FLOAT4"},
			[][]any{{nil, nil, nil, nil, nil}}, args...)
		run(q)
		run(fixture.Prepared(q))
	}
	badRegex := pgTrgmFailure(prefix+"s ~ $1::text"+ordered, fixture.Diagnostic{Code: "2201B", Message: "invalid regular expression: brackets [] not balanced"}, "[")
	run(badRegex)
	run(fixture.Prepared(badRegex))

	// A prepared probe must not bake in its cutoff, or borrow another
	// similarity operator's setting. catalog scores 1/3, 3/4 and 1/3.
	for _, tc := range []struct {
		operator, setting, cutoff string
		before, after             []int64
	}{
		{"%", pgTrgmSettings[0].name, "0.5", []int64{1, 2, 3, 4, 11}, []int64{1, 2, 3, 4}},
		{"%>", pgTrgmSettings[1].name, "0.8", []int64{1, 2, 3, 4, 11}, []int64{1, 2, 3, 4}},
		{"%>>", pgTrgmSettings[2].name, "0.3", []int64{1, 2, 3, 4}, []int64{1, 2, 3, 4, 11}},
	} {
		q := prefix + "s " + tc.operator + " $1::text" + ordered
		held := pgTrgmIndexHold(t, p, b, c, q)
		held(pgTrgmIndexIDs(q, tc.before, "cat"))
		run(fixture.Exec("SET "+tc.setting+"='"+tc.cutoff+"'", 0))
		held(pgTrgmIndexIDs(q, tc.after, "cat"))
		held(pgTrgmIndexIDs(q, nil, nil))
		run(fixture.Exec("RESET "+tc.setting, 0))
		held(pgTrgmIndexIDs(q, tc.before, "cat"))
	}

	// Explicitly disable the active access method: the scalar answer survives.
	run(fixture.Exec("SET enable_seqscan=on", 0))
	for _, setting := range []string{"enable_indexscan", "enable_bitmapscan"} {
		if (am == "gin" && setting == "enable_indexscan") || (am == "gist" && setting == "enable_bitmapscan") {
			continue
		}
		run(fixture.Exec("SET "+setting+"=off", 0))
		pgTrgmIndexPlan(t, p, c, prefix+"s = 'cat'"+ordered, nil, []string{index})
		run(pgTrgmIndexIDs(prefix+"s = 'cat'"+ordered, []int64{1}))
		run(fixture.Exec("SET "+setting+"=on", 0))
	}
	// PostgreSQL's physical GIN candidate pruning at cutoff zero does not
	// preserve the scalar result. Prove scalar truth without forcing that path.
	run(fixture.Exec("SET pg_trgm.similarity_threshold='0'", 0))
	q := `SELECT id FROM (SELECT id,s % $1::text AS matches FROM docs OFFSET 0) AS scalar WHERE matches ORDER BY id`
	run(pgTrgmIndexIDs(q, all, "cat"))
	run(fixture.Prepared(pgTrgmIndexIDs(q, all, "")))
	run(fixture.Exec("RESET pg_trgm.similarity_threshold", 0))
	run(fixture.Exec("SET enable_seqscan=off", 0))
}

func pgTrgmIndexPath(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, query, method, index, distance string) {
	t.Helper()
	if distance == "" {
		label := "GIN Trigram Candidates"
		if method == "gist" {
			label = "GiST Trigram Candidates"
		}
		if b.PG {
			label = "Bitmap Index Scan on " + index
			if method == "gist" {
				label = "Index Scan using " + index
			}
		}
		pgTrgmIndexPlan(t, p, c, query, []string{label, index}, nil)
		return
	}
	if method == "gin" {
		pgTrgmIndexPlan(t, p, c, query, []string{"Sort"}, []string{index, "GiST Trigram Order"})
		return
	}
	want := []string{"GiST Trigram Order", index}
	if b.PG {
		want = []string{"Index Scan using " + index, "Order By:", distance}
	}
	pgTrgmIndexPlan(t, p, c, query, want, nil)
}

func pgTrgmIndexPlan(t *testing.T, p *fixture.Pair, c *sql.Conn, query string, want, reject []string) {
	t.Helper()
	rows, err := c.QueryContext(p.Ctx, "EXPLAIN (COSTS OFF) "+query)
	if err != nil {
		t.Fatal("explain:", err)
	}
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(line)
		plan.WriteByte('\n')
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, fragment := range want {
		if !strings.Contains(plan.String(), fragment) {
			t.Fatalf("%s missing %q:\n%s", query, fragment, plan.String())
		}
	}
	for _, fragment := range reject {
		if strings.Contains(plan.String(), fragment) {
			t.Fatalf("%s unexpectedly contains %q:\n%s", query, fragment, plan.String())
		}
	}
}

func pgTrgmIndexDistances(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, run func(fixture.Step), am, index string) {
	t.Helper()
	for _, tc := range []struct {
		op, reverse string
		second      float32
	}{
		{"<->", "<->", .75}, {"<->>", "<<->", .5}, {"<->>>", "<<<->", .75},
	} {
		// The top two distances for "a" are distinct, so execute the same
		// primary-only shape the planner witness actually selects.
		for _, order := range []string{"s " + tc.op + " 'a'", "'a' " + tc.reverse + " s"} {
			q := "SELECT id FROM docs ORDER BY " + order + " LIMIT 2"
			pgTrgmIndexPath(t, p, b, c, q, am, index, tc.op+" ")
			run(pgTrgmIndexIDs(q, []int64{9, 10}))
		}
		run(fixture.Prepared(pgTrgmIndexIDs("SELECT id FROM docs ORDER BY s "+tc.op+" $1::text LIMIT 2", []int64{9, 10}, "a")))
		q := "SELECT id,s " + tc.op + " $1::text AS d FROM docs WHERE id BETWEEN 6 AND 10 ORDER BY d NULLS LAST,id"
		values := [][]any{{int64(9), float64(0)}, {int64(10), pgTrgmFloat(b.PG, tc.second)}, {int64(6), float64(1)}, {int64(7), float64(1)}, {int64(8), nil}}
		run(fixture.Select(q, []string{"id", "d"}, []string{"INT4", "FLOAT4"}, values, "a"))
		run(fixture.Prepared(fixture.Select(q+" LIMIT 3", []string{"id", "d"}, []string{"INT4", "FLOAT4"}, values[:3], "a")))
	}
	check := fixture.Select("SELECT id,s <-> $1::text AS d FROM docs ORDER BY d NULLS LAST,id LIMIT 3",
		[]string{"id", "d"}, []string{"INT4", "FLOAT4"}, [][]any{{int64(1), float64(0)}, {int64(2), float64(0)}, {int64(3), float64(0)}}, "cat")
	run(check)
	run(fixture.Prepared(check))
	if am == "gist" {
		held := pgTrgmIndexHold(t, p, b, c, check.Query)
		held(check)
		run(fixture.Exec("DROP INDEX "+index, 0))
		run(fixture.Exec("CREATE INDEX trgm_gist_long ON docs USING gist (s gist_trgm_ops(siglen=2024))", 0))
		pgTrgmIndexPath(t, p, b, c, "SELECT id FROM docs ORDER BY s <-> 'cat' LIMIT 3", am, "trgm_gist_long", "<-> ")
		held(check)
		for _, tc := range []struct {
			op     string
			second float32
		}{{"<->", .75}, {"<->>", .5}, {"<->>>", .75}} {
			run(fixture.Prepared(fixture.Select("SELECT id,s "+tc.op+" $1::text AS d FROM docs WHERE id BETWEEN 6 AND 10 ORDER BY d NULLS LAST,id",
				[]string{"id", "d"}, []string{"INT4", "FLOAT4"}, [][]any{{int64(9), float64(0)}, {int64(10), pgTrgmFloat(b.PG, tc.second)}, {int64(6), float64(1)}, {int64(7), float64(1)}, {int64(8), nil}}, "a")))
		}
	}
	run(fixture.Exec("INSERT INTO docs VALUES(15,'two words')", 1))
	asym := pgTrgmSelect(b, `SELECT s <-> $1::text AS ordinary,s <->> $1::text AS word,$1::text <->> s AS reverse_word,
		s <->>> $1::text AS strict,$1::text <->>> s AS reverse_strict FROM docs WHERE id=15`,
		[]string{"ordinary", "word", "reverse_word", "strict", "reverse_strict"}, []string{"FLOAT4", "FLOAT4", "FLOAT4", "FLOAT4", "FLOAT4"},
		[][]any{pgTrgmDistanceValues(b)}, "word")
	run(asym)
	run(fixture.Prepared(asym))
}

func pgTrgmIndexWrites(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, run func(fixture.Step)) {
	t.Helper()
	const q = "SELECT id FROM docs WHERE s=$1::text ORDER BY id"
	held := pgTrgmIndexHold(t, p, b, c, q)
	check := func(ids ...int64) { held(pgTrgmIndexIDs(q, ids, "cat")) }
	check(1)
	run(fixture.Exec("INSERT INTO docs VALUES(13,'cat')", 1))
	check(1, 13)
	run(fixture.Exec("UPDATE docs SET s='dog' WHERE id=1", 1))
	check(13)
	run(fixture.Exec("DELETE FROM docs WHERE id=13", 1))
	check()
	held(pgTrgmIndexIDs(q, []int64{1, 5}, "dog"))
	run(fixture.Exec("INSERT INTO docs VALUES(14,'cat')", 1))
	check(14)
	badWrite := fixture.ImplicitError("INSERT INTO docs VALUES(16,'cat'),(-1,'cat')", fixture.Diagnostic{
		Code: "23514", Message: `new row for relation "docs" violates check constraint "trgm_positive"`,
		Detail: "Failing row contains (-1, cat).", Schema: "public", Table: "docs", Constraint: "trgm_positive",
	})
	run(badWrite)
	check(14)
	run(fixture.Exec("BEGIN", 0))
	run(fixture.Exec("INSERT INTO docs VALUES(16,'cat')", 1))
	run(fixture.Exec("SAVEPOINT s", 0))
	run(fixture.Exec("UPDATE docs SET s='dog' WHERE id=14", 1))
	run(fixture.Prepared(fixture.ImplicitError("INSERT INTO docs VALUES(17,'cat'),(-1,'cat')", *badWrite.Diagnostic)))
	run(fixture.Exec("ROLLBACK TO s", 0))
	check(14, 16)
	run(fixture.Exec("COMMIT", 0))
	check(14, 16)
}
