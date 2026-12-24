package core

import (
	"context"
	"errors"
	"maps"
	"slices"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/fdw"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/engine/visibility"
)

// An exception mark belongs to the admitted statement and the owner's existing
// chronological savepoint stack. It does not own publication, snapshots or IDs.
// Admission serializes it; provider callbacks below hold no publication mutex.
type plExceptionCheckpoint struct {
	scope                       *StatementScope
	owner                       *session.TransactionOwner
	serial                      uint64
	sepgsql                     access.SepgsqlObservationMark
	rows                        map[ids.ObjectAddress][]storage.RowVersion
	deletes                     map[ids.ObjectAddress]*visibility.PrivateDeletes
	discardedHeaps              []session.HeapDiscard
	replacing                   bool
	ownWrites                   map[ids.ObjectAddress][]storage.RowVersion
	ownDeletes                  map[ids.ObjectAddress]*visibility.PrivateDeletes
	pending                     pendingState
	foreignConstructions        map[ids.ObjectAddress]foreignConstructionCheckpoint
	EventCommand                *EventCommand
	eventState                  EventCommand
	completed, sessionCompleted bool
	foreignModifications        int
	holdPromotions              []*sqlCursor
	truncate                    *dml.TruncateScope
	viewCreation                *view.CreationScope
	materialized                *view.MaterializedRefreshScope
	disposed                    bool
}

// A failed provider cleanup makes every enclosing block ineligible to catch:
// handlers must never execute against a partly restored foreign transaction.
// Unwrap retains both the originating SQL diagnostic and secondary evidence.
func exceptionRows(rows map[ids.ObjectAddress][]storage.RowVersion) map[ids.ObjectAddress][]storage.RowVersion {
	copy := maps.Clone(rows)
	for a, rows := range copy {
		copy[a] = rows[:len(rows):len(rows)]
	}
	return copy
}
func exceptionDeletes(deletes map[ids.ObjectAddress]*visibility.PrivateDeletes) map[ids.ObjectAddress]*visibility.PrivateDeletes {
	copy := maps.Clone(deletes)
	for a, root := range copy {
		if root != nil {
			copy[a] = root.Clone()
		}
	}
	return copy
}
func exceptionForeignKeyActions(scope *dml.ForeignKeyActionScope) *dml.ForeignKeyActionScope {
	if scope == nil {
		return nil
	}
	copy := *scope
	copy.Admissions = maps.Clone(scope.Admissions)
	cloneJobs := func(jobs []dml.ForeignKeyJob) []dml.ForeignKeyJob {
		jobs = slices.Clone(jobs)
		for i := range jobs {
			jobs[i].ChildKey = slices.Clone(jobs[i].ChildKey)
		}
		return jobs
	}
	for a, admission := range scope.Admissions {
		if admission != nil {
			owned := *admission
			owned.Jobs = cloneJobs(owned.Jobs)
			copy.Admissions[a] = &owned
		}
	}
	copy.Transitions = slices.Clone(scope.Transitions)
	copy.Jobs = cloneJobs(scope.Jobs)
	return &copy
}
func exceptionIndexes(scope *index.Scope) *index.Scope {
	if scope == nil {
		return nil
	}
	copy := *scope
	copy.ExistingOutputs = maps.Clone(scope.ExistingOutputs)
	for a, outputs := range scope.ExistingOutputs {
		copy.ExistingOutputs[a] = maps.Clone(outputs)
	}
	copy.ConstraintModes.ByConstraint = maps.Clone(scope.ConstraintModes.ByConstraint)
	copy.ConstraintModes.Events = slices.Clone(scope.ConstraintModes.Events)
	return &copy
}

// checkpointPending writes the exception checkpoint copy of p into c.
// Lists and slots are cloned or capacity-fenced as before; the journal pointer
// is kept as it is (BeginPLException fences the live journal).
func checkpointPending(c, p *pendingState) {
	*c = *p
	c.foreignKeyActionsSlot = exceptionForeignKeyActions(p.foreignKeyActionsSlot)
	c.indexesSlot = exceptionIndexes(p.indexesSlot)
	c.multiEvents = slices.Clone(p.multiEvents)
	c.commit.NotificationActions = slices.Clone(p.commit.NotificationActions)
	c.commit.NotificationEvents = slices.Clone(p.commit.NotificationEvents)
	c.commit.LogicalChanges = p.commit.LogicalChanges[:len(p.commit.LogicalChanges):len(p.commit.LogicalChanges)]
	c.afterTriggers = cloneAfterState(p.afterTriggers)
	c.alterNames = maps.Clone(p.alterNames)
	c.CatalogAuthority = p.CatalogAuthority.Clone()
	c.consumedDrops = maps.Clone(p.consumedDrops)
	c.ForeignKeysSlot = p.ForeignKeysSlot.Clone()
}

