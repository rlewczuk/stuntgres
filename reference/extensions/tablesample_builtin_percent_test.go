package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceTablesampleBuiltinPercent(t *testing.T) {
	srScenario(t, false, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		tsSetup(t, p, b, c)
		count := func(clause string, want int64) fixture.Step {
			return srCount("SELECT count(*) AS n FROM ts_demo TABLESAMPLE "+clause, want)
		}
		// The bob repro: full and empty percentage bounds, with and without a
		// repeatable seed, on both built-in methods.
		for _, step := range []fixture.Step{
			count("bernoulli(100)", 100),
			count("system(100)", 100),
			count("bernoulli(0)", 0),
			count("system(0)", 0),
			count("bernoulli(0) REPEATABLE (7)", 0),
			count("system(0) REPEATABLE (7)", 0),
			// PostgreSQL's hash draws: seed 7 rejects the single block for
			// SYSTEM, keeps it for seed 1, and BERNOULLI keeps 41 of 100 rows.
			count("bernoulli(50) REPEATABLE (7)", 41),
			count("system(50) REPEATABLE (7)", 0),
			count("system(50) REPEATABLE (1)", 100),
			count("bernoulli(50) REPEATABLE (0)", 49),
		} {
			srBoth(t, p, b, c, step)
		}
		// Intermediate BERNOULLI percentages are row-level subsets; SYSTEM is
		// block-level, which a single simulated segment makes all-or-nothing.
		bernoulli := tsIDs(t, p, c, "SELECT id FROM ts_demo TABLESAMPLE bernoulli(50) REPEATABLE (7) ORDER BY id")
		tsStable(t, bernoulli, tsPreparedIDs(t, p, c, "SELECT id FROM ts_demo TABLESAMPLE bernoulli(50) REPEATABLE (7) ORDER BY id"))
		tsOracleRows(t, bernoulli, tsBernoulliSeed7)
		system := tsIDs(t, p, c, "SELECT id FROM ts_demo TABLESAMPLE system(50) REPEATABLE (7) ORDER BY id")
		tsStable(t, system, tsPreparedIDs(t, p, c, "SELECT id FROM ts_demo TABLESAMPLE system(50) REPEATABLE (7) ORDER BY id"))
		if len(system) != 0 {
			t.Fatalf("SYSTEM sampled %d rows of the single block, PostgreSQL samples 0", len(system))
		}
		// The two built-in handlers are ordinary released pg_proc declarations.
		srBoth(t, p, b, c, fixture.Select(
			"SELECT oid::bigint AS oid,proname::text AS proname,prorettype::bigint AS result,proargtypes::text AS signature,proisstrict,provolatile::text AS volatility,proparallel::text AS parallel,prosrc FROM pg_catalog.pg_proc WHERE oid IN (3313,3314) ORDER BY oid",
			[]string{"oid", "proname", "result", "signature", "proisstrict", "volatility", "parallel", "prosrc"},
			[]string{"INT8", "TEXT", "INT8", "TEXT", "BOOL", "TEXT", "TEXT", "TEXT"},
			[][]any{
				{int64(3313), "bernoulli", int64(3310), "2281", true, "v", "s", "tsm_bernoulli_handler"},
				{int64(3314), "system", int64(3310), "2281", true, "v", "s", "tsm_system_handler"},
			}))
	})
}
