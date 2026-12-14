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

func TestExplicitUtilityRefusal(t *testing.T) {
	concurrent := parser.Position{Character: 1}
	for _, tc := range []struct {
		stmt    parser.Statement
		state   TxState
		inBlock bool
		want    string
	}{
		{&parser.CreateDatabaseStmt{}, TxActive, true, "25001 CREATE DATABASE cannot run inside a transaction block"},
		{&parser.CreateDatabaseStmt{}, TxImplicit, false, ""},
		{&parser.CreateTablespace{}, TxImplicit, true, "25001 CREATE TABLESPACE cannot run inside a transaction block"},
		{&parser.CreateIndex{Concurrent: concurrent}, TxImplicit, true, "25001 CREATE INDEX CONCURRENTLY cannot run inside a transaction block"},
		{&parser.DropIndex{Concurrent: concurrent}, TxActive, true, "25001 DROP INDEX CONCURRENTLY cannot run inside a transaction block"},
		{&parser.DropIndex{Concurrent: concurrent}, TxImplicit, false, ""},
		{&parser.CreateIndex{}, TxActive, true, "0A000 statement is unsupported in an explicit transaction"},
		{&parser.CreateRole{}, TxActive, true, "0A000 statement is unsupported in an explicit transaction"},
		{&parser.CreateRole{}, TxImplicit, true, ""},
		{&parser.CreateRole{}, TxIdle, false, ""},
	} {
		if got := sqlText(ExplicitUtilityRefusal(tc.stmt, tc.state, tc.inBlock)); got != tc.want {
			t.Fatalf("%T state %d inBlock %v: got %q", tc.stmt, tc.state, tc.inBlock, got)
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
		if stmt.SetsTablespace() {
			if got := sqlText(ExplicitUtilityRefusal(stmt, TxActive, true)); got != "25001 ALTER DATABASE SET TABLESPACE cannot run inside a transaction block" {
				t.Fatal("validated TABLESPACE block refusal", got)
			}
			if err := ExplicitUtilityRefusal(stmt, TxImplicit, false); err != nil {
				t.Fatal("standalone TABLESPACE", err)
			}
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
	if _, ddl := StatementTraits(call).EventCommand(); ddl || StatementTraits(&parser.CreateFunction{Procedure: true}).TransactionalSchemaUtility {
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
