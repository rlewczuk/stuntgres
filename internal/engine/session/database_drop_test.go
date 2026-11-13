package session

import (
	"stuntgres/internal/parser"
	"testing"
)

func TestDatabaseDropClassification(t *testing.T) {
	statement := &parser.DropDatabaseStmt{}
	if StatementTraits(statement).ModifyingTag() != "DROP DATABASE" || !StatementTraits(statement).ExplicitUtility || StatementTraits(statement).TransactionalSchemaUtility || StatementTraits(statement).Describe != DescribeOperation {
		t.Fatal("DROP lost closed utility classification")
	}
	if tag, enabled := StatementTraits(statement).EventCommand(); tag != "" || enabled {
		t.Fatal("cluster database DROP entered local event triggers")
	}
	for _, state := range []TxState{TxActive, TxImplicit} {
		err := ExplicitUtilityRefusal(statement, state, true)
		if err == nil || err.Error() != "stuntgres: DROP DATABASE cannot run inside a transaction block" {
			t.Fatal("DROP became transactional", state, err)
		}
	}
	if err := ExplicitUtilityRefusal(statement, TxImplicit, false); err != nil {
		t.Fatal(err)
	}
	if err := ReadOnlyRefusal(statement, true); err == nil || err.Error() != "stuntgres: cannot execute DROP DATABASE in a read-only transaction" {
		t.Fatal("DROP lost read-only classification", err)
	}
	tag, _, _, _ := StatementTraits(statement).Completion(TxIdle)
	if tag != "DROP DATABASE" {
		t.Fatal("DROP command tag", tag)
	}
}
