package session

import (
	"testing"

	"stuntgres/internal/parser"
)

// Expectations are literal refusal names, independent of the classifier.
var selectLockTagCases = []struct {
	name string
	mode parser.RowLockClauseMode
	want string
}{
	{"update", parser.RowLockClauseModeUpdate, "SELECT FOR UPDATE"},
	{"no_key_update", parser.RowLockClauseModeNoKeyUpdate, "SELECT FOR NO KEY UPDATE"},
	{"share", parser.RowLockClauseModeShare, "SELECT FOR SHARE"},
	{"key_share", parser.RowLockClauseModeKeyShare, "SELECT FOR KEY SHARE"},
	{"empty", "", "SELECT "},
	{"unknown", "zzz", "SELECT zzz"},
	{"lowercase", "for update", "SELECT for update"},
	{"trailing_space", "FOR UPDATE ", "SELECT FOR UPDATE "},
	{"long", "arbitrary locking mode longer than the short concatenation buffer", "SELECT arbitrary locking mode longer than the short concatenation buffer"},
}

func TestStatementTraitsSelectLockTags(t *testing.T) {
	check := func(t *testing.T, stmt *parser.Select, want string) {
		t.Helper()
		traits := StatementTraits(stmt)
		if got := traits.ModifyingTag(); got != want {
			t.Fatalf("modifying tag %q, want %q", got, want)
		}
		if tag, eligible := traits.EventCommand(); tag != "" || eligible {
			t.Fatalf("event command (%q, %t), want (empty, false)", tag, eligible)
		}
		if !traits.ReadOnlyExempt {
			t.Fatal("SELECT lost read-only exemption")
		}
		for _, state := range []TxState{TxIdle, TxImplicit, TxActive, TxAborted} {
			if tag, counted, insert, ok := traits.Completion(state); tag != "SELECT" || !counted || insert || !ok {
				t.Fatalf("state %v: completion (%q, %t, %t, %t)", state, tag, counted, insert, ok)
			}
		}
		for _, readOnly := range []bool{false, true} {
			if err := ReadOnlyRefusal(stmt, readOnly); err != nil {
				t.Fatalf("readOnly %t: %v", readOnly, err)
			}
		}
	}
	t.Run("plain", func(t *testing.T) { check(t, &parser.Select{}, "") })
	for _, tc := range selectLockTagCases {
		t.Run(tc.name, func(t *testing.T) {
			check(t, &parser.Select{Locking: []parser.RowLockClause{{Mode: tc.mode}}}, tc.want)
		})
	}
}

var statementTraitsEventTagSink string
var statementTraitsEventEligibleSink bool

func TestStatementTraitsEventCommandAllocations(t *testing.T) {
	check := func(t *testing.T, stmt *parser.Select) {
		t.Helper()
		allocs := testing.AllocsPerRun(100, func() {
			statementTraitsEventTagSink, statementTraitsEventEligibleSink = StatementTraits(stmt).EventCommand()
		})
		if statementTraitsEventTagSink != "" || statementTraitsEventEligibleSink {
			t.Fatalf("event command (%q, %t), want (empty, false)", statementTraitsEventTagSink, statementTraitsEventEligibleSink)
		}
		if allocs != 0 {
			t.Fatalf("event command allocations %v, want 0", allocs)
		}
	}
	t.Run("plain", func(t *testing.T) { check(t, &parser.Select{}) })
	for _, tc := range selectLockTagCases {
		t.Run(tc.name, func(t *testing.T) {
			stmt := &parser.Select{Locking: []parser.RowLockClause{{Mode: tc.mode}}}
			check(t, stmt)
		})
	}
}
