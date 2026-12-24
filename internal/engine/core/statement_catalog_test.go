package core

import (
	"testing"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/session"
)

// What each accessor of a statement's pending catalog changes returns, and
// which journal a write reaches.
func TestStatementCatalogAccessors(t *testing.T) {
	journal := func() *session.Journal {
		j := session.NewJournal()
		j.ParameterWritten = true
		return j
	}
	for _, c := range []struct {
		name        string
		transaction *session.Journal
		own         func(transaction *session.Journal) *session.Journal
		changes     bool
	}{
		{"nothing", nil, func(*session.Journal) *session.Journal { return nil }, false},
		{"transaction", journal(), func(*session.Journal) *session.Journal { return nil }, false},
		{"own", nil, func(*session.Journal) *session.Journal { return journal() }, true},
		{"both", journal(), func(*session.Journal) *session.Journal { return journal() }, true},
		// The state after a caught exception.
		{"transaction's as own", journal(), func(j *session.Journal) *session.Journal { return j }, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			owner := &session.TransactionOwner{TransactionEffects: session.EffectsWithJournal(c.transaction)}
			own := c.own(c.transaction)
			scope := &StatementScope{Owner: owner}
			scope.InstallCatalog(own)
			pending := own
			if pending == nil {
				pending = c.transaction
			}
			if scope.StatementCatalog() != own || scope.PendingCatalog() != pending || scope.StatementChangesCatalog() != c.changes {
				t.Fatalf("own %p, pending %p, changes %v", scope.StatementCatalog(), scope.PendingCatalog(), scope.StatementChangesCatalog())
			}
			candidate := scope.CandidateCatalog()
			if own != nil && candidate != own || own == nil && (candidate == nil || candidate == c.transaction) {
				t.Fatalf("candidate %p of own %p and transaction %p", candidate, own, c.transaction)
			}
			if candidate.ParameterWritten != (pending != nil) {
				t.Fatal("the candidate lacks the pending changes")
			}
			if scope.StatementCatalog() != own {
				t.Fatal("a candidate was installed")
			}
			edited := scope.EditCatalog()
			if own != nil && edited != own || edited == nil || edited.ParameterWritten != (pending != nil) {
				t.Fatal("not a journal of the statement with the pending changes")
			}
			if scope.StatementCatalog() != edited || scope.EditCatalog() != edited || scope.PendingCatalog() != edited {
				t.Fatal("the edited journal is not the statement's")
			}
			if owner.Journal() != c.transaction {
				t.Fatal("a statement's change reached the transaction")
			}
		})
	}
}

// A role commit of another session rebases the pending roles in the journal
// that holds them; it does not make the statement one that changes the catalog.
func TestRebaseOperationRolesKeepsOwner(t *testing.T) {
	base, next := &access.RoleRecord{}, &access.RoleRecord{}
	for _, inStatement := range []bool{false, true} {
		transaction, own := session.NewJournal(), (*session.Journal)(nil)
		if inStatement {
			own = session.NewJournal()
		}
		owner := &session.TransactionOwner{TransactionEffects: session.EffectsWithJournal(transaction)}
		scope := &StatementScope{Owner: owner}
		scope.InstallCatalog(own)
		op := &session.Operation{Session: &session.Session{Transactions: owner}, Lease: &session.StatementLease{Statement: scope}}
		e := &Engine{RoleStore: &access.RoleStore{Published: base}}
		pending := OperationCatalog(op)
		e.rebaseOperationRolesLocked(op, next)
		if got := OperationCatalog(op); got == pending || got.Roles != next || got.RolesBase != base || got.OverlayIdentity() != pending.OverlayIdentity() {
			t.Fatalf("in statement %v: the pending roles are not the rebased ones of the same overlay", inStatement)
		}
		if (scope.StatementCatalog() != nil) != inStatement || (owner.Journal() == transaction) != inStatement {
			t.Fatalf("in statement %v: rebased the wrong journal", inStatement)
		}
	}
}
