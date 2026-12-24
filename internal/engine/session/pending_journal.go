package session

import "stuntgres/internal/engine/access"

// StatementJournal holds the pending catalog journal a statement has of its
// own, or none. The zero value holds none.
type StatementJournal struct{ own *Journal }

// Own returns the statement's own journal, or nil.
func (s *StatementJournal) Own() *Journal { return s.own }

// Install makes j the statement's own journal; nil leaves it without one.
func (s *StatementJournal) Install(j *Journal) { s.own = j }

// Journal returns the transaction's private catalog changes, or nil. While a
// statement runs they lack its own: core's StatementScope.PendingCatalog has both.
func (e *TransactionEffects) Journal() *Journal { return e.journal }

// InstallJournal replaces the transaction's private catalog changes. It is for
// the end of a statement or transaction, a rollback to a mark and the physical
// cleanup of indexes: a running statement keeps its changes in its own journal.
func (e *TransactionEffects) InstallJournal(j *Journal) { e.journal = j }

// RebaseJournalRoles moves the transaction's pending roles onto base, the
// published record, while a statement runs. The catalog overlay stays the same.
func (e *TransactionEffects) RebaseJournalRoles(next, base *access.RoleRecord) {
	e.journal = e.journal.RebaseRoles(next, base)
}

// ProjectJournal attaches projected, the transaction's journal with the dense
// private roots of its snapshot, while a statement runs. The changes stay the same.
func (e *TransactionEffects) ProjectJournal(projected *Journal) { e.journal = projected }

// EffectsWithJournal returns the effects of a transaction that has only
// changed the catalog.
func EffectsWithJournal(j *Journal) TransactionEffects { return TransactionEffects{journal: j} }
