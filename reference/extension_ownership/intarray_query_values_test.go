package reference_test

import (
	"database/sql"
	"fmt"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceIntarrayQueryValues(t *testing.T) {
	intarrayQueryScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		t.Run("qualified", func(t *testing.T) {
			intarrayQueryBoth(t, p, b, c, intarrayQueryScalar(b, "SELECT ARRAY[1,2] OPERATOR(ia_provider.@@) '1&2'::ia_provider.query_int AS hit", true))
			intarrayQueryBoth(t, p, b, c, intarrayQueryScalar(b, "SELECT '1'::text::ia_provider.query_int OPERATOR(ia_provider.~~) ARRAY[1,2] AS hit", true))
		})
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("SET search_path=ia_provider,public", 0))
		for _, form := range []struct {
			name, format string
			reversed     bool
		}{
			{"forward_operator", "%s @@ %s", false},
			{"reverse_operator", "%s ~~ %s", true},
			{"forward_function", "ia_provider.boolop(%s,%s)", false},
			{"reverse_function", "ia_provider.rboolop(%s,%s)", true},
		} {
			t.Run(form.name, func(t *testing.T) {
				query := func(array, query string) string {
					if form.reversed {
						array, query = query, array
					}
					return "SELECT " + fmt.Sprintf(form.format, array, query) + " AS hit"
				}
				for _, tc := range []struct {
					array, query string
					want         bool
				}{
					{"{1,2}", "1&2", true},
					{"{1,2}", "1&!2", false},
					{"{1}", "1|2&3", true},
					{"{1}", "(1|2)&3", false},
					{"{1}", "!1&2", false},
					{"{1}", "!(1&2)", true},
					{"{1,3}", "1&(2|3)", true},
					{"{1,3}", "!!1", true},
					{"{}", "1", false},
					{"{}", "!1", true},
					{"{}", "1|!2", true},
					{"[0:1][5:6]={{4,2},{1,2}}", "1&2&!3", true},
					{"{-2147483648,0,2147483647}", "-2147483648&2147483647&!(-1)", true},
					{"{-2147483648,0,2147483647}", "-1", false},
				} {
					q := query(fixture.ArrayReferenceQuote(tc.array)+"::integer[]", fixture.ArrayReferenceQuote(tc.query)+"::ia_provider.query_int")
					intarrayQueryBoth(t, p, b, c, intarrayQueryScalar(b, q, tc.want))
				}
				// One known input at a time supplies the other unknown literal's type.
				intarrayQueryBoth(t, p, b, c, intarrayQueryScalar(b, query("ARRAY[1,2]", "'1&2'"), true))
				intarrayQueryBoth(t, p, b, c, intarrayQueryScalar(b, query("'{1,2}'", "'1&!2'::ia_provider.query_int"), false))
				for _, tc := range [][2]string{
					{"NULL::integer[]", "'1'::ia_provider.query_int"},
					{"ARRAY[1]", "NULL::ia_provider.query_int"},
					{"NULL::integer[]", "NULL::ia_provider.query_int"},
					{"ARRAY[NULL]::integer[]", "NULL::ia_provider.query_int"},
				} {
					intarrayQueryBoth(t, p, b, c, intarrayQueryScalar(b, query(tc[0], tc[1]), nil))
				}

				arrayParam, queryParam := "$1", "$2"
				args := func(array, query any) []any { return []any{array, query} }
				if form.reversed {
					arrayParam, queryParam = "$2", "$1"
					args = func(array, query any) []any { return []any{query, array} }
				}
				intarrayQueryBoth(t, p, b, c, intarrayQueryScalar(b, query(arrayParam, queryParam+"::ia_provider.query_int"), true, args([]byte("{1,2}"), "1&2")...))
				intarrayQueryBoth(t, p, b, c, intarrayQueryScalar(b, query(arrayParam+"::integer[]", queryParam), false, args("{1,2}", []byte("1&!2"))...))

				q := query(arrayParam+"::integer[]", queryParam+"::ia_provider.query_int")
				intarrayQueryBoth(t, p, b, c, intarrayQueryScalar(b, q, true, args("{1,2}", "1&2")...))
				stmt, err := c.PrepareContext(p.Ctx, q)
				if err != nil {
					t.Fatal(err)
				}
				defer stmt.Close()
				held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: q}
				fixture.RunStep(t, p.Ctx, held, b.Recorder, intarrayQueryScalar(b, q, true, args([]byte("{1,2}"), []byte("1&2"))...))
				d := fixture.ControlsReferenceDiagnostic("42601", "syntax error")
				d.Context = "unnamed portal parameter " + queryParam + " = '...'"
				bad := fixture.ErrorDiagnostic(q, d, args("{1,2}", "1&&2")...)
				bad.SelectRows, bad.ErrorStage = true, "execute"
				fixture.RunStep(t, p.Ctx, held, b.Recorder, bad)
				fixture.RunStep(t, p.Ctx, held, b.Recorder, intarrayQueryScalar(b, q, false, args("{1}", "1&2")...))
				for _, arg := range [][]any{args(nil, "1"), args("{1}", nil), args(nil, nil), args("{NULL}", nil)} {
					fixture.RunStep(t, p.Ctx, held, b.Recorder, intarrayQueryScalar(b, q, nil, arg...))
				}
			})
		}
		t.Run("builtins", func(t *testing.T) {
			for _, q := range []string{
				"SELECT 'abc'::text ~~ 'a%'::text AS hit",
				"SELECT 'abc' LIKE 'a%' AS hit",
				"SELECT 'cat'::tsvector @@ 'cat'::tsquery AS hit",
			} {
				intarrayQueryBoth(t, p, b, c, intarrayQueryScalar(b, q, true))
			}
		})
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("RESET search_path", 0))
	})
}

func intarrayQueryScalar(b fixture.Backend, query string, want any, args ...any) fixture.Step {
	s := fixture.Select(query, []string{"hit"}, []string{"BOOL"}, [][]any{{want}}, args...)
	s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
		fixture.DriverBasicMetadata(t, rows, b.PG, s.Types, nil, 0)
	}
	return s
}