// BeginPLException captures an unnamed, statement-owned exception checkpoint.
// The returned mark must be consumed once by EndPLException in LIFO order.
func (s *StatementScope) BeginPLException() (*plExceptionCheckpoint, error) {
	t := s.Owner
	t.Mu.Lock()
	if err := t.Validate(s.TxRef); err != nil {
		t.Mu.Unlock()
		return nil, err
	}
	if t.SavepointSerial == ^uint64(0) {
		t.Mu.Unlock()
		return nil, errors.New("stuntgres: foreign savepoint identity exhausted")
	}
	t.Stats.Take(&s.Stage.Stats)
	mark := captureSavepoint(t, "")
	mark.Invocation = s.Op.CaptureInvocation()
	mark.Internal = true
	mark.StatementCatalog = s.StatementCatalog()
	t.Mu.Unlock()
	s.ReleaseReplacementRead()
	if err := foreignSavepoint(t, s.Op.Context(), fdw.CreateMark, mark.Serial); err != nil {
		return nil, &proc.PLExceptionCleanupError{Primary: err, Cleanup: errors.New("exception mark acquisition failed")}
	}
	c := &plExceptionCheckpoint{
		scope:            s,
		owner:            t,
		serial:           mark.Serial,
		rows:             exceptionRows(s.Stage.Rows),
		deletes:          exceptionDeletes(s.Stage.Deletes),
		replacing:        s.Stage.Replacing,
		ownWrites:        exceptionRows(s.OwnWrites),
		ownDeletes:       exceptionDeletes(s.OwnDeletes),
		completed:        s.Completed,
		sessionCompleted: s.sessionCompleted,
	}
	if slot := s.foreignTablesSlot; slot != nil {
		c.foreignModifications = len(slot.modifications)
	}
	checkpointPending(&c.pending, &s.pendingState)
	c.discardedHeaps = s.Stage.DiscardedHeaps[:len(s.Stage.DiscardedHeaps):len(s.Stage.DiscardedHeaps)]
	c.sepgsql = s.MarkSepgsqlObservations()
	if slot := s.foreignTablesSlot; slot != nil {
		c.holdPromotions = slices.Clone(slot.holdPromotions)
	}
	c.foreignConstructions = s.checkpointForeignConstructions()
	c.EventCommand = s.EventCommand
	c.eventState = s.EventCommand.cloneState()
	c.truncate = s.truncateSlot.Clone()
	c.viewCreation = s.viewCreationSlot.Clone()
	c.materialized = s.MaterializedSlot.Clone()
	// A journal is COW at command boundaries. Fence an already-live statement
	// journal as well, so a nested utility cannot mutate its retained predecessor.
	if s.StatementCatalog() != nil {
		s.InstallCatalog(s.StatementCatalog().Clone())
	}
	t.Mu.Lock()
	t.Savepoints = append(t.Savepoints, mark)
	t.Mu.Unlock()
	return c, nil
}

