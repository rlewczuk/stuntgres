package catalog

import (
	"strings"
	"testing"
)

func TestClipGeneratedNameParts(t *testing.T) {
	tests := []struct {
		name       string
		table      string
		column     string
		budget     int
		wantTable  string
		wantColumn string
	}{
		{
			name:       "within budget",
			table:      "orders",
			column:     "customer_id",
			budget:     30,
			wantTable:  "orders",
			wantColumn: "customer_id",
		},
		{
			name:       "tied long pair reduces right on odd budget",
			table:      strings.Repeat("a", 10),
			column:     strings.Repeat("b", 10),
			budget:     11,
			wantTable:  strings.Repeat("a", 6),
			wantColumn: strings.Repeat("b", 5),
		},
		{
			name:       "tied long pair splits evenly on even budget",
			table:      strings.Repeat("a", 10),
			column:     strings.Repeat("b", 10),
			budget:     10,
			wantTable:  strings.Repeat("a", 5),
			wantColumn: strings.Repeat("b", 5),
		},
		{
			name:       "multibyte boundary clips after balancing",
			table:      strings.Repeat("a", 7),
			column:     "éééé", // 8 bytes
			budget:     10,     // balances to 5 and 5, then column backs off to 4
			wantTable:  "aaaaa",
			wantColumn: "éé",
		},
		{
			name:       "both sides multibyte boundary",
			table:      "éééé", // 8 bytes
			column:     "éééé", // 8 bytes
			budget:     7,      // balances to 4 and 3, then column backs off to 2
			wantTable:  "éé",
			wantColumn: "é",
		},
		{
			name:       "empty column",
			table:      strings.Repeat("t", 10),
			column:     "",
			budget:     6,
			wantTable:  strings.Repeat("t", 6),
			wantColumn: "",
		},
		{
			name:       "zero budget",
			table:      "orders",
			column:     "id",
			budget:     0,
			wantTable:  "",
			wantColumn: "",
		},
		{
			name:       "negative budget clamps to zero",
			table:      "orders",
			column:     "id",
			budget:     -5,
			wantTable:  "",
			wantColumn: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotTable, gotColumn := ClipGeneratedNameParts(tc.table, tc.column, tc.budget)
			if gotTable != tc.wantTable || gotColumn != tc.wantColumn {
				t.Fatalf("ClipGeneratedNameParts(%q, %q, %d) = (%q, %q), want (%q, %q)",
					tc.table, tc.column, tc.budget, gotTable, gotColumn, tc.wantTable, tc.wantColumn)
			}
		})
	}
}

func TestGeneratedConstraintName(t *testing.T) {
	t.Run("tied long pair and suffix width changes", func(t *testing.T) {
		table := strings.Repeat("t", 35)
		column := strings.Repeat("c", 35)
		used := map[string]bool{}

		// Attempt 0: label="key" (3), separators=2, budget=58 -> 29t + 29c
		want0 := strings.Repeat("t", 29) + "_" + strings.Repeat("c", 29) + "_key"
		if got := GeneratedConstraintName(table, column, "key", used); got != want0 {
			t.Fatalf("attempt 0 = %q (len %d), want %q (len %d)", got, len(got), want0, len(want0))
		}
		used[want0] = true

		// Attempt 1: label="key1" (4), separators=2, budget=57 -> 29t + 28c (tie reduces right)
		want1 := strings.Repeat("t", 29) + "_" + strings.Repeat("c", 28) + "_key1"
		if got := GeneratedConstraintName(table, column, "key", used); got != want1 {
			t.Fatalf("attempt 1 = %q (len %d), want %q (len %d)", got, len(got), want1, len(want1))
		}
		for i := 1; i <= 9; i++ {
			used[strings.Repeat("t", 29)+"_"+strings.Repeat("c", 28)+"_key"+string(rune('0'+i))] = true
		}

		// Attempt 10: label="key10" (5), separators=2, budget=56 -> 28t + 28c
		want10 := strings.Repeat("t", 28) + "_" + strings.Repeat("c", 28) + "_key10"
		if got := GeneratedConstraintName(table, column, "key", used); got != want10 {
			t.Fatalf("attempt 10 = %q (len %d), want %q (len %d)", got, len(got), want10, len(want10))
		}
	})

	t.Run("multibyte boundary", func(t *testing.T) {
		table := strings.Repeat("a", 30)
		column := strings.Repeat("é", 16) // 32 bytes
		// label="key" (3), separators=2, budget=58 -> balances to 29 and 29, column backs off to 28 (14 runes)
		want := strings.Repeat("a", 29) + "_" + strings.Repeat("é", 14) + "_key"
		if got := GeneratedConstraintName(table, column, "key", nil); got != want {
			t.Fatalf("got %q (len %d), want %q (len %d)", got, len(got), want, len(want))
		}
	})

	t.Run("empty column uses one separator", func(t *testing.T) {
		table := strings.Repeat("t", 60)
		// label="check" (5), separators=1, budget=57 -> 57t + "_check"
		want := strings.Repeat("t", 57) + "_check"
		if got := GeneratedConstraintName(table, "", "check", nil); got != want {
			t.Fatalf("got %q (len %d), want %q (len %d)", got, len(got), want, len(want))
		}
	})

	t.Run("non-empty column clipped to empty keeps two separators", func(t *testing.T) {
		base := strings.Repeat("b", 60)
		// column="é" (2 bytes, non-empty) -> separators=2, budget=63-60-2=1 -> table="t", column=""
		want := "t__" + base
		if got := GeneratedConstraintName("t", "é", base, nil); got != want {
			t.Fatalf("got %q (len %d), want %q (len %d)", got, len(got), want, len(want))
		}
	})

	t.Run("empty base starts at suffix 1", func(t *testing.T) {
		used := map[string]bool{}
		if got := GeneratedConstraintName("tbl", "col", "", used); got != "tbl_col_1" {
			t.Fatalf("first empty-base name = %q, want %q", got, "tbl_col_1")
		}
		used["tbl_col_1"] = true
		if got := GeneratedConstraintName("tbl", "col", "", used); got != "tbl_col_2" {
			t.Fatalf("second empty-base name = %q, want %q", got, "tbl_col_2")
		}
	})
}
