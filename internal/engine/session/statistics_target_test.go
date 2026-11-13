package session

import (
	"testing"

	"stuntgres/internal/parser"
)

func TestStatisticsNDistinctCommandTag(t *testing.T) {
	for _, statement := range []parser.Statement{&parser.AlterStatisticsTarget{}, &parser.AlterStatisticsTarget{IfExists: true}, &parser.AlterStatisticsRename{}, &parser.AlterStatisticsSchema{}, &parser.AlterOwner{Kind: parser.AlterOwnerKindStatistics}} {
		tag, counted, insert, ok := StatementTraits(statement).Completion(0)
		if !ok || tag != "ALTER STATISTICS" || counted || insert {
			t.Fatalf("target command tag: %q counted=%v insert=%v admitted=%v", tag, counted, insert, ok)
		}
		if tag, eligible := StatementTraits(statement).EventCommand(); !eligible || tag != "ALTER STATISTICS" {
			t.Fatalf("target event classification: %q eligible=%v", tag, eligible)
		}
	}
}
