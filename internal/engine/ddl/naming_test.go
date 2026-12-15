package ddl

import (
	"strings"
	"testing"
)

func TestGeneratedRelationName(t *testing.T) {
	t.Run("tied long pair and suffix width changes", func(t *testing.T) {
		table := strings.Repeat("t", 35)
		column := strings.Repeat("c", 35)
		used := map[string]bool{}
		isUsed := func(name string) bool { return used[name] }

		// Attempt 0: label="seq" (3), separators=2, budget=58 -> 29t + 29c
		want0 := strings.Repeat("t", 29) + "_" + strings.Repeat("c", 29) + "_seq"
		if got := GeneratedRelationName(table, column, "seq", isUsed); got != want0 {
			t.Fatalf("attempt 0 = %q (len %d), want %q (len %d)", got, len(got), want0, len(want0))
		}
		used[want0] = true

		// Attempt 1: label="seq1" (4), separators=2, budget=57 -> 29t + 28c (tie reduces right)
		want1 := strings.Repeat("t", 29) + "_" + strings.Repeat("c", 28) + "_seq1"
		if got := GeneratedRelationName(table, column, "seq", isUsed); got != want1 {
			t.Fatalf("attempt 1 = %q (len %d), want %q (len %d)", got, len(got), want1, len(want1))
		}
		for i := 1; i <= 9; i++ {
			used[strings.Repeat("t", 29)+"_"+strings.Repeat("c", 28)+"_seq"+string(rune('0'+i))] = true
		}

		// Attempt 10: label="seq10" (5), separators=2, budget=56 -> 28t + 28c
		want10 := strings.Repeat("t", 28) + "_" + strings.Repeat("c", 28) + "_seq10"
		if got := GeneratedRelationName(table, column, "seq", isUsed); got != want10 {
			t.Fatalf("attempt 10 = %q (len %d), want %q (len %d)", got, len(got), want10, len(want10))
		}
	})

	t.Run("multibyte boundary", func(t *testing.T) {
		table := strings.Repeat("a", 30)
		column := strings.Repeat("é", 16) // 32 bytes
		// label="seq" (3), separators=2, budget=58 -> balances to 29 and 29, column backs off to 28 (14 runes)
		want := strings.Repeat("a", 29) + "_" + strings.Repeat("é", 14) + "_seq"
		if got := GeneratedRelationName(table, column, "seq", func(string) bool { return false }); got != want {
			t.Fatalf("got %q (len %d), want %q (len %d)", got, len(got), want, len(want))
		}
	})

	t.Run("empty column keeps two separators", func(t *testing.T) {
		table := strings.Repeat("t", 60)
		// label="idx" (3), separators=2, budget=58 -> 58t + "__idx"
		want := strings.Repeat("t", 58) + "__idx"
		if got := GeneratedRelationName(table, "", "idx", func(string) bool { return false }); got != want {
			t.Fatalf("got %q (len %d), want %q (len %d)", got, len(got), want, len(want))
		}
	})

	t.Run("empty base starts at suffix 0", func(t *testing.T) {
		used := map[string]bool{}
		isUsed := func(name string) bool { return used[name] }

		if got := GeneratedRelationName("tbl", "col", "", isUsed); got != "tbl_col_" {
			t.Fatalf("first empty-base name = %q, want %q", got, "tbl_col_")
		}
		used["tbl_col_"] = true
		if got := GeneratedRelationName("tbl", "col", "", isUsed); got != "tbl_col_1" {
			t.Fatalf("second empty-base name = %q, want %q", got, "tbl_col_1")
		}
	})
}
