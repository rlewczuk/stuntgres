package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceBuiltinRangeConstructors(t *testing.T) {
	rangeTypeScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn, run func(fixture.Step)) {
		run(fixture.Exec(`SET TimeZone = 'UTC'`, 0))

		for _, tc := range []struct {
			expression, typ, want string
		}{
			{`daterange('2024-01-01', '2024-01-10')`, "DATERANGE", "[2024-01-01,2024-01-10)"},
			{`daterange('2024-01-01', '2024-01-10', '[]')`, "DATERANGE", "[2024-01-01,2024-01-11)"},
			{`daterange('2024-01-01', '2024-01-01')`, "DATERANGE", "empty"},
			{`daterange(NULL, '2024-01-10')`, "DATERANGE", "(,2024-01-10)"},
			{`tsrange('2024-01-01 00:00:00', '2024-01-10 00:00:00')`, "TSRANGE", `["2024-01-01 00:00:00","2024-01-10 00:00:00")`},
			{`tsrange('2024-01-01 00:00:00', '2024-01-10 00:00:00', '()')`, "TSRANGE", `("2024-01-01 00:00:00","2024-01-10 00:00:00")`},
			{`tstzrange('2024-01-01 00:00:00 +02', '2024-01-10 00:00:00 +02')`, "TSTZRANGE", `["2023-12-31 22:00:00+00","2024-01-09 22:00:00+00")`},
			{`tstzrange('2024-01-01 00:00:00 +02', '2024-01-10 00:00:00 +02', '[]')`, "TSTZRANGE", `["2023-12-31 22:00:00+00","2024-01-09 22:00:00+00"]`},
			{`int4range(0, 10)`, "INT4RANGE", "[0,10)"},
			{`int4range(0, 10, '(]')`, "INT4RANGE", "[1,11)"},
			{`int4range(NULL, 10)`, "INT4RANGE", "(,10)"},
			{`int4range(0, NULL, '(]')`, "INT4RANGE", "[1,)"},
			{`int4range(NULL, NULL)`, "INT4RANGE", "(,)"},
			{`int4range(4, 4)`, "INT4RANGE", "empty"},
			{`int4range(4, 4, '[]')`, "INT4RANGE", "[4,5)"},
			{`int8range(0, 10)`, "INT8RANGE", "[0,10)"},
			{`int8range(0, 10, '[]')`, "INT8RANGE", "[0,11)"},
			{`numrange(0, 10)`, "NUMRANGE", "[0,10)"},
			{`numrange(1.5, 2.5, '[]')`, "NUMRANGE", "[1.5,2.5]"},
			{`pg_catalog.int4range(1, 5, '[]')`, "INT4RANGE", "[1,6)"},
			{`pg_catalog.daterange('2024-01-01', '2024-01-02')`, "DATERANGE", "[2024-01-01,2024-01-02)"},
		} {
			for _, prepared := range []bool{false, true} {
				s := rangeSelect(b, "SELECT "+tc.expression+" AS r", []string{"r"}, []string{tc.typ}, [][]any{{tc.want}}, []bool{false})
				s.Prepared = prepared
				run(s)
			}
		}

		// Held prepared statement with bound parameters including NULL endpoints.
		stmt, err := conn.PrepareContext(p.Ctx, `SELECT int4range($1::int4, $2::int4, $3::text) AS r`)
		if err != nil {
			t.Fatal(err)
		}
		defer stmt.Close()
		for _, tc := range []struct {
			lower, upper any
			flags, want  string
		}{
			{int64(0), int64(10), "(]", "[1,11)"},
			{nil, int64(10), "[)", "(,10)"},
			{int64(4), int64(4), "()", "empty"},
			{nil, nil, "[]", "(,)"},
		} {
			s := rangeSelect(b, `SELECT int4range($1::int4, $2::int4, $3::text) AS r`, []string{"r"}, []string{"INT4RANGE"}, [][]any{{tc.want}}, []bool{false})
			s.Args = []any{tc.lower, tc.upper, tc.flags}
			fixture.RunStep(t, p.Ctx, fixture.HeldStatement{Executor: conn, Statement: stmt, SQL: s.Query}, b.Recorder, s)
		}

		// Repro DDL/DML: column DEFAULT expressions and INSERT ... DEFAULT VALUES RETURNING *.
		run(fixture.Exec(`CREATE TABLE t_ranges (
			date_range daterange NOT NULL DEFAULT daterange('2024-01-01', '2024-01-10'),
			timestamp_range tsrange NOT NULL DEFAULT tsrange('2024-01-01 00:00:00', '2024-01-10 00:00:00'),
			timestampz_range tstzrange NOT NULL DEFAULT tstzrange('2024-01-01 00:00:00 +02', '2024-01-10 00:00:00 +02'),
			int4_range int4range NOT NULL DEFAULT int4range(0, 10),
			int8_range int8range NOT NULL DEFAULT int8range(0, 10),
			num_range numrange NOT NULL DEFAULT numrange(0, 10)
		)`, 0))
		run(rangeSelect(
			b,
			`INSERT INTO t_ranges DEFAULT VALUES RETURNING *`,
			[]string{"date_range", "timestamp_range", "timestampz_range", "int4_range", "int8_range", "num_range"},
			[]string{"DATERANGE", "TSRANGE", "TSTZRANGE", "INT4RANGE", "INT8RANGE", "NUMRANGE"},
			[][]any{{
				"[2024-01-01,2024-01-10)",
				`["2024-01-01 00:00:00","2024-01-10 00:00:00")`,
				`["2023-12-31 22:00:00+00","2024-01-09 22:00:00+00")`,
				"[0,10)",
				"[0,10)",
				"[0,10)",
			}},
			[]bool{false, false, false, false, false, false},
		))

		// Verify all 12 built-in range constructors in pg_proc.
		run(fixture.Select(
			`SELECT count(*) AS n FROM pg_proc
			 WHERE pronamespace = 'pg_catalog'::regnamespace
			   AND proname IN ('int4range','int8range','numrange','tsrange','tstzrange','daterange')
			   AND pronargs IN (2, 3)
			   AND NOT proisstrict
			   AND provolatile = 'i'
			   AND proparallel = 's'`,
			[]string{"n"},
			[]string{"INT8"},
			[][]any{{int64(12)}},
		))
	})
}

