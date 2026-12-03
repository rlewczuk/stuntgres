package core

import (
	"errors"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/logical"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
)

func (e *Engine) publishWrites(
	op *session.Operation,
	ref ids.TxRef,
	writes map[ids.ObjectAddress][]storage.RowVersion,
	deletes map[ids.ObjectAddress]*visibility.PrivateDeletes,
	scope *StatementScope,
) error {
	owner := session.TxOwnerOf(ref)
	if op == nil ||
		op.Self != op ||
		op.Session == nil ||
		op.Session.Transactions == nil ||
		owner == nil ||
		ref.Domain() != DomainOf(e) ||
		ref.Session() != op.Session.SessionToken ||
		owner != op.Session.Transactions ||
		ref.ID() == 0 ||
		ref != owner.Ref {
		return errors.New("stuntgres: foreign or stale publication transaction")
	}
	if owner.State != session.TxActive && owner.State != session.TxImplicit {
		return errors.New("stuntgres: inactive publication transaction")
	}
	var authority *session.CatalogAuthority
	if scope != nil {
		authority = scope.CatalogAuthority
	}
	owner.Mu.Lock()
	changes := owner.Catalog
	owner.Mu.Unlock()
	return e.publishRows(op, ref, writes, deletes, changes, authority, scope)
}

func (e *Engine) publishRows(
	op *session.Operation,
	ref ids.TxRef,
	writes map[ids.ObjectAddress][]storage.RowVersion,
	deletes map[ids.ObjectAddress]*visibility.PrivateDeletes,
	c *session.Journal,
	authority *session.CatalogAuthority,
	scope *StatementScope,
) error {
	var err error
	writes, deletes, c, err = e.prepareTemporaryCommit(op, ref, writes, deletes, c, scope)
	if err != nil {
		return err
	}
	return e.publishTransaction(op, ref, writes, deletes, c, authority, nil, scope)
}

// A reserved empty container is not a write. PREPARE is the explicit exception:
// even an otherwise empty prepared transaction needs a retained public identity.
func publishNeedsXID(
	writes map[ids.ObjectAddress][]storage.RowVersion,
	deletes map[ids.ObjectAddress]*visibility.PrivateDeletes,
	c *session.Journal,
	phase *session.TwoPhasePublish,
) bool {
	if phase != nil && phase.Preparing {
		return true
	}
	if c != nil && (len(c.Descriptors) != 0 || len(c.Names) != 0 || len(c.DefaultACLs.Current) != 0 || len(c.InitialPrivileges.Current) != 0 ||
		len(c.Generators) != 0 || len(c.Storage) != 0 || len(c.Statistics) != 0 || c.Roles != nil ||
		index.JournalOf(c.Indexes).Pending()) {
		return true
	}
	for _, rows := range writes {
		if len(rows) != 0 {
			return true
		}
	}
	for _, deletion := range deletes {
		if deletion != nil && len(deletion.Rows) != 0 {
			return true
		}
	}
	return false
}

// publishTransaction publishes one transaction's private rows, catalog
// journal and queued effects (notifications, logical changes, origin
// progress, statistics). phase is nil for an ordinary commit, has Preparing
// set for PREPARE TRANSACTION, and otherwise names the two-phase entry that
// COMMIT PREPARED publishes. Engine.Mu is not held on entry or on return.
func (e *Engine) publishTransaction(
	op *session.Operation,
	ref ids.TxRef,
	writes map[ids.ObjectAddress][]storage.RowVersion,
	deletes map[ids.ObjectAddress]*visibility.PrivateDeletes,
	c *session.Journal,
	authority *session.CatalogAuthority,
	phase *session.TwoPhasePublish,
	scope *StatementScope,
) error {
	materialize := phase == nil || !phase.Preparing
	actions, events, err := notificationEffects(op, ref, phase, scope)
	if err != nil {
		return err
	}
	changes := logicalEffects(op, phase, scope)
	if len(events) != 0 || publishNeedsXID(writes, deletes, c, phase) {
		e.Mu.Lock()
		var err error
		if phase != nil && !phase.Preparing {
			// The detached identity is not the original session's current child.
			// Never inspect or mark that foreign owner's reused savepoint stack.
			err = e.AssignTopTransactionXIDLocked(ref)
		} else {
			err = e.AssignTransactionXIDLocked(ref)
		}
		e.Mu.Unlock()
		if err != nil {
			return err
		}
	}
	if len(writes) == 0 && len(deletes) == 0 && c == nil {
		return e.publishEmptyTransaction(op, ref, authority, phase, scope, actions, events, changes)
	}
	input, output := op.EffectiveSettings().Presentation()
	if scope != nil {
		input, output = scope.Input, scope.Output
	}
	sourceCatalog := c
	// Both owners mutate physical placement only under Engine.Mu. Unlike SQL
	// savepoint state, this revision never rewinds within an incarnation.
	e.Mu.Lock()
	ginRevision := publishGinRevision(ref, phase)
	var ginAccepted map[ids.ObjectAddress][]storage.RowVersion
	var ginJournal *session.Journal
	if phase != nil && !phase.Preparing {
		ginAccepted, ginJournal = phase.Entry.Writes, phase.Entry.Catalog
	} else {
		owner := session.TxOwnerOf(ref)
		ginAccepted, ginJournal = owner.Writes, owner.Catalog
	}
	e.Mu.Unlock()
	var ginInsert *RestoreInsertCapture
	if replay, ok := op.ReplaySlot.(*restoreReplay); ok && replay.Run.StagingEffects && replay.Ambient.InsertAuthority {
		ginInsert = replay.Statement.GinInsert
	}
	// Before the first physical cleanup, no accepted output can have advanced
	// to main placement. Keep that ordinary publication path free of alias
	// normalization and its extra cancellation polls: the final locked operation
	// preflight remains the installation boundary.
	if ginRevision != 0 {
		writes, err = index.ReconcileGinWrites(op.Context(), writes, ginAccepted)
		if err != nil {
			return err
		}
		sourceCatalog = index.ReconcileGinJournal(sourceCatalog, ginJournal)
	}
	r := publishRun{
		e: e, op: op, ref: ref, writes: writes, deletes: deletes, c: c, authority: authority, phase: phase,
		scope: scope, materialize: materialize, actions: actions, events: events, changes: changes,
		input: input, output: output, sourceCatalog: sourceCatalog, ginRevision: ginRevision,
		ginInsert: ginInsert,
	}
	for {
		r.publishAttempt = publishAttempt{}
		if err := r.beginAttempt(); err != nil {
			return err
		}
		r.e.Mu.Lock()
		verdict, err := r.captureLocked()
		r.e.Mu.Unlock()
		if verdict == publishRetry {
			continue
		}
		if verdict == publishDone {
			return err
		}
		if err := r.preparePublish(); err != nil {
			return err
		}
		verdict, err = r.publishAtFence()
		if verdict == publishDone {
			return err
		}
	}
}

