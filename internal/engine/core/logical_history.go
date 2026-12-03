package core

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/logical"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
)

// History records are appended at the publishers' callback-free installation
// points, under Engine.Mu, in the same order the commits become visible. A
// database without a logical slot keeps no history.

// logicalEffects returns the changes a publication commits: the owner's merged
// statements followed by the publishing statement's own. Prepared finishes
// carry their changes in the prepared entry instead.
func logicalEffects(op *session.Operation, phase *session.TwoPhasePublish, scope *StatementScope) []logical.Change {
	if phase != nil || op == nil || op.Session == nil || op.Session.Transactions == nil {
		return nil
	}
	owner := op.Session.Transactions
	if scope == nil || scope.Owner != owner {
		return owner.LogicalChanges
	}
	return owner.MergeLogicalChanges(scope.commit.LogicalChanges)
}

// journalChangesCatalog reports catalog writes, which PostgreSQL logs with the
// transaction's XID and decodes as an otherwise empty transaction. Sequence
// advancement alone is not such a write.
func journalChangesCatalog(c *session.Journal) bool {
	return c != nil && (len(c.Descriptors) != 0 || len(c.Names) != 0 || len(c.DefaultACLs.Current) != 0 || len(c.InitialPrivileges.Current) != 0 ||
		len(c.Storage) != 0 || len(c.Statistics) != 0 || c.Roles != nil || index.JournalOf(c.Indexes).Pending())
}

// logicalCommitIdentity is the XID, timestamp and replication origin of a
// commit, prepare or prepared-transaction finish.
type logicalCommitIdentity struct {
	xid    uint32
	stamp  int64
	origin uint32
}

// recordLogicalCommitLocked records an ordinary commit, or the COMMIT PREPARED
// of phase. PREPARE itself is recorded at installTwoPhaseLocked.
func (e *Engine) recordLogicalCommitLocked(commit logicalCommitIdentity, phase *session.TwoPhasePublish, changes []logical.Change, c *session.Journal) {
	if phase != nil {
		if !phase.Preparing {
			e.appendLogicalFinishLocked(phase.Entry, true, commit)
		}
		return
	}
	e.appendLogicalCommitLocked(commit, changes, journalChangesCatalog(c))
}

// appendLogicalCommitLocked records a committed transaction with captured
// changes, catalog writes or an existing journal anchor.
func (e *Engine) appendLogicalCommitLocked(commit logicalCommitIdentity, changes []logical.Change, catalogWrites bool) {
	if !e.Cluster.logicalCaptureLocked() || commit.xid == 0 || len(changes) == 0 && !catalogWrites && e.logicalHistory.Active(commit.xid) == nil {
		return
	}
	txn := e.logicalTransactionLocked(commit.xid, changes)
	e.logicalHistory.Append(logical.Record{Kind: logical.Commit, LSN: e.Cluster.logical.lsn.Allocate(), Time: commit.stamp, Origin: commit.origin, Txn: txn})
}

// appendLogicalPrepareLocked records PREPARE TRANSACTION and keeps the immutable
// descriptor on the entry for its later COMMIT or ROLLBACK PREPARED. A genuine
// journal anchor still needs both boundaries when rollback removed every effect.
func (e *Engine) appendLogicalPrepareLocked(entry *session.TwoPhaseTransaction, prepare logicalCommitIdentity) {
	if !e.Cluster.logicalCaptureLocked() ||
		prepare.xid == 0 ||
		len(entry.LogicalChanges) == 0 && !journalChangesCatalog(entry.Catalog) && e.logicalHistory.Active(prepare.xid) == nil {
		return
	}
	txn := e.logicalTransactionLocked(prepare.xid, entry.LogicalChanges)
	txn.GID, txn.PrepareTime = entry.GID, prepare.stamp
	txn.PrepareLSN = e.Cluster.logical.lsn.Allocate()
	entry.LogicalTxn = txn
	e.logicalHistory.Append(logical.Record{Kind: logical.Prepare, LSN: txn.PrepareLSN, Time: prepare.stamp, Origin: prepare.origin, Txn: txn})
}

// appendLogicalFinishLocked records COMMIT PREPARED or ROLLBACK PREPARED of a
// prepared transaction whose PREPARE was recorded.
func (e *Engine) appendLogicalFinishLocked(entry *session.TwoPhaseTransaction, commit bool, finish logicalCommitIdentity) {
	if !e.Cluster.logicalCaptureLocked() || entry == nil || entry.LogicalTxn == nil {
		return
	}
	kind := logical.RollbackPrepared
	if commit {
		kind = logical.CommitPrepared
	}
	e.logicalHistory.Append(logical.Record{Kind: kind, LSN: e.Cluster.logical.lsn.Allocate(), Time: finish.stamp, Origin: finish.origin, Txn: entry.LogicalTxn})
}

func (e *Engine) logicalTransactionLocked(xid uint32, changes []logical.Change) *logical.Transaction {
	first := uint64(0)
	if anchor := e.logicalHistory.Active(xid); anchor != nil {
		first = anchor.FirstLSN
	}
	if first == 0 && len(changes) != 0 {
		first = changes[0].LSN
	}
	if first == 0 {
		first = e.Cluster.logical.lsn.Allocate()
	}
	txn := &logical.Transaction{XID: xid, FirstLSN: first, Changes: changes[:len(changes):len(changes)]}
	return txn
}

// captureLogicalInitialRowsLocked records CREATE TABLE AS rows as inserts into
// the new table. view includes the staged relation.
func (e *Engine) captureLogicalInitialRowsLocked(view catalog.Read, d *catalog.Relation, versions []storage.RowVersion, ref ids.TxRef) []logical.Change {
	if !e.Cluster.logicalCaptureLocked() {
		return nil
	}
	relation := logicalRelationOf(view, d)
	if relation == nil {
		return nil
	}
	changes := make([]logical.Change, len(versions))
	for i, version := range versions {
		changes[i] = *ownLogicalChange(logical.Change{LSN: e.Cluster.logical.lsn.Allocate(), Kind: logical.Insert, Relation: relation, New: version.Values})
		e.appendLogicalEventLocked(ref, logical.RowEvent, &changes[i])
	}
	return changes
}
