package session

import (
	"stuntgres/internal/parser"
	"testing"
)

func TestTransactionalDefinitionAdmission(t *testing.T) {
	for _, tc := range []struct {
		stmt parser.Statement
		tag  string
	}{
		{&parser.CreateAccessMethod{}, "CREATE ACCESS METHOD"},
		{&parser.DropAccessMethod{}, "DROP ACCESS METHOD"},
		{&parser.CreateOperatorFamily{}, "CREATE OPERATOR FAMILY"},
		{&parser.AlterOperatorFamily{}, "ALTER OPERATOR FAMILY"},
		{&parser.DropOperatorFamily{}, "DROP OPERATOR FAMILY"},
		{&parser.CreateOperatorClass{}, "CREATE OPERATOR CLASS"},
		{&parser.AlterOperatorClass{}, "ALTER OPERATOR CLASS"},
		{&parser.DropOperatorClass{}, "DROP OPERATOR CLASS"},
		{&parser.CreateFunction{Procedure: true}, "CREATE PROCEDURE"},
	} {
		t.Run(tc.tag, func(t *testing.T) {
			if !StatementTraits(tc.stmt).TransactionalSchemaUtility {
				t.Error("definition missing from transactional admission")
			}
			if !StatementTraits(tc.stmt).ExplicitUtility {
				t.Error("lost utility classification")
			}
			if got := StatementTraits(tc.stmt).Describe; got != DescribeOperation {
				t.Errorf("Describe class %v, want quiet operation", got)
			}
			if StatementTraits(tc.stmt).DescribeAfterSnapshot {
				t.Error("utility requires effectful post-snapshot analysis")
			}
			if got := sqlText(ReadOnlyRefusal(tc.stmt, true)); got != "25006 cannot execute "+tc.tag+" in a read-only transaction" {
				t.Error(got)
			}
			if err := ReadOnlyRefusal(tc.stmt, false); err != nil {
				t.Error(err)
			}
		})
	}
	for _, stmt := range []parser.Statement{&parser.CreateRole{}, &parser.CreateDatabaseStmt{}, &parser.CreateTablespace{}, &parser.CreateIndex{}, &parser.DropIndex{}} {
		if StatementTraits(stmt).TransactionalSchemaUtility {
			t.Errorf("widened unrelated admission: %T", stmt)
		}
	}
}
