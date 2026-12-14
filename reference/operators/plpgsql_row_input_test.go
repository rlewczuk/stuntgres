package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferencePLpgSQLRowInput(t *testing.T) {
	plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		userOperatorExec(t, p, b, c,
			`CREATE TABLE "RateLimit" ("limitValue" integer)`,
			`CREATE OR REPLACE FUNCTION get_refill_value(rate_limit "RateLimit")
RETURNS integer AS $$
BEGIN
 RETURN rate_limit."limitValue";
END;
$$ LANGUAGE plpgsql;`)
		step := fixture.Select(`SELECT get_refill_value(ROW(17)::"RateLimit");`,
			[]string{"get_refill_value"}, []string{"INT4"}, [][]any{{int64(17)}})
		fixture.RunStep(t, p.Ctx, c, b.Recorder, step)
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Prepared(step))
	})
}

func TestReferencePLpgSQLRowInputRefill(t *testing.T) {
	plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		userOperatorExec(t, p, b, c,
			`CREATE TABLE "RateLimit" (
	"tenantId" UUID NOT NULL,
	"key" TEXT NOT NULL,
	"limitValue" INTEGER NOT NULL,
	"value" INTEGER NOT NULL,
	"window" TEXT NOT NULL,
	"lastRefill" TIMESTAMP(3) NOT NULL DEFAULT CURRENT_TIMESTAMP
)`,
			`CREATE FUNCTION get_refill_value(rate_limit "RateLimit")
RETURNS INTEGER AS $$BEGIN RETURN 0; END;$$ LANGUAGE plpgsql;`,
			`CREATE OR REPLACE FUNCTION get_refill_value(rate_limit "RateLimit")
RETURNS INTEGER AS $$
DECLARE
    refill_amount INTEGER;
BEGIN
    IF NOW() - rate_limit."lastRefill" >= rate_limit."window"::INTERVAL THEN
        refill_amount := rate_limit."limitValue";
    ELSE
        refill_amount := rate_limit."value";
    END IF;
    RETURN refill_amount;
END;
$$ LANGUAGE plpgsql;`)

		const query = `SELECT get_refill_value(ROW(
	'00000000-0000-0000-0000-000000000001'::uuid, 'jobs'::text,
	$1::integer, $2::integer, $3::text, $4::timestamp
)::"RateLimit") AS v`
		stmt, err := c.PrepareContext(p.Ctx, query)
		if err != nil {
			t.Fatal(err)
		}
		defer stmt.Close()
		held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: query}
		for _, tc := range []struct {
			limit, current, want int64
			window, lastRefill   string
		}{
			{17, 3, 17, "1 day", "2000-01-01 00:00:00"},
			{29, 11, 11, "2 days", "2100-01-01 00:00:00"},
			{37, 5, 5, "200 years", "2000-01-01 00:00:00"},
		} {
			step := fixture.Select(query, []string{"v"}, []string{"INT4"}, [][]any{{tc.want}},
				tc.limit, tc.current, tc.window, tc.lastRefill)
			fixture.RunStep(t, p.Ctx, c, b.Recorder, step)
			fixture.RunStep(t, p.Ctx, held, b.Recorder, step)
		}
		userOperatorError(t, p, b, c, "SELECT get_refill_value(17)", "42883",
			"function get_refill_value(integer) does not exist", "", parametersNoMatchHint, "8", true)
	})
}
