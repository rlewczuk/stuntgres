package reference_test

import (
	"database/sql"
	"slices"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceIntarrayGINValues(t *testing.T) {
	fixture.SchemaReferenceCleanup(t, "ia_gin_values")
	intarrayGINScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		run := intarrayGINRun(t, p, b, c)
		run(fixture.Exec("CREATE SCHEMA ia_gin_values", 0))
		run(fixture.Exec("CREATE EXTENSION intarray SCHEMA ia_gin_values VERSION '1.5'", 0))
		run(fixture.Exec("SET search_path=ia_gin_values,public", 0))
		defer c.ExecContext(p.Ctx, "RESET search_path")
		run(fixture.Exec("CREATE TABLE public.ia_gin_rows(id integer NOT NULL CONSTRAINT ia_gin_rows_pk PRIMARY KEY,a integer[])", 0))
		run(fixture.Exec(`INSERT INTO public.ia_gin_rows VALUES (1,'{1,2,2}'),(2,'{2,3}'),(3,'{}'),(4,NULL),
			(5,'{1}'),(6,'{1,2}'),(7,'{2,1}'),(8,'[0:1]={1,2}')`, 8))

		const projection = "SELECT id,a OPERATOR(ia_gin_values.@@) $1::ia_gin_values.query_int AS hit FROM public.ia_gin_rows ORDER BY id"
		const not = "SELECT id FROM public.ia_gin_rows WHERE a @@ $1::query_int ORDER BY id"
		const qualified = "SELECT id FROM public.ia_gin_rows WHERE a OPERATOR(ia_gin_values.@@) $1::ia_gin_values.query_int ORDER BY id"
		const overlap = "SELECT id FROM public.ia_gin_rows WHERE a OPERATOR(ia_gin_values.&&) $1::integer[] ORDER BY id"
		const contains = "SELECT id FROM public.ia_gin_rows WHERE a @> $1::integer[] ORDER BY id"
		const contained = "SELECT id FROM public.ia_gin_rows WHERE a <@ $1::integer[] ORDER BY id"
		const equal = "SELECT id FROM public.ia_gin_rows WHERE a = $1::integer[] ORDER BY id"
		nulls := make([][]any, 8)
		for i := range nulls {
			nulls[i] = []any{int64(i + 1), nil}
		}
		steps := []fixture.Step{
			intarrayGINProjection(b, projection, [][]any{{int64(1), false}, {int64(2), false}, {int64(3), true}, {int64(4), nil},
				{int64(5), true}, {int64(6), false}, {int64(7), false}, {int64(8), false}}, "!2"),
			intarrayGINProjection(b, projection, nulls, nil),
			intarrayGINIDs(b, not, []int64{3, 5}, "!2"),
			intarrayGINIDs(b, qualified, []int64{2, 5}, "1&!2|3"),
			intarrayGINIDs(b, qualified, nil, nil),
			intarrayGINIDs(b, overlap, []int64{1, 2, 6, 7, 8}, "{2}"),
			intarrayGINIDs(b, overlap, nil, "{}"),
			intarrayGINIDs(b, contains, []int64{1, 2, 3, 5, 6, 7, 8}, "{}"),
			intarrayGINIDs(b, contained, []int64{3}, "{}"),
			intarrayGINIDs(b, contained, []int64{3, 5}, "{1}"),
			intarrayGINIDs(b, equal, []int64{6}, "{1,2}"),
			intarrayGINIDs(b, equal, []int64{3}, "{}"),
		}
		held := make(map[string]fixture.HeldStatement)
		for _, step := range steps {
			if _, ok := held[step.Query]; !ok {
				h := intarrayGINHold(t, p, c, step.Query)
				defer h.Statement.Close()
				held[step.Query] = h
			}
		}
		check := func() {
			for _, step := range steps {
				run(step)
				run(fixture.Prepared(step))
				intarrayGINRun(t, p, b, held[step.Query])(step)
			}
		}
		check()
		run(fixture.Exec("CREATE INDEX ia_gin_rows_i ON public.ia_gin_rows USING gin(a ia_gin_values.gin__int_ops)", 0))
		run(intarrayGINClass("public.ia_gin_rows_i", "public.ia_gin_rows", "ia_gin_values"))
		check()

		d := fixture.ControlsReferenceDiagnostic("42601", "syntax error")
		badLiteral := "SELECT id FROM public.ia_gin_rows WHERE a @@ ''::query_int ORDER BY id"
		d.Position = fixture.Position(strings.Index(badLiteral, "''") + 1)
		bad := intarrayGINQueryError(badLiteral, d)
		run(bad)
		bad.ErrorStage = "prepare"
		run(fixture.Prepared(bad))
		d.Position, d.Context = "", "unnamed portal parameter $1 = '...'"
		bad = intarrayGINQueryError(not, d, "1&&2")
		run(bad)
		run(fixture.Prepared(bad))
		intarrayGINRun(t, p, b, held[not])(bad)

		intarrayGINDML(t, p, b, c, held[not])
		intarrayGINNullElements(t, p, b, c)
	})
}

