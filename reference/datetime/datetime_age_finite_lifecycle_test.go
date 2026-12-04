package reference_test

import (
	"context"
	"database/sql"
	"fmt"
	"stuntgres/reference/fixture"
	"testing"
)

func datetimeAgeFiniteHeldParameters(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	q := "SELECT age($1::timestamp,$2::timestamp) AS symbolic,isfinite($3::interval) AS finite"
	stmt, err := c.PrepareContext(p.Ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close()
	x := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: q}
	for _, tc := range []struct {
		args []any
		want []any
	}{
		{[]any{"2004-06-01", "2004-04-30", "1 mon -2 days"}, []any{"1 mon 1 day", true}},
		{[]any{nil, "2004-04-30", "-infinity"}, []any{nil, false}},
		{[]any{"2004-06-01", nil, nil}, []any{nil, nil}},
	} {
		s := fixture.Select(q, []string{"symbolic", "finite"}, []string{"INTERVAL", "BOOL"}, [][]any{tc.want}, tc.args...)
		s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
			meta, err := rows.ColumnTypes()
			if err != nil {
				t.Fatal(err)
			}
			datetimeArithmeticMetadata(t, b.PG, meta)
		}
		fixture.RunStep(t, p.Ctx, x, b.Recorder, s)
	}
}

func TestReferenceDatetimeAgeFiniteMetadataPrepared(t *testing.T) {
	datetimeAgeFiniteScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		for _, tc := range []struct {
			q    string
			rows [][]any
		}{
			{"SELECT age(TIMESTAMP(0) '2004-06-01',TIMESTAMP(6) '2004-04-30'),isfinite(INTERVAL(2) '0')", [][]any{{"1 mon 1 day", true}}},
			{"SELECT age(TIMESTAMPTZ(0) '2004-06-01+00',TIMESTAMPTZ(6) '2004-04-30+00'),isfinite(INTERVAL(2) '0')", [][]any{{"1 mon 1 day", true}}},
			{"SELECT age(NULL::timestamp),isfinite(NULL::date)", [][]any{{nil, nil}}},
			{"SELECT age(NULL::timestamp),isfinite(NULL::interval) WHERE false", nil},
			{"SELECT age(NULL::timestamptz),isfinite(NULL::interval) WHERE false", nil},
		} {
			t.Run(tc.q, func(t *testing.T) {
				datetimeAgeFiniteBoth(t, p, b, c, fixture.Select(tc.q, []string{"age", "isfinite"}, []string{"INTERVAL", "BOOL"}, tc.rows))
			})
		}
		datetimeAgeFiniteHeldParameters(t, p, b, c)
		// An exact TIMESTAMP argument resolves an untyped parameter to TIMESTAMP.
		datetimeAgeFiniteBoth(t, p, b, c, fixture.Select("SELECT age(TIMESTAMP '2004-06-01',$1) AS result", []string{"result"}, []string{"INTERVAL"}, [][]any{{"1 mon 1 day"}}, "2004-04-30"))
		q := "SELECT age($1::timestamp,$2::timestamp) AS result"
		stmt, err := c.PrepareContext(p.Ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		defer stmt.Close()
		x := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: q}
		// Native retained rows survive a setting change. PostgreSQL's wire cursor
		// must be consumed before another command on the same connection.
		ctx := context.WithValue(p.Ctx, fixture.RecorderKey{}, b.Recorder)
		rows, err := x.QueryContext(ctx, q, "2004-06-01", "2004-04-30")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		meta, err := rows.ColumnTypes()
		if err != nil {
			t.Fatal(err)
		}
		datetimeArithmeticMetadata(t, b.PG, meta)
		if !b.PG {
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("SET IntervalStyle='iso_8601'", 0))
		}
		fixture.RunStep(t, p.Ctx, timezoneAdmittedRows{Executor: c, rows: rows}, b.Recorder, fixture.Select(q, []string{"result"}, []string{"INTERVAL"}, [][]any{{"1 mon 1 day"}}, "2004-06-01", "2004-04-30"))
		datetimeArithmeticMetadata(t, b.PG, meta)
		if b.PG {
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("SET IntervalStyle='iso_8601'", 0))
		}
		fixture.RunStep(t, p.Ctx, x, b.Recorder, fixture.Select(q, []string{"result"}, []string{"INTERVAL"}, [][]any{{"P1M1D"}}, "2004-06-01", "2004-04-30"))
	})
}

