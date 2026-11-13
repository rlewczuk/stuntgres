package enginetests

import (
	"testing"

	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
)

func TestClusterUtilityClassification(t *testing.T) {
	for _, c := range []*parser.Cluster{{}, {Table: parser.ObjectName{Parts: []parser.Identifier{{Text: "t"}}}}} {
		if session.StatementTraits(c).SnapshotStatement || session.StatementTraits(c).SnapshotTargetAdmission || session.StatementTraits(c).ReplacementRead || session.StatementTraits(c).Describe != session.DescribeOperation || session.StatementTraits(c).ModifyingTag() != "CLUSTER" || !session.StatementTraits(c).ReadOnlyExempt {
			t.Fatal("CLUSTER admission classification", c)
		}
		if err := session.ReadOnlyRefusal(c, true); err != nil {
			t.Fatal(err)
		}
		if session.StatementTraits(c).TransactionalSchemaUtility != (len(c.Table.Parts) != 0) {
			t.Fatal("named versus bare journal ownership", c)
		}
		if _, eligible := session.StatementTraits(c).EventCommand(); eligible {
			t.Fatal("CLUSTER fabricated a DDL event")
		}
		if tag, counted, insert, ok := session.StatementTraits(c).Completion(session.TxIdle); tag != "CLUSTER" || counted || insert || !ok {
			t.Fatal(tag, counted, insert, ok)
		}
	}
}