// EndPLException releases the mark, restoring its effect suffix when rollback is
// true. Cleanup preserves primary and does not publish the enclosing statement.
func (s *StatementScope) EndPLException(c *plExceptionCheckpoint, rollback bool, primary error) error {
	if c == nil || c.scope != s || c.owner != s.Owner || c.disposed {
		return errors.New("stuntgres: foreign or disposed exception checkpoint")
	}
	t := s.Owner
	t.Mu.Lock()
	n := len(t.Savepoints) - 1
	if n < 0 || !t.Savepoints[n].Internal || t.Savepoints[n].Serial != c.serial {
		t.Mu.Unlock()
		return errors.New("stuntgres: exception checkpoints are not LIFO")
	}
	mark := t.Savepoints[n]
	t.Mu.Unlock()
	c.disposed = true
	s.ReleaseReplacementRead()
	var cleanup error
	release := fdw.ReleaseMark
	if rollback {
		s.Op.AwaitShutdownCancellation()
		// Modification resources belong to the failed suffix. Participant
		// statements stay enrolled: rollback/release their unnamed provider mark,
		// not the root statement or an unrelated live producer.
		if slot := s.foreignTablesSlot; slot != nil {
			for _, modification := range slot.modifications[c.foreignModifications:] {
				cleanup = errors.Join(cleanup, modification.End(context.WithoutCancel(s.Op.Context())))
			}
			clear(slot.modifications[c.foreignModifications:])
			slot.modifications = slot.modifications[:c.foreignModifications]
		}
		cleanup = errors.Join(cleanup, foreignSavepoint(t, s.Op.Context(), fdw.RollbackToMark, mark.Serial))
		release = fdw.ReleaseAbortedMark
	}
	if cleanup == nil {
		ctx := s.Op.Context()
		if !rollback {
			// Like other exception teardown, releasing a successful PL
			// mark must finish even if the caller has been canceled.
			ctx = context.WithoutCancel(ctx)
		}
		cleanup = foreignSavepoint(t, ctx, release, mark.Serial)
	}
	t.Mu.Lock()
	t.Stats.Take(&s.Stage.Stats)
	if rollback {
		e := s.Engine()
		e.Mu.Lock()
		keepJournal := c.pending.journal.Own()
		if keepJournal == nil {
			keepJournal = mark.Journal()
		}
		c.pending.journal.Install(e.discardWritesLocked(
			s.TxRef,
			t.Ticket,
			s.PendingCatalog(),
			s.Stage.Rows,
			c.rows,
			keepJournal,
			heapDiscardDifference(s.Stage.DiscardedHeaps, c.discardedHeaps),
		))
		e.Mu.Unlock()
		restoreSavepoint(t, mark, t.Session.Settings.PrepareSavepointRestore(mark.Settings))
		if mark.Invocation == nil {
			// A restricted mark refreshes the operation while restoring its own image.
			refreshPLInvocationSettings(s.Op)
		}
		retireStatsObjects(s.Engine(), t.Session, s.TxRef.Epoch(), false, s.StatementCatalog(), c.pending.journal.Own(), t.Journal())
		s.Stage.Rows, s.Stage.Deletes, s.Stage.Replacing = c.rows, c.deletes, c.replacing
		s.Stage.DiscardedHeaps = c.discardedHeaps
		s.Stage.Stats = nil
		s.OwnWrites, s.OwnDeletes = c.ownWrites, c.ownDeletes
		s.InstallCatalog(c.pending.journal.Own())
		s.CatalogAuthority = c.pending.CatalogAuthority
		s.RestoreSepgsqlObservations(c.sepgsql)
		s.restoreForeignConstructions(c.foreignConstructions)
		s.alterNames = c.pending.alterNames
		s.EventCommand = c.EventCommand
		if s.EventCommand != nil {
			*s.EventCommand = c.eventState
		}
		if c.pending.foreignKeyActionsSlot != nil && s.foreignKeyActionsSlot != nil {
			*s.foreignKeyActionsSlot = *c.pending.foreignKeyActionsSlot
		} else {
			s.foreignKeyActionsSlot = c.pending.foreignKeyActionsSlot
		}
		s.restoreAfter(c.pending.afterTriggers)
		if c.pending.indexesSlot != nil && s.indexesSlot != nil {
			*s.indexesSlot = *c.pending.indexesSlot
		} else {
			s.indexesSlot = c.pending.indexesSlot
		}
		s.truncateSlot, s.consumedDrops, s.ForeignKeysSlot = c.truncate, c.pending.consumedDrops, c.pending.ForeignKeysSlot
		s.viewCreationSlot, s.MaterializedSlot = c.viewCreation, c.materialized
		if s.foreignTablesSlot != nil {
			s.foreignTablesSlot.holdPromotions = c.holdPromotions
		}
		s.multiEvents = c.pending.multiEvents
		s.commit = c.pending.commit
		s.Completed, s.sessionCompleted, s.ProjectedRoots = c.completed, c.sessionCompleted, c.pending.ProjectedRoots
	}
	if !rollback && cleanup == nil {
		t.Stats.Release(n)
		s.Engine().Mu.Lock()
		s.Engine().releaseLogicalChildrenLocked(t, n)
		s.Engine().Mu.Unlock()
	}
	t.TruncateSavepoints(n)
	s.Engine().Mu.Lock()
	s.Engine().Cluster.reconcileStatementReplicationOriginsLocked(t, s.StatementCatalog())
	s.Engine().Mu.Unlock()
	t.Mu.Unlock()
	if rollback {
		s.Engine().Locks.Restore(t.Ticket, mark.Locks)
	}
	if cleanup != nil {
		return &proc.PLExceptionCleanupError{Primary: primary, Cleanup: cleanup}
	}
	return nil
}
