package reference_test

import (
	"database/sql"
	"stuntgres/reference/fixture"
	"testing"
)

const datetimeAgeFiniteMissingHint = "No function matches the given name and argument types. You might need to add explicit type casts."
const datetimeAgeFiniteAmbiguousHint = "Could not choose a best candidate function. You might need to add explicit type casts."

func TestReferenceDatetimeAgeFiniteResolutionDiagnostics(t *testing.T) {
	datetimeAgeFiniteScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		for _, tc := range []struct {
			q, signature string
			position     int
		}{
			{"SELECT age()", "age()", 8}, {"SELECT age(1)", "age(integer)", 8},
			{"SELECT age(TIMESTAMP '2000-01-01',TIMESTAMP '2000-01-01',TIMESTAMP '2000-01-01')", "age(timestamp without time zone, timestamp without time zone, timestamp without time zone)", 8},
			{"SELECT isfinite()", "isfinite()", 8}, {"SELECT isfinite(1)", "isfinite(integer)", 8},
			{"SELECT isfinite('infinity'::text)", "isfinite(text)", 8},
			{"SELECT isfinite(DATE '2000-01-01',DATE '2000-01-01')", "isfinite(date, date)", 8},
			{"SELECT isfinite(TIMETZ '12:00+00')", "isfinite(time with time zone)", 8},
			{"/*é*/ SELECT age(1)", "age(integer)", 14},
			{"SELECT pg_catalog.age(1)", "pg_catalog.age(integer)", 8},
			{"SELECT \"AGE\"(TIMESTAMP '2000-01-01')", "AGE(timestamp without time zone)", 8},
		} {
			t.Run(tc.q, func(t *testing.T) {
				datetimeAgeFiniteFailure(t, p, b, c, tc.q, "42883", "function "+tc.signature+" does not exist", datetimeAgeFiniteMissingHint, tc.position)
			})
		}
		for _, name := range []string{"age", "isfinite"} {
			for _, argument := range []string{"NULL", "'infinity'", "$1"} {
				q := "SELECT " + name + "(" + argument + ")"
				t.Run(q, func(t *testing.T) {
					var args []any
					if argument == "$1" {
						args = []any{nil}
					}
					datetimeAgeFiniteFailure(t, p, b, c, q, "42725", "function "+name+"(unknown) is not unique", datetimeAgeFiniteAmbiguousHint, 8, args...)
				})
			}
		}
		for _, expression := range []string{
			"age(TIMESTAMP '2004-06-01','2004-04-30')", "age('2004-06-01',TIMESTAMP '2004-04-30')",
			"age(TIMESTAMP '2004-06-01',DATE '2004-04-30')", "age(DATE '2004-06-01',TIMESTAMP '2004-04-30')",
			"pg_catalog.age(TIMESTAMP '2004-06-01',TIMESTAMP '2004-04-30')", "\"age\"(TIMESTAMP '2004-06-01',TIMESTAMP '2004-04-30')",
			"age('2004-06-01','2004-04-30')", "age(DATE '2004-06-01',DATE '2004-04-30')", "age(DATE '2004-06-01','2004-04-30')",
			"age(TIMESTAMPTZ '2004-06-01+00',TIMESTAMP '2004-04-30')", "age(TIMESTAMP '2004-06-01',TIMESTAMPTZ '2004-04-30+00')",
		} {
			t.Run(expression, func(t *testing.T) { datetimeAgeFiniteValue(t, p, b, c, expression, "INTERVAL", "1 mon 1 day") })
		}
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("CREATE DOMAIN af_timestamp AS timestamp", 0))
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("CREATE DOMAIN af_interval AS interval", 0))
		datetimeAgeFiniteValue(t, p, b, c, "age('2004-06-01'::af_timestamp,TIMESTAMP '2004-04-30')", "INTERVAL", "1 mon 1 day")
		datetimeAgeFiniteValue(t, p, b, c, "isfinite('0'::af_interval)", "BOOL", true)
		datetimeAgeFiniteValue(t, p, b, c, "age(NULL,NULL)", "INTERVAL", nil)
		datetimeAgeFiniteValue(t, p, b, c, "age(CURRENT_DATE)", "INTERVAL", "00:00:00")
		for _, tc := range []struct {
			expression, boundary string
			want                 any
			typ                  string
		}{
			{"isfinite(TIMESTAMPTZ 'infinity')", "isfinite with time zone is unsupported", false, "BOOL"},
			{"isfinite(TIME '12:00')", "time to interval conversion is unsupported", true, "BOOL"},
		} {
			t.Run(tc.expression, func(t *testing.T) {
				if b.PG {
					datetimeAgeFiniteValue(t, p, b, c, tc.expression, tc.typ, tc.want)
				} else {
					datetimeAgeFiniteFailure(t, p, b, c, "SELECT "+tc.expression, "0A000", tc.boundary, "", 8)
				}
			})
		}
		datetimeAgeFiniteValue(t, p, b, c, "age('0'::xid)", "INT4", int64(2147483647))
		datetimeAgeFiniteValue(t, p, b, c, "age(NULL::xid)", "INT4", nil)

		t.Run("zoned_range", func(t *testing.T) {
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("SET TIME ZONE INTERVAL '+01:00' HOUR TO MINUTE", 0))
			datetimeAgeFiniteFailure(t, p, b, c, "SELECT age(DATE '4714-11-24 BC',TIMESTAMPTZ '2000-01-01+00')", "22008", "date out of range for timestamp", "", 0)
			datetimeAgeFiniteFailure(t, p, b, c, "SELECT age(TIMESTAMP '4714-11-24 BC',TIMESTAMPTZ '2000-01-01+00')", "22008", "timestamp out of range", "", 0)
			// Civil projection can cross the unzoned upper limit without
			// invalidating either of the two original instants.
			datetimeAgeFiniteValue(t, p, b, c, "age(TIMESTAMPTZ '294276-12-31 23:59:59.999999+00',TIMESTAMPTZ '294276-12-31 23:59:59.999998+00')", "INTERVAL", "00:00:00.000001")
		})
	})
}