func intarrayGINProjection(b fixture.Backend, q string, rows [][]any, args ...any) fixture.Step {
	s := fixture.Select(q, []string{"id", "hit"}, []string{"INT4", "BOOL"}, rows, args...)
	s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
		fixture.DriverBasicMetadata(t, rows, b.PG, s.Types, []bool{false, false}, 1)
	}
	return s
}

func intarrayGINQueryError(q string, d fixture.Diagnostic, args ...any) fixture.Step {
	s := fixture.ErrorDiagnostic(q, d, args...)
	s.SelectRows, s.ErrorStage = true, "execute"
	return s
}

func intarrayGINArrays(b fixture.Backend, q string, want [][]any) fixture.Step {
	types := []string{"INT4", "_INT4"}
	return fixture.ArrayReferenceSelect(q, []string{"id", "a"}, types, types, want, b.PG)
}

func intarrayGINDML(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, held fixture.HeldStatement) {
	t.Helper()
	run := intarrayGINRun(t, p, b, c)
	hold := intarrayGINRun(t, p, b, held)
	run(fixture.Exec("UPDATE public.ia_gin_rows SET a='{2}' WHERE id=5", 1))
	run(fixture.Exec("DELETE FROM public.ia_gin_rows WHERE id=2", 1))
	run(fixture.Prepared(fixture.Exec("INSERT INTO public.ia_gin_rows VALUES(9,$1::integer[])", 1, "{1,1}")))
	want := intarrayGINIDs(b, held.SQL, []int64{3, 9}, "!2")
	hold(want)
	rows := intarrayGINArrays(b, "SELECT id,a FROM public.ia_gin_rows ORDER BY id", [][]any{
		{int64(1), "{1,2,2}"}, {int64(3), "{}"}, {int64(4), nil}, {int64(5), "{2}"},
		{int64(6), "{1,2}"}, {int64(7), "{2,1}"}, {int64(8), "[0:1]={1,2}"}, {int64(9), "{1,1}"},
	})
	run(rows)

	tx, err := c.BeginTx(p.Ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	inTx := intarrayGINRun(t, p, b, tx)
	inTx(fixture.Exec("UPDATE public.ia_gin_rows SET a='{2,2}' WHERE id=9", 1))
	inTx(intarrayGINIDs(b, held.SQL, []int64{3}, "!2"))
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	hold(want)
	run(rows)

	d := fixture.ControlsReferenceDiagnostic("23505", `duplicate key value violates unique constraint "ia_gin_rows_pk"`)
	d.Detail, d.Schema, d.Table, d.Constraint = "Key (id)=(5) already exists.", "public", "ia_gin_rows", "ia_gin_rows_pk"
	bad := fixture.ErrorDiagnostic("INSERT INTO public.ia_gin_rows VALUES(10,$1::integer[]),(5,$2::integer[])", d, "{1,1}", "{3}")
	bad.ErrorStage = "execute"
	for _, step := range []fixture.Step{bad, fixture.Prepared(bad)} {
		run(step)
		hold(want)
		run(rows)
	}
	run(fixture.Exec("REINDEX INDEX public.ia_gin_rows_i", 0))
	hold(want)
	run(rows)
}

func intarrayGINNullElements(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	run := intarrayGINRun(t, p, b, c)
	run(fixture.Exec("CREATE TABLE public.ia_gin_null(id integer NOT NULL,a integer[])", 0))
	run(fixture.Exec("INSERT INTO public.ia_gin_null VALUES(1,'{2}'),(2,'{1}'),(3,'{}'),(4,NULL),(5,'{9,2}')", 5))
	run(fixture.Exec("CREATE INDEX ia_gin_null_i ON public.ia_gin_null USING gin(a ia_gin_values.gin__int_ops)", 0))
	run(fixture.Exec("INSERT INTO public.ia_gin_null VALUES(8,'{8}'),(9,'{NULL,2}')", 2))
	run(fixture.Exec("UPDATE public.ia_gin_null SET a='{NULL}' WHERE id=2", 1))
	read := intarrayGINArrays(b, "SELECT id,a FROM public.ia_gin_null ORDER BY id", [][]any{
		{int64(1), "{2}"}, {int64(2), "{NULL}"}, {int64(3), "{}"}, {int64(4), nil},
		{int64(5), "{9,2}"}, {int64(8), "{8}"}, {int64(9), "{NULL,2}"},
	})
	run(read)
	const boolProjection = "SELECT id,a OPERATOR(ia_gin_values.@@) $1::ia_gin_values.query_int AS hit FROM public.ia_gin_null WHERE id=9"
	const overlapProjection = "SELECT id,a OPERATOR(ia_gin_values.&&) $1::integer[] AS hit FROM public.ia_gin_null WHERE id=9"
	const equalityProjection = "SELECT id,a = $1::integer[] AS hit FROM public.ia_gin_null WHERE id=9"
	d := fixture.ControlsReferenceDiagnostic("22004", "array must not contain nulls")
	for _, step := range []fixture.Step{
		intarrayGINQueryError(boolProjection, d, "2"),
		intarrayGINQueryError(overlapProjection, d, "{2}"),
		intarrayGINProjection(b, boolProjection, [][]any{{int64(9), nil}}, nil),
		intarrayGINProjection(b, overlapProjection, [][]any{{int64(9), nil}}, nil),
		intarrayGINProjection(b, strings.Replace(overlapProjection, "id=9", "id=4", 1), [][]any{{int64(4), nil}}, "{NULL}"),
		intarrayGINProjection(b, equalityProjection, [][]any{{int64(9), true}}, "{NULL,2}"),
	} {
		run(step)
		run(fixture.Prepared(step))
	}
	if b.PG {
		t.Run("oracle_bitmap_path", func(t *testing.T) { intarrayGINOraclePath(t, p, b, c) })
	}
	run(fixture.Exec("CREATE INDEX ia_gin_null_rebuilt ON public.ia_gin_null USING gin(a ia_gin_values.gin__int_ops)", 0))
	run(intarrayGINClass("public.ia_gin_null_rebuilt", "public.ia_gin_null", "ia_gin_values"))
	run(fixture.Prepared(read))
}

// The shared projection checks the scalar executor, not GIN. This phase proves
// PostgreSQL's bitmap behavior only; TestIntarrayGINProbes owns the corresponding
// typed native extraction and consistency checks against real postings.
func intarrayGINOraclePath(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	run := intarrayGINRun(t, p, b, c)
	run(fixture.Exec("SET enable_seqscan=off", 0))
	defer c.ExecContext(p.Ctx, "RESET enable_seqscan")
	const from = " FROM public.ia_gin_null WHERE "
	const not = "a @@ '!2'::query_int"
	const equal = "a = '{NULL}'::integer[]"
	for _, pred := range []string{not, "a = '{2}'::integer[]"} {
		rows, err := c.QueryContext(p.Ctx, "EXPLAIN (COSTS OFF) SELECT id"+from+pred)
		if err != nil {
			t.Fatal(err)
		}
		var plan []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			plan = append(plan, line)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		rows.Close()
		if !slices.ContainsFunc(plan, func(line string) bool { return strings.Contains(line, "Bitmap Index Scan on ia_gin_null_i") }) {
			t.Fatalf("predicate %s did not use the installed PostgreSQL GIN index: %v", pred, plan)
		}
	}
	for _, witness := range []struct {
		pred string
		ids  []int64
	}{
		{not, []int64{2, 3, 8}},
		{"a @@ '2'::query_int", []int64{1, 5, 9}},
		{"a && '{2}'::integer[]", []int64{1, 5, 9}},
		{"a @> '{}'::integer[]", []int64{1, 2, 3, 5, 8, 9}},
		{"a <@ '{}'::integer[]", []int64{3}},
		{"a = '{}'::integer[]", []int64{3}},
		{"a = '{2}'::integer[]", []int64{1}},
	} {
		run(intarrayGINIDs(b, "SELECT id"+from+witness.pred+" ORDER BY id", witness.ids))
	}
	d := fixture.ControlsReferenceDiagnostic("22004", "array must not contain nulls")
	// The aggregate cannot emit a row before a lossy recheck of the bad item.
	for _, pred := range []string{"a <@ '{2}'::integer[]", "a && '{NULL}'::integer[]", "a @> '{NULL}'::integer[]", "a <@ '{NULL}'::integer[]", equal} {
		run(intarrayGINQueryError("SELECT count(*)"+from+pred, d))
	}
}