// publishEmptyTransaction is publishTransaction for a transaction with no
// private rows and no catalog journal: it publishes the queued
// notifications, logical changes, origin progress, statistics and two-phase
// state. Engine.Mu is not held on entry or on return.
func (e *Engine) publishEmptyTransaction(
	op *session.Operation,
	ref ids.TxRef,
	authority *session.CatalogAuthority,
	phase *session.TwoPhasePublish,
	scope *StatementScope,
	actions []session.NotificationAction,
	events []session.Notification,
	changes []logical.Change,
) error {
	remoteSettled := false
	for {
		notifications := e.prepareNotificationPublish(op.Session, actions, events)
	emptyFence:
		e.Mu.Lock()
		if scope != nil {
			if err := scope.validateSepgsqlObservations(e.Catalog.State); err != nil {
				e.Mu.Unlock()
				return err
			}
		}
		if scope != nil {
			if err := scope.validateInheritanceRelationshipsLocked(e); err != nil {
				e.Mu.Unlock()
				return err
			}
		}
		op.Session.Mu.Lock()
		err := PublishOperationLocked(e, op)
		if err == nil && ref.Epoch() != e.Catalog.State.Epoch() {
			err = ids.ErrCatalogReplaced
		}
		if err == nil {
			err = e.catalogAuthorityPreflightLocked(authority, nil)
		}
		if err == nil {
			err = e.twoPhasePublishPreflightLocked(op, phase)
		}
		if err == nil && op.DiscardRoleResetPending() {
			err = session.ValidateRoleResetLocked(op.Session.Authorization, op.DiscardRoleReset, e.RoleStore.PublishedRead(&e.Catalog.Owner, e.Catalog.Current()))
		}
		if err == nil {
			err = e.Visibility.SerializablePrecommitLocked(ref)
		}
		if err != nil {
			op.Session.Mu.Unlock()
			e.Mu.Unlock()
			return err
		}
		if !e.Cluster.notificationPublishUnchangedLocked(notifications) {
			op.Session.Mu.Unlock()
			e.Mu.Unlock()
			if remoteSettled {
				return catalog.Conflict{}
			}
			continue
		}
		if err := notificationPublishError(notifications); err != nil {
			op.Session.Mu.Unlock()
			e.Mu.Unlock()
			return err
		}
		if phase == nil && !remoteSettled && foreignPending(session.TxOwnerOf(ref)) {
			op.Session.Mu.Unlock()
			e.Mu.Unlock()
			if scope != nil {
				if err := scope.finishForeignStatements(nil); err != nil {
					return err
				}
			}
			if err := commitForeign(session.TxOwnerOf(ref), op.Context(), ref); err != nil {
				return err
			}
			remoteSettled = true
			goto emptyFence
		}
		// Every replacement and veto precedes this first installation.
		if phase != nil && phase.Preparing {
			e.installTwoPhaseLocked(phase)
		} else {
			e.Cluster.installNotificationPublishLocked(notifications)
			e.Visibility.SerializableCommittedLocked(ref, e.Visibility.CommitSeq())
			commit, _ := e.recordOriginCommitLocked(ref, op.Session)
			e.recordLogicalCommitLocked(commit, phase, changes, nil)
			publishTransactionStats(e, op.Session, ref, phase, scope)
			e.finishTwoPhaseLocked(phase)
			op.FinishDiscardRoleResetLocked()
		}
		op.Session.Mu.Unlock()
		e.Mu.Unlock()
		return nil
	}
}

// Caller holds Session.mu; row/catalog publication additionally holds Engine.mu.
func PublishOperationLocked(e *Engine, op *session.Operation) error {
	return session.PublicationOperationLocked(DomainOf(e), op)
}

// Called with Engine.Mu, including for a detached claimed finisher.
func publishGinRevision(ref ids.TxRef, phase *session.TwoPhasePublish) uint64 {
	if phase != nil && !phase.Preparing {
		return phase.Entry.GinRevision
	}
	return session.TxOwnerOf(ref).GinRevision
}
