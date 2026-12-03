package session

import "stuntgres/internal/engine/logical"

// MergeLogicalChanges returns t's captured changes followed by changes. It may
// append into the spare capacity of t's slice; savepoint marks keep clipped
// copies.
func (t *TransactionOwner) MergeLogicalChanges(changes []logical.Change) []logical.Change {
	if len(t.LogicalChanges) == 0 {
		return changes
	}
	return append(t.LogicalChanges, changes...)
}

// MergeCommitEffects returns t's commit effects followed by e's, merged as
// MergeNotifications and MergeLogicalChanges merge them.
func (t *TransactionOwner) MergeCommitEffects(e CommitEffects) CommitEffects {
	actions, events := t.MergeNotifications(e.NotificationActions, e.NotificationEvents)
	return CommitEffects{NotificationActions: actions, NotificationEvents: events, LogicalChanges: t.MergeLogicalChanges(e.LogicalChanges)}
}
