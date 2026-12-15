package enginetests_test

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func TestSamplePercentSelection(t *testing.T) {
	open := func(t *testing.T, sql string) (*exec.Stage, error) {
		t.Helper()
		e := engine.New()
		query, input := enginetest.QueryFixture(t, e, sql)
		stage, err := exec.OpenNode(context.Background(), &exec.State{Source: input}, query.Root)
		if err != nil {
			return nil, err
		}
		t.Cleanup(func() {
			if stage.Source != nil {
				if err := stage.Close(); err != nil {
					t.Error(err)
				}
			}
		})
		return &stage, nil
	}
	ids := func(t *testing.T, stage *exec.Stage) []int64 {
		t.Helper()
		dst := make([]sqltype.Value, len(stage.Columns))
		var selected []int64
		for {
			ok, err := stage.Next(context.Background(), dst)
			if err != nil {
				t.Fatal(err)
			}
			if !ok {
				return selected
			}
			id, err := dst[0].Integer()
			if err != nil {
				t.Fatal(err)
			}
			selected = append(selected, id)
		}
	}
	for _, tc := range []struct {
		name string
		sql  string
		want int
	}{
		{"bernoulli_all", "SELECT id FROM t TABLESAMPLE bernoulli(100)", 4},
		{"system_all", "SELECT id FROM t TABLESAMPLE system(100)", 4},
		{"bernoulli_zero", "SELECT id FROM t TABLESAMPLE bernoulli(0)", 0},
		{"system_zero", "SELECT id FROM t TABLESAMPLE system(0)", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stage, err := open(t, tc.sql)
			if err != nil {
				t.Fatal(err)
			}
			if got := ids(t, stage); len(got) != tc.want {
				t.Fatalf("selected %d rows, want %d", len(got), tc.want)
			}
		})
	}
	// BERNOULLI draws visible rows independently; the same seed repeats exactly
	// and different seeds reach partial counts.
	intermediate := false
	for seed := range 8 {
		query := fmt.Sprintf("SELECT id FROM t TABLESAMPLE bernoulli(50) REPEATABLE (%d)", seed)
		first, err := open(t, query)
		if err != nil {
			t.Fatal(err)
		}
		second, err := open(t, query)
		if err != nil {
			t.Fatal(err)
		}
		firstIDs, secondIDs := ids(t, first), ids(t, second)
		if !slices.Equal(firstIDs, secondIDs) {
			t.Fatalf("bernoulli seed %d was not stable: %v / %v", seed, firstIDs, secondIDs)
		}
		intermediate = intermediate || len(firstIDs) > 0 && len(firstIDs) < 4
	}
	if !intermediate {
		t.Fatal("bernoulli sampled whole groups instead of independent rows")
	}
	// The seed is PostgreSQL's hashfloat8 draw over the virtual single page, not
	// an engine-chosen PRNG, so each (block, offset) coin flip is fixed.
	for _, tc := range []struct {
		name string
		sql  string
		want []int64
	}{
		{"bernoulli_seed_7", "SELECT id FROM t TABLESAMPLE bernoulli(50) REPEATABLE (7)", []int64{1, 4}},
		{"bernoulli_seed_0", "SELECT id FROM t TABLESAMPLE bernoulli(50) REPEATABLE (0)", []int64{4}},
		{"bernoulli_negative_zero_seed", "SELECT id FROM t TABLESAMPLE bernoulli(50) REPEATABLE (-0.0)", []int64{4}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stage, err := open(t, tc.sql)
			if err != nil {
				t.Fatal(err)
			}
			if got := ids(t, stage); !slices.Equal(got, tc.want) {
				t.Fatalf("selected %v, want %v", got, tc.want)
			}
		})
	}
	// SYSTEM draws whole source groups; the four-row single segment is all or
	// nothing at an intermediate percentage, and the seed repeats it.
	first, err := open(t, "SELECT id FROM t TABLESAMPLE system(50) REPEATABLE (7)")
	if err != nil {
		t.Fatal(err)
	}
	second, err := open(t, "SELECT id FROM t TABLESAMPLE system(50) REPEATABLE (7)")
	if err != nil {
		t.Fatal(err)
	}
	firstIDs, secondIDs := ids(t, first), ids(t, second)
	if !slices.Equal(firstIDs, secondIDs) || len(firstIDs) != 0 {
		t.Fatalf("system did not reject the sampled segment stably: %v / %v", firstIDs, secondIDs)
	}
	for _, tc := range []struct {
		name, sql, code, message string
	}{
		{"bernoulli_negative", "SELECT id FROM t TABLESAMPLE bernoulli(-1)", "2202H", "sample percentage must be between 0 and 100"},
		{"bernoulli_over", "SELECT id FROM t TABLESAMPLE bernoulli(101)", "2202H", "sample percentage must be between 0 and 100"},
		{"bernoulli_nan", "SELECT id FROM t TABLESAMPLE bernoulli('NaN'::real)", "2202H", "sample percentage must be between 0 and 100"},
		{"system_negative", "SELECT id FROM t TABLESAMPLE system(-1)", "2202H", "sample percentage must be between 0 and 100"},
		{"system_nan", "SELECT id FROM t TABLESAMPLE system('NaN'::real)", "2202H", "sample percentage must be between 0 and 100"},
		{"null_seed", "SELECT id FROM t TABLESAMPLE bernoulli(50) REPEATABLE (NULL)", "2202G", "TABLESAMPLE REPEATABLE parameter cannot be null"},
		{"null_seed_before_percentage", "SELECT id FROM t TABLESAMPLE bernoulli(-1) REPEATABLE (NULL)", "2202G", "TABLESAMPLE REPEATABLE parameter cannot be null"},
		{"system_null_seed", "SELECT id FROM t TABLESAMPLE system(50) REPEATABLE (NULL)", "2202G", "TABLESAMPLE REPEATABLE parameter cannot be null"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := open(t, tc.sql); err == nil {
				t.Fatal("invalid sample argument admitted")
			} else {
				enginetest.Diagnostic(t, err, sqlstate.Error{Code: tc.code, Message: tc.message})
			}
		})
	}
}
