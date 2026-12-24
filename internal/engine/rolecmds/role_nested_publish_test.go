package rolecmds_test

import (
	"context"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/session"
)

// Role commands of a routine leave the committed role record untouched until
// their statement ends, and its end publishes all of them together.
func TestRoleNestedPublication(t *testing.T) {
	const commands = "CREATE ROLE nested_new; ALTER ROLE nested_a CREATEDB; GRANT nested_a TO nested_new; DROP ROLE nested_b; "
	for _, c := range []struct {
		name, body string
		kept       bool
	}{
		{"completed", "BEGIN " + commands + "PERFORM 1 FROM nested_gate; END", true},
		{"caught", "BEGIN BEGIN " + commands + "PERFORM 1 FROM nested_gate; RAISE division_by_zero; EXCEPTION WHEN division_by_zero THEN NULL; END; END", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := engine.New()
			s, holder := enginetest.StartSession(t, e, nil), enginetest.StartSession(t, e, nil)
			for _, q := range []string{"CREATE TABLE nested_gate(i int)", "CREATE ROLE nested_a", "CREATE ROLE nested_b"} {
				enginetest.SessionSQL(t, s, q)
			}
			published := func() any {
				e.Mu.Lock()
				defer e.Mu.Unlock()
				return e.RoleStore.Published
			}
			before := published()
			gate := enginetest.TransactionBegin(t, holder)
			enginetest.SessionSQL(t, holder, "LOCK TABLE nested_gate IN ACCESS EXCLUSIVE MODE")
			done := enginetest.LockAsync(e, s, context.Background(), "DO $$"+c.body+"$$", false)
			enginetest.LockPending(t, e, 1)
			during := published()
			enginetest.TransactionEnd(t, holder, gate, false)
			enginetest.LockAwait(t, done, nil)
			if during != before {
				t.Error("a nested role command published its record before the statement ended")
			}
			if s.Transactions.State != session.TxIdle || s.Transactions.Journal() != nil {
				t.Error("the statement left a pending journal")
			}
			if c.kept == (published() == before) {
				t.Errorf("published record changed=%v, want %v", !c.kept, c.kept)
			}
			roles := e.Roles()
			_, created := roles.Lookup("nested_new")
			altered, _ := roles.Lookup("nested_a")
			_, retained := roles.Lookup("nested_b")
			if created != c.kept || altered.CreateDB != c.kept || retained == c.kept {
				t.Errorf("created=%v altered=%v retained=%v after kept=%v", created, altered.CreateDB, retained, c.kept)
			}
		})
	}
}
