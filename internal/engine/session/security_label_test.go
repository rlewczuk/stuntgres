package session

import (
	"testing"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/parser"
)

func TestSecurityLabelClassification(t *testing.T) {
	for _, kind := range []parser.SecurityLabelKind{parser.SecurityLabelKindTable, parser.SecurityLabelKindColumn, parser.SecurityLabelKindAggregate, parser.SecurityLabelKindDomain, parser.SecurityLabelKindEventTrigger, parser.SecurityLabelKindForeignTable, parser.SecurityLabelKindFunction, parser.SecurityLabelKindLargeObject, parser.SecurityLabelKindMaterializedView, parser.SecurityLabelKindLanguage, parser.SecurityLabelKindProcedure, parser.SecurityLabelKindPublication, parser.SecurityLabelKindRoutine, parser.SecurityLabelKindSchema, parser.SecurityLabelKindSequence, parser.SecurityLabelKindType, parser.SecurityLabelKindView, parser.SecurityLabelKindIndex, parser.SecurityLabelKindCollation, parser.SecurityLabelKindConversion, parser.SecurityLabelKindStatistics, parser.SecurityLabelKindTextSearchParser, parser.SecurityLabelKindTextSearchDictionary, parser.SecurityLabelKindTextSearchTemplate, parser.SecurityLabelKindTextSearchConfiguration, parser.SecurityLabelKindAccessMethod, parser.SecurityLabelKindExtension, parser.SecurityLabelKindForeignDataWrapper, parser.SecurityLabelKindServer, parser.SecurityLabelKindDatabase, parser.SecurityLabelKindRole, parser.SecurityLabelKindTablespace, parser.SecurityLabelKindSubscription} {
		s := &parser.SecurityLabel{Kind: kind}
		if tag, counted, insert, ok := StatementTraits(s).Completion(TxIdle); tag != "SECURITY LABEL" || counted || insert || !ok {
			t.Fatal(kind, tag, counted, insert, ok)
		}
		if StatementTraits(s).ModifyingTag() != "SECURITY LABEL" || StatementTraits(s).ExplicitUtility || StatementTraits(s).TransactionalSchemaUtility {
			t.Fatal(kind, "transaction admission")
		}
		if got := sqlText(ReadOnlyRefusal(s, true)); got != "25006 cannot execute SECURITY LABEL in a read-only transaction" {
			t.Fatal(kind, got)
		}
		if ReadOnlyRefusal(s, false) != nil || StatementTraits(s).ReadOnlyExempt || StatementTraits(s).EarlyStandaloneUtility {
			t.Fatal(kind, "ordinary utility gates")
		}
		if StatementTraits(s).Describe != DescribeOperation || StatementTraits(s).DescribeAfterSnapshot || StatementTraits(s).SnapshotStatement || StatementTraits(s).SnapshotTargetAdmission || StatementTraits(s).ReplacementRead {
			t.Fatal(kind, "syntax-only description/target admission")
		}
		if StatementTraits(s).PreparableBody || StatementTraits(s).ProtocolPlanned || ProtocolHasRows(s, nil) {
			t.Fatal(kind, "SQL PREPARE/row admission")
		}
		want := kind != parser.SecurityLabelKindDatabase && kind != parser.SecurityLabelKindRole && kind != parser.SecurityLabelKindTablespace && kind != parser.SecurityLabelKindEventTrigger
		if tag, eligible := StatementTraits(s).EventCommand(); tag != "SECURITY LABEL" || eligible != want {
			t.Fatal(kind, tag, eligible)
		}
	}
}

func TestJournalSecurityLabelFirstPredecessor(t *testing.T) {
	base := catalog.NewState(1)
	key := catalog.SecurityLabelKey{Object: ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 20001}, Provider: "selinux"}
	original := &catalog.SecurityLabelRecord{Label: "P", PolicyID: "sequence-create", PolicyVersion: "1"}
	next := &catalog.SecurityLabelRecord{Label: "Q", PolicyID: "sequence-create", PolicyVersion: "1"}
	base.SetSecurityLabel(key, original)
	journal := NewJournal()
	journal.Cached, journal.CachedBase = catalog.NewRead(nil, base), base
	journal.RecordSecurityLabel(base, key, next)
	if journal.SecurityLabels.Originals[key] != original || journal.SecurityLabels.Current[key] != next ||
		journal.CachedBase != nil || journal.Cached.State() != nil || base.SecurityLabel(key) != original {
		t.Fatal("direct label recording lost immutable first predecessor/cache invalidation")
	}
	later := catalog.CloneState(base)
	later.SetSecurityLabel(key, next)
	candidate := catalog.NewCandidate(catalog.NewRead(&catalog.Owner{}, later))
	candidate.RecordSecurityLabel(key, nil)
	journal.RecordCandidateSecurityLabels(later, &candidate)
	if got, present := journal.SecurityLabels.Current[key]; !present || got != nil || journal.SecurityLabels.Originals[key] != original {
		t.Fatal("candidate recorder replaced first committed predecessor")
	}
	fresh := key
	fresh.Object.ObjectID++
	journal.RecordSecurityLabel(base, fresh, next)
	if got, present := journal.SecurityLabels.Originals[fresh]; !present || got != nil {
		t.Fatal("new sequence lost committed absent association")
	}
	clone := journal.Clone()
	clone.RecordSecurityLabel(later, fresh, original)
	if clone.SecurityLabels.Originals[fresh] != nil || clone.SecurityLabels.Current[fresh] != original || journal.SecurityLabels.Current[fresh] != next {
		t.Fatal("clone/savepoint changed parent label maps or nil predecessor")
	}
}
