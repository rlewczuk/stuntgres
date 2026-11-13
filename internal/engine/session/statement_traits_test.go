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

// Foreign presentation expectations are literals, independent of the classifier.
var foreignDDLTagCases = []struct {
	action string
	kind   string
	want   string
}{
	{"create", "wrapper", "CREATE FOREIGN DATA WRAPPER"},
	{"create", "server", "CREATE SERVER"},
	{"create", "mapping", "CREATE USER MAPPING"},
	{"create", "table", "CREATE FOREIGN TABLE"},
	{"create", "unknown", "CREATE FOREIGN TABLE"},
	{"alter", "wrapper", "ALTER FOREIGN DATA WRAPPER"},
	{"alter", "server", "ALTER SERVER"},
	{"alter", "mapping", "ALTER USER MAPPING"},
	{"alter", "table", "ALTER FOREIGN TABLE"},
	{"alter", "unknown", "ALTER FOREIGN TABLE"},
	{"drop", "wrapper", "DROP FOREIGN DATA WRAPPER"},
	{"drop", "server", "DROP SERVER"},
	{"drop", "mapping", "DROP USER MAPPING"},
	{"drop", "table", "DROP FOREIGN TABLE"},
	{"drop", "unknown", "DROP FOREIGN TABLE"},
	{"import", "wrapper", "IMPORT FOREIGN SCHEMA"},
	{"import", "server", "IMPORT FOREIGN SCHEMA"},
	{"import", "mapping", "IMPORT FOREIGN SCHEMA"},
	{"import", "table", "IMPORT FOREIGN SCHEMA"},
	{"import", "unknown", "IMPORT FOREIGN SCHEMA"},
	{"zzz", "wrapper", "ZZZ FOREIGN DATA WRAPPER"},
	{"zzz", "server", "ZZZ SERVER"},
	{"zzz", "mapping", "ZZZ USER MAPPING"},
	{"zzz", "table", "ZZZ FOREIGN TABLE"},
	{"zzz", "unknown", "ZZZ FOREIGN TABLE"},
	{"ZZZ", "unknown", "ZZZ FOREIGN TABLE"},
	{"", "unknown", " FOREIGN TABLE"},
	{"mIxEd", "unknown", "MIXED FOREIGN TABLE"},
	{"éø", "unknown", "ÉØ FOREIGN TABLE"},
	{"arbitrary foreign action longer than the short concatenation buffer", "unknown", "ARBITRARY FOREIGN ACTION LONGER THAN THE SHORT CONCATENATION BUFFER FOREIGN TABLE"},
}

func TestStatementTraitsForeignDDLTags(t *testing.T) {
	for _, tc := range foreignDDLTagCases {
		t.Run(tc.action+"/"+tc.kind, func(t *testing.T) {
			stmt := &parser.ForeignDDL{Action: tc.action, Kind: tc.kind}
			traits := StatementTraits(stmt)
			if got := traits.ModifyingTag(); got != tc.want {
				t.Fatalf("modifying tag %q, want %q", got, tc.want)
			}
			if tag, eligible := traits.EventCommand(); tag != tc.want || !eligible {
				t.Fatalf("event command (%q, %t), want (%q, true)", tag, eligible, tc.want)
			}
			if traits.ReadOnlyExempt || traits.ExplicitUtility || traits.TransactionalSchemaUtility || traits.EarlyStandaloneUtility || traits.OutsideBlock != "" {
				t.Fatal("foreign DDL changed read-only exemption or gate facts")
			}
			if got := sqlText(ReadOnlyRefusal(stmt, true)); got != "25006 cannot execute "+tc.want+" in a read-only transaction" {
				t.Fatal("read-only refusal", got)
			}
			if err := ReadOnlyRefusal(stmt, false); err != nil {
				t.Fatal(err)
			}
			for _, state := range []TxState{TxIdle, TxImplicit, TxActive, TxAborted} {
				if tag, counted, insert, ok := traits.Completion(state); tag != tc.want || counted || insert || !ok {
					t.Fatalf("state %v: completion (%q, %t, %t, %t), want (%q, false, false, true)", state, tag, counted, insert, ok, tc.want)
				}
				for _, inBlock := range []bool{false, true} {
					want := ""
					if state == TxActive {
						want = "0A000 statement is unsupported in an explicit transaction"
					}
					if got := sqlText(ExplicitUtilityRefusal(stmt, state, inBlock)); got != want {
						t.Fatalf("state %v block %t: refusal %q, want %q", state, inBlock, got, want)
					}
				}
			}
		})
	}
}

var statementTraitsForeignGateSink struct {
	explicit      bool
	transactional bool
	early         bool
	outside       string
}

func TestStatementTraitsForeignDDLGateAllocations(t *testing.T) {
	for _, tc := range foreignDDLTagCases {
		t.Run(tc.action+"/"+tc.kind, func(t *testing.T) {
			stmt := &parser.ForeignDDL{Action: tc.action, Kind: tc.kind}
			allocs := testing.AllocsPerRun(100, func() {
				traits := StatementTraits(stmt)
				statementTraitsForeignGateSink.explicit = traits.ExplicitUtility
				statementTraitsForeignGateSink.transactional = traits.TransactionalSchemaUtility
				statementTraitsForeignGateSink.early = traits.EarlyStandaloneUtility
				statementTraitsForeignGateSink.outside = traits.OutsideBlock
			})
			if allocs != 0 {
				t.Fatalf("gate allocations %v, want 0", allocs)
			}
			if statementTraitsForeignGateSink.explicit || statementTraitsForeignGateSink.transactional || statementTraitsForeignGateSink.early || statementTraitsForeignGateSink.outside != "" {
				t.Fatal("foreign DDL changed gate facts")
			}
			if got := StatementTraits(stmt).ModifyingTag(); got != tc.want {
				t.Fatalf("modifying tag %q, want %q", got, tc.want)
			}
		})
	}
}