func TestReferenceBuiltinRangeConstructorDiagnostics(t *testing.T) {
	rangeTypeScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn, run func(fixture.Step)) {
		for _, tc := range []struct {
			name, q, code, message, hint string
			args                         []any
		}{
			{"null_flags_literal", `SELECT int4range(0, 10, NULL)`, "22000", "range constructor flags argument must not be null", "", nil},
			{"null_flags_param", `SELECT int4range(0, 10, $1::text)`, "22000", "range constructor flags argument must not be null", "", []any{nil}},
			{"invalid_flags_literal", `SELECT int4range(0, 10, 'bad')`, "42601", "invalid range bound flags", `Valid values are "[]", "[)", "(]", and "()".`, nil},
			{"invalid_flags_param", `SELECT int4range(0, 10, $1::text)`, "42601", "invalid range bound flags", `Valid values are "[]", "[)", "(]", and "()".`, []any{"bad"}},
			{"reversed_bounds_literal", `SELECT int4range(10, 5)`, "22000", "range lower bound must be less than or equal to range upper bound", "", nil},
			{"reversed_bounds_param", `SELECT int4range($1::int4, $2::int4)`, "22000", "range lower bound must be less than or equal to range upper bound", "", []any{int64(10), int64(5)}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				for _, prepared := range []bool{false, true} {
					s := fixture.ImplicitError(tc.q, fixture.Diagnostic{Code: tc.code, Message: tc.message, Hint: tc.hint}, tc.args...)
					s.Prepared, s.ErrorStage = prepared, "execute"
					fixture.RunStep(t, p.Ctx, conn, b.Recorder, s)
				}
			})
		}

		for _, tc := range []struct {
			q, signature string
			args         []any
		}{
			{`SELECT daterange()`, "daterange()", nil},
			{`SELECT int4range(1)`, "int4range(integer)", nil},
			{`SELECT int4range(1, 2, '[]', 'x')`, "int4range(integer, integer, unknown, unknown)", nil},
			{`SELECT int4range($1::text, $2::text)`, "int4range(text, text)", []any{"0", "10"}},
		} {
			for _, prepared := range []bool{false, true} {
				s := fixture.ImplicitError(tc.q, fixture.Diagnostic{
					Code:     "42883",
					Message:  "function " + tc.signature + " does not exist",
					Hint:     "No function matches the given name and argument types. You might need to add explicit type casts.",
					Position: "8",
				}, tc.args...)
				s.Prepared, s.ErrorStage = prepared, "execute"
				if prepared {
					s.ErrorStage = "prepare"
				}
				run(s)
			}
		}
	})
}
