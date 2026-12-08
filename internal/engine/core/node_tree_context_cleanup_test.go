package core_test

import (
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/session"
)

// Session cleanup runs as the bootstrap role even when that role may not log in.
func TestNodeTreeExactRepresentationCleanupWithoutLogin(t *testing.T) {
	e := engine.New()
	s := enginetest.StartSession(t, e, nil)
	for _, q := range []string{"CREATE TEMP TABLE cleanup_owner(v integer CHECK (v > 0))", "ALTER ROLE postgres NOLOGIN"} {
		enginetest.SessionSQL(t, s, q)
	}
	s.RequestEnd(session.CleanClose)
	if err := s.WaitEnd(t.Context()); err != nil {
		t.Fatal(err)
	}
	for address, descriptor := range e.CatalogRead().Descriptors() {
		if descriptor.Name() == "cleanup_owner" {
			t.Fatal("ended session kept its TEMP relation", address)
		}
	}
}