func TestReferenceDatetimeAgeFiniteUnaryTransaction(t *testing.T) {
	datetimeAgeFiniteScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		q := "SELECT age($1::timestamp) AS supplied,age(CURRENT_DATE::timestamp) AS midnight,age($2::timestamptz) AS zoned,age(CURRENT_DATE::timestamptz) AS zoned_midnight"
		stmt, err := c.PrepareContext(p.Ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		defer stmt.Close()
		x := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: q}
		for round := range 2 {
			t.Run(fmt.Sprintf("transaction=%d", round), func(t *testing.T) {
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("BEGIN", 0))
				defer c.ExecContext(p.Ctx, "ROLLBACK")
				for _, session := range []struct{ zone, offset string }{
					{"Pacific/Kiritimati", "+14"}, {"Pacific/Pago_Pago", "-11"}, {"UTC", "+00"},
				} {
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("SET TIME ZONE '"+session.zone+"'", 0))
					var current string
					if err := c.QueryRowContext(p.Ctx, "SELECT (transaction_timestamp() AT TIME ZONE '"+session.zone+"')::date::text").Scan(&current); err != nil {
						t.Fatal(err)
					}
					// Supply the local date and an explicit offset rather than deriving
					// the zoned input from the SQL cast whose midnight is under test.
					s := fixture.Select(q, []string{"supplied", "midnight", "zoned", "zoned_midnight"}, []string{"INTERVAL", "INTERVAL", "INTERVAL", "INTERVAL"}, [][]any{{"00:00:00", "00:00:00", "-12:00:00", "00:00:00"}}, current, current+" 12:00:00"+session.offset)
					s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
						meta, err := rows.ColumnTypes()
						if err != nil {
							t.Fatal(err)
						}
						datetimeArithmeticMetadata(t, b.PG, meta)
					}
					fixture.RunStep(t, p.Ctx, x, b.Recorder, s)
					for _, tc := range []struct{ expression, want string }{
						{"age(CURRENT_DATE::timestamp)", "00:00:00"},
						{"age((CURRENT_DATE+1)::timestamp)", "-1 days"},
						{"age(CURRENT_DATE::timestamp+INTERVAL '12 hours')", "-12:00:00"},
						{"age(TIMESTAMP '2004-06-01',TIMESTAMP '2004-04-30')", "1 mon 1 day"},
					} {
						datetimeAgeFiniteValue(t, p, b, c, tc.expression, "INTERVAL", tc.want)
					}
				}
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("COMMIT", 0))
			})
		}
	})
}

func TestReferenceDatetimeAgeFiniteZonedPlans(t *testing.T) {
	datetimeAgeFiniteScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
		const left, right = "2024-03-10 03:00:00-04", "2024-03-10 01:00:00-05"
		const literal = "age(TIMESTAMPTZ '" + left + "',TIMESTAMPTZ '" + right + "')"
		run(fixture.Exec("SET TIME ZONE 'America/New_York'", 0))
		run(fixture.Exec("SET plan_cache_mode = force_generic_plan", 0))
		run(fixture.Exec("PREPARE af_age_param(timestamptz,timestamptz) AS SELECT age($1,$2) AS result", 0))
		run(fixture.Exec("PREPARE af_age_folded AS SELECT "+literal+" AS result", 0))
		for _, session := range []struct{ zone, want string }{
			{"America/New_York", "02:00:00"}, {"UTC", "01:00:00"},
		} {
			run(fixture.Exec("SET TIME ZONE '"+session.zone+"'", 0))
			run(fixture.Select("EXECUTE af_age_param('"+left+"','"+right+"')", []string{"result"}, []string{"INTERVAL"}, [][]any{{session.want}}))
			run(fixture.Select("EXECUTE af_age_folded", []string{"result"}, []string{"INTERVAL"}, [][]any{{"02:00:00"}}))
			datetimeAgeFiniteValue(t, p, b, c, literal, "INTERVAL", session.want)
		}
		run(fixture.Exec("SET TIME ZONE 'America/New_York'", 0))
		datetimeAgeFiniteBoth(t, p, b, c, fixture.Select("SELECT pg_catalog.age(TIMESTAMPTZ '"+left+"',$1) AS result", []string{"result"}, []string{"INTERVAL"}, [][]any{{"02:00:00"}}, "2024-03-10 06:00:00+00"))
		datetimeAgeFiniteValue(t, p, b, c, "\"age\"(TIMESTAMPTZ '"+left+"',TIMESTAMP '2024-03-10 01:00:00')", "INTERVAL", "02:00:00")
		// In the repeated hour the later instant has the earlier civil clock.
		// Compare exact interval fields, not just interval equality.
		datetimeAgeFiniteValue(t, p, b, c, "age(TIMESTAMPTZ '2024-11-03 01:15:00-05',TIMESTAMPTZ '2024-11-03 01:45:00-04')", "INTERVAL", "-1 mons +29 days 23:30:00")
		datetimeAgeFiniteValue(t, p, b, c, "age(TIMESTAMPTZ '2024-11-03 01:45:00-04',TIMESTAMPTZ '2024-11-03 01:15:00-05')", "INTERVAL", "1 mon -29 days -23:30:00")
		run(fixture.Exec("DEALLOCATE af_age_param", 0))
		run(fixture.Exec("DEALLOCATE af_age_folded", 0))
	})
}
