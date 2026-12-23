package session

import (
	"testing"

	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

func sqlText(err error) string {
	if err == nil {
		return ""
	}
	e := err.(*sqlstate.Error)
	return e.Code + " " + e.Message
}

func TestReadOnlyRefusal(t *testing.T) {
	if err := ReadOnlyRefusal(&parser.CreateTable{}, true); sqlText(err) != "25006 cannot execute CREATE TABLE in a read-only transaction" {
		t.Fatal(err)
	}
	if err := ReadOnlyRefusal(&parser.CreateTable{}, false); err != nil {
		t.Fatal(err)
	}
	if err := ReadOnlyRefusal(&parser.Insert{}, true); err != nil || !StatementTraits(&parser.Insert{}).ReadOnlyExempt {
		t.Fatal("DML checks its own targets", err)
	}
	if err := ReadOnlyRefusal(&parser.Listen{}, true); err != nil {
		t.Fatal("non-modifying utility", err)
	}
}

func TestStatementTraitsOutsideBlock(t *testing.T) {
	concurrent := parser.Position{Character: 1}
	for _, tc := range []struct {
		stmt parser.Statement
		want string
		late bool
	}{
		{&parser.CreateDatabaseStmt{}, "CREATE DATABASE", false},
		{&parser.CreateTablespace{}, "CREATE TABLESPACE", false},
		{&parser.CreateIndex{Concurrent: concurrent}, "CREATE INDEX CONCURRENTLY", false},
		{&parser.DropIndex{Concurrent: concurrent}, "DROP INDEX CONCURRENTLY", true},
		{&parser.CreateIndex{}, "", false},
		{&parser.CreateRole{}, "", false},
	} {
		if traits := StatementTraits(tc.stmt); traits.OutsideBlock != tc.want || traits.LateBlockCheck != tc.late {
			t.Fatalf("%T: outside block %q late %v", tc.stmt, traits.OutsideBlock, traits.LateBlockCheck)
		}
	}
}

func TestDatabaseAlterClassification(t *testing.T) {
	for _, stmt := range []*parser.AlterDatabaseStmt{
		{Action: parser.AlterDatabaseStmtActionRename},
		{Action: parser.AlterDatabaseStmtActionRefresh},
		{Action: parser.AlterDatabaseStmtActionOptions, Options: []parser.DatabaseOption{{Name: "is_template", Value: "true"}}},
		{Action: parser.AlterDatabaseStmtActionOptions, Options: []parser.DatabaseOption{{Name: "tablespace", Value: "pg_default"}}},
		{Action: parser.AlterDatabaseStmtActionTablespace, Tablespace: "pg_default"},
	} {
		if !StatementTraits(stmt).ExplicitUtility || StatementTraits(stmt).TransactionalSchemaUtility == stmt.SetsTablespace() {
			t.Fatal("database utility classification", stmt)
		}
		if got := sqlText(ReadOnlyRefusal(stmt, true)); got != "25006 cannot execute ALTER DATABASE in a read-only transaction" {
			t.Fatal("read-only priority", got)
		}
		if StatementTraits(stmt).Describe != DescribeOperation {
			t.Fatal("database Prepare must remain effect-free", stmt)
		}
		// Only the executor's validated TABLESPACE branch invokes block
		// refusal. Other database forms remain transactional utilities.
		if traits := StatementTraits(stmt); stmt.SetsTablespace() && (traits.OutsideBlock != "ALTER DATABASE SET TABLESPACE" || !traits.LateBlockCheck) {
			t.Fatal("validated TABLESPACE block refusal", traits.OutsideBlock)
		}
	}
}

func TestStatementPhases(t *testing.T) {
	call := &parser.Call{}
	analyze := &parser.Analyze{}
	if !StatementTraits(analyze).SnapshotStatement || !StatementTraits(analyze).ReplacementRead || StatementTraits(analyze).SnapshotTargetAdmission || StatementTraits(analyze).Describe != DescribeOperation || StatementTraits(analyze).ModifyingTag() != "" {
		t.Fatal("ANALYZE phase classification")
	}
	if tag, counted, insert, ok := StatementTraits(analyze).Completion(TxIdle); tag != "ANALYZE" || counted || insert || !ok {
		t.Fatal(tag, counted, insert, ok)
	}
	if err := ReadOnlyRefusal(analyze, true); err != nil {
		t.Fatal("ANALYZE is permitted in read-only transactions", err)
	}
	if !StatementTraits(call).SnapshotStatement || !StatementTraits(call).ReplacementRead || StatementTraits(call).SnapshotTargetAdmission || StatementTraits(call).Describe != describeAnalyzed || StatementTraits(call).DescribeAfterSnapshot || !StatementTraits(call).PreparableBody || !StatementTraits(call).ProtocolPlanned || ProtocolPlainSelect(call) || ProtocolHasRows(call, nil) || !StatementTraits(call).ReadOnlyExempt || StatementTraits(call).ModifyingTag() != "" {
		t.Fatal("CALL phase classification")
	}
	if tag, counted, insert, ok := StatementTraits(call).Completion(TxIdle); tag != "CALL" || counted || insert || !ok {
		t.Fatal(tag, counted, insert, ok)
	}
	if _, ddl := StatementTraits(call).EventCommand(); ddl {
		t.Fatal("CALL expanded DDL admission")
	}
	for _, stmt := range []parser.Statement{&parser.CreateLanguage{}, &parser.AlterLanguage{}, &parser.DropLanguage{}} {
		if !StatementTraits(stmt).TransactionalSchemaUtility {
			t.Fatalf("%T missing from the transactional definition journal", stmt)
		}
	}
	if !StatementTraits(&parser.Select{}).SnapshotStatement || StatementTraits(&parser.CreateTable{}).SnapshotStatement {
		t.Fatal("snapshot statements")
	}
	if !StatementTraits(&parser.Copy{From: true}).SnapshotTargetAdmission || StatementTraits(&parser.Copy{}).SnapshotTargetAdmission || !StatementTraits(&parser.Merge{}).SnapshotTargetAdmission || StatementTraits(&parser.Select{}).SnapshotTargetAdmission {
		t.Fatal("snapshot target admission")
	}
	if !StatementTraits(&parser.Truncate{}).ReplacementRead || !StatementTraits(&parser.Comment{Kind: parser.CommentColumn}).ReplacementRead || !StatementTraits(&parser.Comment{Kind: parser.CommentView}).ReplacementRead || !StatementTraits(&parser.Comment{Kind: parser.CommentMaterializedView}).ReplacementRead || !StatementTraits(&parser.Comment{Kind: parser.CommentConstraint}).ReplacementRead || StatementTraits(&parser.Comment{Kind: parser.CommentSequence}).ReplacementRead || StatementTraits(&parser.CreateTable{}).ReplacementRead {
		t.Fatal("replacement reads")
	}
	for stmt, want := range map[parser.Statement]DescribeClass{
		&parser.Notify{}:         DescribeEmpty,
		&parser.SetConstraints{}: DescribeEmpty,
		&parser.Vacuum{}:         DescribeOperation,
		&parser.Analyze{}:        DescribeOperation,
		&parser.AlterOwner{Kind: parser.AlterOwnerKindDomain}: DescribeOperation,
		&parser.AlterOwner{Kind: parser.AlterOwnerKindTable}:  describeAnalyzed,
		&parser.CreateTrigger{}:                               describeAnalyzed,
		&parser.Select{}:                                      describeAnalyzed,
	} {
		if got := StatementTraits(stmt).Describe; got != want {
			t.Fatalf("%T %+v: got %d", stmt, stmt, got)
		}
	}
	if !StatementTraits(&parser.CreateTrigger{}).DescribeAfterSnapshot || StatementTraits(&parser.Select{}).DescribeAfterSnapshot {
		t.Fatal("describe after snapshot")
	}
}
