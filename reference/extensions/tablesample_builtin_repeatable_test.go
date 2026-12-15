package reference_test

import (
	"database/sql"
	"slices"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceTablesampleBuiltinRepeatable(t *testing.T) {
	srScenario(t, false, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		tsSetup(t, p, b, c)
		for _, tc := range []struct {
			name, clause string
			whole        bool
		}{
			{"bernoulli_int", "bernoulli(50) REPEATABLE (7)", false},
			{"bernoulli_fraction", "bernoulli(50) REPEATABLE (7.5)", false},
			{"bernoulli_zero_seed", "bernoulli(50) REPEATABLE (0)", false},
			{"bernoulli_negative_seed", "bernoulli(50) REPEATABLE (-7)", false},
			{"system_int", "system(50) REPEATABLE (7)", true},
			{"system_fraction", "system(50) REPEATABLE (7.5)", true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				query := "SELECT id FROM ts_demo TABLESAMPLE " + tc.clause + " ORDER BY id"
				first := tsIDs(t, p, c, query)
				second := tsIDs(t, p, c, query)
				tsStable(t, first, second)
				if prepared := tsPreparedIDs(t, p, c, query); !slices.Equal(first, prepared) {
					t.Fatalf("prepared rescan selected different rows: %v / %v", first, prepared)
				}
				if tc.whole && len(first) != 0 && len(first) != 100 {
					t.Fatalf("SYSTEM sampled part of one segment: %d rows", len(first))
				}
			})
		}
		// Untyped parameters bind the real percentage and float8 seed.
		query := "SELECT id FROM ts_demo TABLESAMPLE bernoulli($1) REPEATABLE ($2) ORDER BY id"
		first := tsArgIDs(t, p, c, query, int64(50), int64(7))
		second := tsArgIDs(t, p, c, query, int64(50), int64(7))
		tsStable(t, first, second)
		if prepared := tsPreparedArgIDs(t, p, c, query, int64(50), int64(7)); !slices.Equal(first, prepared) {
			t.Fatalf("prepared parameters selected different rows: %v / %v", first, prepared)
		}
		// hashfloat8 maps both signed zeros to the same seed.
		zero := tsIDs(t, p, c, "SELECT id FROM ts_demo TABLESAMPLE bernoulli(50) REPEATABLE (0) ORDER BY id")
		negativeZero := tsIDs(t, p, c, "SELECT id FROM ts_demo TABLESAMPLE bernoulli(50) REPEATABLE (-0.0) ORDER BY id")
		if !slices.Equal(zero, negativeZero) {
			t.Fatalf("REPEATABLE (0) and (-0.0) selected different rows: %v / %v", zero, negativeZero)
		}
	})
}
