package core

import (
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/session"
)

// PendingCatalog includes earlier effects of this same utility, not just the
// transaction's predecessor. Nested callbacks and main DDL share this journal.
func (s *StatementScope) PendingCatalog() *session.Journal {
	if own := s.StatementCatalog(); own != nil {
		return own
	}
	return s.Owner.Journal()
}

// StatementCatalog returns the statement's own journal, or nil.
func (s *StatementScope) StatementCatalog() *session.Journal { return s.journal.Own() }

// StatementChangesCatalog reports whether the statement has pending catalog
// changes that its transaction does not have yet. After a caught exception the
// statement can hold the transaction's own journal, which adds nothing to it.
func (s *StatementScope) StatementChangesCatalog() bool {
	own := s.StatementCatalog()
	return own != nil && own != s.Owner.Journal()
}

// InstallCatalog makes j the statement's own journal.
func (s *StatementScope) InstallCatalog(j *session.Journal) { s.journal.Install(j) }

// CandidateCatalog returns a journal the statement may change: its own, else a
// clone of the pending one, which the caller installs once its change succeeded.
func (s *StatementScope) CandidateCatalog() *session.Journal {
	if own := s.StatementCatalog(); own != nil {
		return own
	}
	return s.PendingCatalog().Clone()
}

// EditCatalog returns the statement's own journal for changes in place. The
// first call installs a clone of the pending one.
func (s *StatementScope) EditCatalog() *session.Journal {
	j := s.CandidateCatalog()
	s.InstallCatalog(j)
	return j
}

// Only an already-completed standalone utility can skip ordinary Finish. A
// utility with a private catalog still owes atomic catalog/storage/row publication.
func (s *StatementScope) CompleteUtility() { s.Completed = s.StatementCatalog() == nil }

// CompleteUtilityOnSuccess completes the utility when its entry succeeded.
func (s *StatementScope) CompleteUtilityOnSuccess(err *error) {
	if *err == nil {
		s.CompleteUtility()
	}
}

// OperationCatalog returns the current unfinished statement's journal, falling
// back to its transaction owner after the statement detaches.
func OperationCatalog(op *session.Operation) *session.Journal {
	if op == nil || op.Session == nil || op.Session.Transactions == nil {
		return nil
	}
	if scope := ActiveScopeOfLease(op.Lease); scope != nil {
		return scope.PendingCatalog()
	}
	return op.Session.Transactions.Journal()
}

// installOperationCatalog makes journal, which holds a change of op, the own
// journal of op's statement. Only an operation without one, such as a native
// call, changes the transaction directly.
func installOperationCatalog(op *session.Operation, journal *session.Journal) {
	if scope := ActiveScopeOfLease(op.Lease); scope != nil {
		scope.InstallCatalog(journal)
		return
	}
	op.Session.Transactions.InstallJournal(journal)
}

// rebaseOperationRolesLocked moves the pending roles of op onto the published
// record, in the journal that holds them. A rebase is no change of the
// statement: a journal of its own would make every later statement look as if
// it had changed the catalog.
func (e *Engine) rebaseOperationRolesLocked(op *session.Operation, next *access.RoleRecord) {
	if scope := ActiveScopeOfLease(op.Lease); scope != nil {
		if own := scope.StatementCatalog(); own != nil {
			scope.InstallCatalog(own.RebaseRoles(next, e.RoleStore.Published))
			return
		}
	}
	op.Session.Transactions.RebaseJournalRoles(next, e.RoleStore.Published)
}

func (a AuthorizationView) PendingCatalog() *session.Journal {
	if a.Statement != nil && !a.Statement.Finished {
		return a.Statement.PendingCatalog()
	}
	if a.Session != nil && a.Session.Transactions != nil {
		return a.Session.Transactions.Journal()
	}
	return nil
}

// OverlayIdentity identifies the catalog overlay PendingCatalog holds. Retained
// analyses compare this, never the journal itself.
func (a AuthorizationView) OverlayIdentity() session.OverlayIdentity {
	return a.PendingCatalog().OverlayIdentity()
}
