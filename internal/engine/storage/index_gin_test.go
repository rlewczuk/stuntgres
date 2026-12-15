package storage

import (
	"math"
	"stuntgres/internal/engine/ids"
	"testing"
)

func TestGinPostingCompare(t *testing.T) {
	maxRow := ids.RowID(^uint64(0))
	maxVersion := ids.VersionID(^uint64(0))

	ordered := []GinPosting{
		{Row: 0, Version: 0, Position: math.MinInt},
		{Row: 0, Version: 0, Position: -1},
		{Row: 0, Version: 0, Position: 0},
		{Row: 0, Version: 0, Position: 1},
		{Row: 0, Version: 0, Position: math.MaxInt},
		{Row: 0, Version: 1, Position: math.MinInt},
		{Row: 0, Version: maxVersion, Position: math.MaxInt},
		{Row: 1, Version: 0, Position: math.MinInt},
		{Row: 1, Version: 1, Position: 0},
		{Row: 1, Version: 1, Position: 2},
		{Row: 1, Version: 2, Position: 0},
		{Row: 1, Version: 2, Position: 1},
		{Row: maxRow, Version: 0, Position: math.MinInt},
		{Row: maxRow, Version: maxVersion, Position: math.MaxInt},
	}

	for i, a := range ordered {
		if got := a.Compare(a); got != 0 {
			t.Fatalf("reflexivity failed for %+v: got %d, want 0", a, got)
		}
		for j, b := range ordered {
			got := a.Compare(b)
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if got != want {
				t.Fatalf("Compare(%+v, %+v) = %d, want %d", a, b, got, want)
			}
			if rev := b.Compare(a); rev != -got {
				t.Fatalf("antisymmetry failed for %+v and %+v: %d vs %d", a, b, got, rev)
			}
		}
	}
}
