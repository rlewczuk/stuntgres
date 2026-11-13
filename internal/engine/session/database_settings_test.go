package session_test

import (
	"testing"

	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
)

func TestDatabaseSettingsClassification(t *testing.T) {
	for _, s := range []*parser.AlterDatabaseSettings{{Set: &parser.Set{}}, {Reset: &parser.Reset{}}, {Reset: &parser.Reset{All: true}}, {Set: &parser.Set{}, FromCurrent: true}} {
		base, counted, insert, ok := session.StatementTraits(s).Completion(session.TxState(0))
		if !ok || base != "ALTER DATABASE" || counted || insert || session.StatementTraits(s).ModifyingTag() != "ALTER DATABASE" || !session.StatementTraits(s).ExplicitUtility {
			t.Fatal("database settings utility classification", base, counted, insert, ok)
		}
		if tag, supported := session.StatementTraits(s).EventCommand(); supported || tag != "" {
			t.Fatal("database settings admitted event trigger", tag)
		}
	}
}
