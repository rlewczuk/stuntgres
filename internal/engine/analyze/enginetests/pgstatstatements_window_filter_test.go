package enginetests

import (
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/enginetest"
)

func TestPgStatStatementsFingerprintWindowAggregateFilter(t *testing.T) {
	e := engine.New()
	enginetest.Run(t, e, "CREATE TABLE jumble_window_filter(id integer,v integer)")
	const prefix = "SELECT count(v)"
	const suffix = " OVER (ORDER BY id) FROM jumble_window_filter"
	identity := func(filter string) int64 {
		return pgssAnalyzedJumble(t, e, prefix+filter+suffix).QueryID()
	}
	base := identity(" FILTER (WHERE id > 1)")
	for _, tc := range []struct {
		name   string
		filter string
		same   bool
	}{
		{"different constant", " FILTER (WHERE id > 2)", true},
		{"different operator", " FILTER (WHERE id < 1)", false},
		{"no filter", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := identity(tc.filter)
			if (got == base) != tc.same {
				t.Fatalf("fingerprints %d and %d: want equal=%t", base, got, tc.same)
			}
		})
	}
}
