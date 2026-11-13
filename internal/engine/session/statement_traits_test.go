package session

import (
	"go/ast"
	goparser "go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strings"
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

// parserStatementTypes lists the receiver types of the statement() marker
// methods declared in internal/parser. It scans declarations, not SQL text.
func parserStatementTypes(t *testing.T) map[string]bool {
	t.Helper()
	names := map[string]bool{}
	files, err := os.ReadDir("../../parser")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if !strings.HasSuffix(file.Name(), ".go") || strings.HasSuffix(file.Name(), "_test.go") {
			continue
		}
		unit, err := goparser.ParseFile(token.NewFileSet(), filepath.Join("../../parser", file.Name()), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, declaration := range unit.Decls {
			method, ok := declaration.(*ast.FuncDecl)
			if !ok || method.Name.Name != "statement" || method.Recv == nil {
				continue
			}
			pointer, ok := method.Recv.List[0].Type.(*ast.StarExpr)
			if !ok {
				t.Fatal("unexpected statement receiver", file.Name())
			}
			names[pointer.X.(*ast.Ident).Name] = true
		}
	}
	return names
}

// Every parser statement type must have a StatementTraits clause: a new
// statement without one would have no completion tag and no classification.
func TestStatementTraitsInventory(t *testing.T) {
	// ALTER ... OWNER has a completion tag only for a known object kind.
	instances := []parser.Statement{
		&parser.AlterCollation{}, &parser.AlterComposite{}, &parser.AlterConfiguration{}, &parser.AlterConversion{}, &parser.AlterDatabaseSettings{}, &parser.AlterDatabaseStmt{},
		&parser.AlterDefaultPrivileges{}, &parser.AlterDictionary{}, &parser.AlterDomain{}, &parser.AlterEnum{}, &parser.AlterEventTrigger{}, &parser.AlterExtension{},
		&parser.AlterExtensionUpdate{}, &parser.AlterIndex{}, &parser.AlterLanguage{}, &parser.AlterOperator{}, &parser.AlterOperatorClass{}, &parser.AlterOperatorFamily{},
		&parser.AlterOwner{Kind: parser.AlterOwnerKindTable}, &parser.AlterParser{}, &parser.AlterPolicy{}, &parser.AlterRole{}, &parser.AlterRoleSettings{}, &parser.AlterRoutine{},
		&parser.AlterRule{}, &parser.AlterSchema{}, &parser.AlterSequence{}, &parser.AlterStatisticsRename{}, &parser.AlterStatisticsSchema{}, &parser.AlterStatisticsTarget{},
		&parser.AlterSystem{}, &parser.AlterTable{}, &parser.AlterTableAllInTablespace{}, &parser.AlterTableAttachPartition{}, &parser.AlterTableDefault{}, &parser.AlterTableDetachPartition{},
		&parser.AlterTableOf{}, &parser.AlterTableRenameColumn{}, &parser.AlterTableRenameConstraint{}, &parser.AlterTableRenameTable{}, &parser.AlterTableSetSchema{}, &parser.AlterTablespaceRename{},
		&parser.AlterTemplate{}, &parser.AlterTrigger{}, &parser.AlterType{}, &parser.AlterView{}, &parser.Analyze{}, &parser.Call{},
		&parser.Checkpoint{}, &parser.CloseCursor{}, &parser.Cluster{}, &parser.Comment{}, &parser.Copy{}, &parser.CreateAccessMethod{},
		&parser.CreateAggregate{}, &parser.CreateCast{}, &parser.CreateCollation{}, &parser.CreateComposite{}, &parser.CreateConfiguration{}, &parser.CreateConversion{},
		&parser.CreateDatabaseStmt{}, &parser.CreateDictionary{}, &parser.CreateDomain{}, &parser.CreateEnum{}, &parser.CreateEventTrigger{}, &parser.CreateExtension{},
		&parser.CreateFunction{}, &parser.CreateIndex{}, &parser.CreateLanguage{}, &parser.CreateOperator{}, &parser.CreateOperatorClass{}, &parser.CreateOperatorFamily{},
		&parser.CreateParser{}, &parser.CreatePolicy{}, &parser.CreateQueryTable{}, &parser.CreateRange{}, &parser.CreateRole{}, &parser.CreateRule{},
		&parser.CreateSchema{}, &parser.CreateSequence{}, &parser.CreateStatistics{}, &parser.CreateTable{}, &parser.CreateTablespace{}, &parser.CreateTemplate{},
		&parser.CreateTransform{}, &parser.CreateTrigger{}, &parser.CreateView{}, &parser.DeallocateSQL{}, &parser.DeclareCursor{}, &parser.Delete{},
		&parser.Discard{}, &parser.Do{}, &parser.DropAccessMethod{}, &parser.DropCast{}, &parser.DropCollation{}, &parser.DropConfiguration{},
		&parser.DropConversion{}, &parser.DropDatabaseStmt{}, &parser.DropDictionary{}, &parser.DropDomain{}, &parser.DropEventTrigger{}, &parser.DropExtension{},
		&parser.DropIndex{}, &parser.DropLanguage{}, &parser.DropOperator{}, &parser.DropOperatorClass{}, &parser.DropOperatorFamily{}, &parser.DropOwned{},
		&parser.DropParser{}, &parser.DropPolicy{}, &parser.DropRole{}, &parser.DropRoutine{}, &parser.DropRule{}, &parser.DropSchema{},
		&parser.DropSequence{}, &parser.DropStatistics{}, &parser.DropTable{}, &parser.DropTablespace{}, &parser.DropTemplate{}, &parser.DropTransform{},
		&parser.DropTrigger{}, &parser.DropType{}, &parser.DropView{}, &parser.ExecuteSQL{}, &parser.Explain{}, &parser.FetchCursor{},
		&parser.ForeignDDL{}, &parser.Insert{}, &parser.Listen{}, &parser.Load{}, &parser.LockTable{}, &parser.Merge{},
		&parser.Notify{}, &parser.ObjectGrant{}, &parser.PrepareSQL{}, &parser.Publication{}, &parser.ReassignOwned{}, &parser.RefreshMaterializedView{},
		&parser.Reindex{}, &parser.RenameRole{}, &parser.Reset{}, &parser.RoleMembership{}, &parser.RoleSelection{}, &parser.SavepointControl{},
		&parser.SecurityLabel{}, &parser.Select{}, &parser.SessionAuthorization{}, &parser.Set{}, &parser.SetConstraints{}, &parser.Show{},
		&parser.Subscription{}, &parser.TransactionCharacteristics{}, &parser.TransactionControl{}, &parser.Truncate{}, &parser.Unlisten{}, &parser.Update{},
		&parser.Vacuum{},
	}
	// The read-only refusal and the event tag name the statement by its
	// completion tag, except for these statement types.
	ownModifyingTag := map[string]bool{"AlterOwner": true, "CreateQueryTable": true, "Copy": true, "Select": true}
	ownEventTag := map[string]bool{"AlterOwner": true, "CreateQueryTable": true}
	declared := parserStatementTypes(t)
	seen := map[string]bool{}
	for _, stmt := range instances {
		name := reflect.TypeOf(stmt).Elem().Name()
		if seen[name] {
			t.Errorf("%s is listed twice", name)
		}
		seen[name] = true
		if !declared[name] {
			t.Errorf("%s is not a parser statement type", name)
		}
		traits := StatementTraits(stmt)
		base, _, _, ok := traits.Completion(TxIdle)
		if !ok || base == "" {
			t.Errorf("%s has no StatementTraits clause", name)
			continue
		}
		modifyingTag := traits.ModifyingTag()
		if modifyingTag != "" && modifyingTag != base && !ownModifyingTag[name] {
			t.Errorf("%s: read-only refusal names %q, completion tag is %q", name, modifyingTag, base)
		}
		eventTag, eventEligible := traits.EventCommand()
		if eventTag != "" && eventTag != base && !ownEventTag[name] {
			t.Errorf("%s: event tag %q, completion tag is %q", name, eventTag, base)
		}
		if eventEligible && eventTag == "" {
			t.Errorf("%s fires command events without an event tag", name)
		}
	}
	for name := range declared {
		if !seen[name] {
			t.Errorf("parser statement type %s is missing from the StatementTraits inventory", name)
		}
	}
}
