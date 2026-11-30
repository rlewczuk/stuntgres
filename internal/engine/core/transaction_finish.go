package core

import (
	"context"
	"errors"
	"time"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/fdw"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/util"
)

func (s *StatementScope) Finish(err error) (result error) {
	if s == nil || s.self != s {
		return errors.New("stuntgres: foreign or missing statement scope")
	}
	defer s.endIndexProgress(s.progress.indexing)
	defer s.progress.analyzing.End()
	if s.Finished {
		return s.outcome.result
	}
	defer func() { s.finishStatementStats(result == nil) }()
	defer func() {
		if result != nil && s.outcome.topLevel {
			s.releaseSlotsAfterError()
		}
	}()
	defer func() {
		s.finishAutoExplain(s.Finished && result == nil)
		s.autoExplainNoticeContexts = nil
	}()
	if f := s.autoExp.frame; f != nil {
		f.resume()
	}
	if f := s.stmtStats.frame; f != nil {
		f.finishStart = time.Now()
	}
	// COPY includes queued AFTER work and terminal foreign modification hooks.
	// Finish alone owns its exact-entry cleanup; the defer covers early exits
	// and panic, while the normal boundary below precedes transaction publication.
	progress := s.progress.copying
	if progress != nil {
		defer func() { s.endCopyProgress(progress) }()
	}
	if err == nil && len(s.foreignConstructions) != 0 {
		err = errors.New("stuntgres: incomplete foreign construction")
	}
	copyState := s.CopyFrom
	// Finishing still consumes held cursors, foreign-action recipes and index
	// expressions. Their borrowed admission context ends only after those users.
	defer func() {
		for _, construction := range s.foreignConstructions {
			construction.invalidate()
		}
		s.foreignConstructions = nil
		s.afterTriggers = nil
		s.triggers.constraints = nil
		s.indexesSlot = nil
		s.ForeignKeyActionAuth = nil
		s.CatalogAuthority = nil
		s.Stage.Rows, s.Stage.Deletes, s.Stage.Stats = nil, nil, nil
		s.Stage.DiscardedHeaps = nil
		s.OwnWrites, s.OwnDeletes = nil, nil
		s.notificationActions, s.notificationEvents = nil, nil
		s.logicalChanges = nil
		s.snap.current = nil
		s.snap.frontier = 0
		s.snap.exportCapture = nil
		s.snap.exportRootDemand = false
		s.snap.target = visibility.Root{}
		s.snap.targets = nil
		for _, program := range s.rls.programs {
			program.Close()
		}
		s.rls.programs, s.rls.active = nil, nil
		s.RoutineAuth = AuthorizationView{}
		s.RoutineDependencies = nil
		s.receipts.reset()
		s.Domains.endAdmission()
		s.run.copyInputRaw, s.run.copyInputActive = nil, nil
		s.partitionsSlot.DropPrograms()
		for i := range s.mutations {
			s.mutations[i].RoutineDependencies = nil
		}
		if s.authority != nil {
			s.authority.Host = nil
			s.authority.RoutineInitialization = exec.RoutineInitialization{}
		}
	}()
	defer func() { s.captureStatementStatsTerminal(s.stmtStats.frame) }()
	// ERROR recovery stops the budget before rollback/root cleanup. Restoring
	// a positive setting below is not an explicit assignment and cannot rearm it.
	if err != nil {
		s.Op.Session.FinishScopeTimeout(&s.lease, s.Op, s.outcome.message, s.TxRef, true)
	}
	if s.outcome.control == controlExecuted || (s.outcome.control == controlDescribed && err == nil) {
		// A completed control has already settled its segment and transaction.
		// Release terminal resources without advancing or rechecking the
		// incarnation installed by CHAIN after its linearization.
		if s.ReplacementRead {
			s.Engine().ReplacementMu.RUnlock()
			s.ReplacementRead = false
		}
		if cleanupErr := drainCursorCleanup(s.Owner, s.Op.Context(), s); err == nil {
			err = cleanupErr
		}
		s.Owner.Mu.Lock()
		finishNotificationBoundary(s.Owner)
		s.Owner.Mu.Unlock()
		s.releaseTerminalScope()
		s.outcome.result = err
		s.Op.Session.FinishScopeTimeout(&s.lease, s.Op, s.outcome.message, s.TxRef, err != nil)
		s.releaseCopyReservation()
		if !s.outcome.message {
			statsIdle(s.Op.Session, false)
			s.Owner.Admission.Unlock()
		}
		return err
	}
	// Provider reentry and the Execute-to-Finish interval must not retain
	// prospective ALTER name claims. Acquire them at the real publication
	// boundary; the unchanged original name observations still reject a peer
	// collision after admission.
	if err == nil {
		err = s.acquireAlterCatalogNames()
	}
	t := s.Owner
	e := s.Engine()
	published := false
	postgresPrivateChanged := false
	t.Mu.Lock()
	if p := s.protocolSlot; p != nil && p.finishImplicit && err == nil && t.State == session.TxImplicit {
		if cycle := t.ProtocolCycle; cycle != nil {
			cycle.Active, cycle.Executed = false, false
		}
	}
	// Parsing can fail before classification; admitted failures still abort
	// explicit work. Completed row/catalog/session utilities have already passed
	// their installation preflight; later cancellation cannot retract success.
	if err == nil && s.outcome.worked && (!s.Completed || s.Catalog != nil) {
		err = e.validateOperation(s.Op)
	}
	if err == nil && s.outcome.worked && s.Catalog != nil {
		t.Mu.Unlock()
		e.Mu.Lock()
		err = s.AcquireJournalRoleDependenciesRelock(s.Catalog)
		e.Mu.Unlock()
		t.Mu.Lock()
	}
	// Implicit HOLD declaration installation is not its external completion:
	// unfetched targets must settle before publication and ON COMMIT actions.
	if err == nil && s.outcome.worked && t.State == session.TxImplicit && !t.RetainsTransaction() {
		t.Mu.Unlock()
		err = s.materializeHeldCursors()
		t.Mu.Lock()
	}
	if err == nil && s.outcome.worked {
		t.Mu.Unlock()
		err = s.completeCommandEffects(t.State == session.TxImplicit && !t.RetainsTransaction(), false)
		if err == nil && t.State == session.TxImplicit && !t.RetainsTransaction() {
			err = s.checkConstraintEvents(true, nil)
		}
		t.Mu.Lock()
	}
	if s.foreignTablesOrZero().holder != nil {
		t.Mu.Unlock()
		err = s.finishForeignHolder(s.foreignTablesOrZero().holder, err)
		t.Mu.Lock()
	}
	t.Mu.Unlock()
	err = s.finishForeignModifications(err)
	for _, program := range s.rls.programs {
		err = program.FinishSources(err)
	}
	if progress != nil {
		s.endCopyProgress(progress)
		progress = nil
	}
	if err == nil && s.outcome.worked {
		err = s.captureSepgsqlObservations()
	}
	t.Mu.Lock()
	if err == nil && s.outcome.worked {
		catalog := t.Catalog
		if s.Catalog != nil {
			catalog = s.Catalog
		}
		if t.State == session.TxImplicit && !t.RetainsTransaction() {
			if !s.Completed || s.Catalog != nil {
				t.Mu.Unlock()
				err = e.publishRows(s.Op, t.Ref, s.Stage.Rows, s.Stage.Deletes, catalog, s.CatalogAuthority, s)
				published = err == nil
				t.Mu.Lock()
			}
		} else if !s.sessionCompleted {
			if s.Catalog != nil {
				t.Mu.Unlock()
				e.Mu.Lock()
				postgresPrivateChanged = postgresFDWJournalChanged(e.PrivateCatalogLocked(t.Catalog), e.PrivateCatalogLocked(s.Catalog), s.Catalog)
				e.Mu.Unlock()
				t.Mu.Lock()
			}
			err = s.mergeSegmentOwnerHeld(catalog)
		}
		if err == nil {
			e.Mu.Lock()
			s.finishLogicalStatementLocked(true)
			e.Mu.Unlock()
			t.Command++
		}
	}
	if t.State == session.TxImplicit && err != nil && ownerHasForeign(t) {
		t.Mu.Unlock()
		s.ReleaseReplacementRead()
		discardStatementStatsPortals(t)
		_ = disposeSQLCursors(s.Op.Context(), PayloadOf(t.Session).Cursors.endTransaction(t.Ref), s)
		t.Mu.Lock()
	}
	if len(s.foreignTablesOrZero().statements) != 0 {
		t.Mu.Unlock()
		err = s.finishForeignStatements(err)
		t.Mu.Lock()
	}
	if len(s.foreignTablesOrZero().holdPromotions) != 0 {
		if err != nil && !published && ownerHasForeign(t) {
			t.Mu.Unlock()
			err = s.discardForeignHoldPromotions(err)
			t.Mu.Lock()
		} else {
			s.foreignTablesSlot.clearHoldPromotions()
		}
	}
	if err != nil {
		s.Op.Session.FinishScopeTimeout(&s.lease, s.Op, s.outcome.message, s.TxRef, true)
	}
	if err != nil {
		if !published {
			e.Mu.Lock()
			s.finishLogicalStatementLocked(false)
			t.Catalog = e.discardWritesLocked(s.TxRef, s.PendingCatalog(), s.Stage.Rows, t.Writes, t.Catalog, s.Stage.DiscardedHeaps)
			e.Mu.Unlock()
		}
		s.AbortStatsPopulation()
		t.Stats.Take(&s.Stage.Stats)
	}
	var diagnostic *sqlstate.Error
	admittedFailure := s.outcome.worked || errors.As(err, &diagnostic) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
	if err != nil && s.outcome.statsIdle && t.State == session.TxIdle && s.TxRef == (ids.TxRef{}) && s.Op.SQLAvailable {
		s.statsControlOutcome(false)
	}
	var endedTicket *lock.Ticket
	if t.State == session.TxImplicit && (!t.RetainsTransaction() || err != nil) {
		s.captureStatementStatsTerminal(s.stmtStats.frame)
		captureOwnerStatementStats(t, s)
		t.Session.Settings.FinishTransaction(err == nil)
		e.endSerializable(t.Ref, err == nil)
		endedTicket = t.Ticket
		t.Ticket = nil
		clearTransaction(t, err == nil)
		t.Session.RetireTransactionTimeout()
	} else if err != nil && admittedFailure && (t.State == session.TxActive || t.State == session.TxAborted) {
		endedTicket = e.failExplicitTransactionOwnerHeld(s.Op, t, err)
	}
	if err != nil {
		retireStatsObjects(e, t.Session, s.TxRef.Epoch(), false, s.Catalog, t.Catalog)
	} else if published {
		retireStatsObjects(e, t.Session, s.TxRef.Epoch(), true, s.Catalog)
	}
	e.Mu.Lock()
	e.reconcileReplicationOriginsLocked(t)
	e.Mu.Unlock()
	e.endStatementVisibility(s.TxRef, t.State != session.TxIdle && t.Isolation.Stable())
	if s.View != nil {
		s.View.Release()
		s.View = nil
	}
	s.partitionsSlot.ReleaseValidationView()
	s.Stage.Rows = nil
	s.Stage.Deletes = nil
	s.Stage.Stats = nil
	s.notificationActions = nil
	s.notificationEvents = nil
	s.logicalChanges = nil
	s.multiEvents = nil
	s.tupleAdmissions = nil
	s.OwnDeletes = nil
	s.OwnWrites = nil
	s.largeObjectOpening = catalog.Read{}
	s.indexesSlot.EndStatement()
	s.Inheritance.endStatement()
	s.LockTicket = nil
	s.viewCreationSlot.EndStatement()
	s.QuerySources = nil
	s.QueryLockAdmission = analyze.LockAdmission{}
	s.QueryLockContext = nil
	s.StatementMutation = StatementMutation{}
	s.mutations = nil
	s.ActiveMutation = 0
	s.cteInvocation = nil
	s.Finished = true
	s.Op.Session.FinishScopeTimeout(&s.lease, s.Op, s.outcome.message, s.TxRef, err != nil)
	s.outcome.result = err
	finishNotificationBoundary(t)
	t.Mu.Unlock()
	if s.ReplacementRead {
		e.ReplacementMu.RUnlock()
		s.ReplacementRead = false
	}
	if cleanupErr := drainCursorCleanup(t, s.Op.Context(), s); err == nil {
		err = cleanupErr
	}
	if err == nil && !published && postgresPrivateChanged {
		err = s.invalidatePostgresPrivate()
	}
	s.outcome.result = err
	if err == nil {
		copyState.Success(s.Op)
	}
	e.EndLockOwner(endedTicket)
	s.releaseCopyReservation()
	if !s.outcome.message {
		statsIdle(s.Op.Session, false)
		t.Admission.Unlock()
	}
	return err
}

// failExplicitTransactionOwnerHeld is the canonical explicit failed-statement
// disposal. Admission and t.Mu are held; foreign savepoint work temporarily drops
// t.Mu exactly as ordinary Finish does. The failed block retains its incarnation.
func (e *Engine) failExplicitTransactionOwnerHeld(op *session.Operation, t *session.TransactionOwner, err error) *lock.Ticket {
	if len(t.Savepoints) == 0 || errors.Is(err, ids.ErrCatalogReplaced) {
		discardStatementStatsPortals(t)
	}
	defer func() {
		e.Mu.Lock()
		e.reconcileReplicationOriginsLocked(t)
		e.Mu.Unlock()
	}()
	if errors.Is(err, ids.ErrCatalogReplaced) {
		ownerExtensionOf(t).detachCursors(PayloadOf(t.Session).Cursors.clear())
		t.TruncateSavepoints(0)
	}
	if len(t.Savepoints) != 0 {
		if t.State == session.TxActive {
			mark := t.Savepoints[len(t.Savepoints)-1]
			t.Mu.Unlock()
			remoteErr := foreignSavepoint(t, op.Context(), fdw.RollbackToMark, mark.Serial)
			t.Mu.Lock()
			if remoteErr != nil {
				ownerExtensionOf(t).foreign.RetireAborted()
			}
			restoreSavepoint(t, mark, t.Session.Settings.PrepareSavepointRestore(mark.Settings))
			e.Locks.Restore(t.Ticket, mark.Locks)
		}
		t.State = session.TxAborted
		return nil
	}
	ownerExtensionOf(t).foreign.RetireAborted()
	ownerExtensionOf(t).largeObjects = largeObjectDescriptors{}
	ownerExtensionOf(t).largeObjectBase = nil
	PayloadOf(t.Session).statsReader.Clear()
	statsTransactionOutcome(t, false)
	settleStatsLedger(e, t.Session, &t.Stats, false)
	retireStatsObjects(e, t.Session, t.Ref.Epoch(), false, t.Catalog)
	t.Session.Settings.FinishTransaction(false)
	e.Mu.Lock()
	e.advanceOriginSessionLocked(t.Ref, t.Session)
	e.abortLogicalTransactionLocked(t.Ref)
	e.discardWritesLocked(t.Ref, t.Catalog, t.Writes, nil, nil, nil)
	e.abortSnapshotsLocked(t.Ref)
	e.Visibility.EndTransactionLocked(t.Ref, false)
	e.IndexWaits.EndOwnerLocked(t.Ref)
	e.Mu.Unlock()
	statsTransactionStopped(t)
	endedTicket := t.Abort()
	syncCharacteristics(t)
	x := ownerExtensionOf(t)
	if len(x.cursorFailure) == 0 {
		x.cursorFailure = PayloadOf(t.Session).Cursors.failTransaction(t.Ref)
	}
	return endedTicket
}

// mergeSegmentOwnerHeld transfers the checked stage into the transaction owner.
// Admission and t.Mu are held; callbacks temporarily release t.Mu.
func (s *StatementScope) mergeSegmentOwnerHeld(catalog *session.Journal) error {
	t, e := s.Owner, s.Engine()
	var err error
	var deletes map[ids.ObjectAddress]*visibility.PrivateDeletes
	var writes map[ids.ObjectAddress][]storage.RowVersion
	if s.ProjectedRoots {
		writes, deletes = s.Stage.Rows, s.Stage.Deletes
	} else {
		deletes = visibility.MergeDeletions(t.Deletes, s.Stage.Deletes)
	}
	t.Mu.Unlock()
	err = s.validatePrivateIndexExpressions(catalog, deletes)
	if s.foreignTablesOrZero().holder != nil {
		err = s.finishForeignHolder(s.foreignTablesOrZero().holder, err)
	}
	if err == nil && catalog != nil {
		for _, candidate := range index.JournalIndexesOrZero(catalog).Candidates {
			if candidate.Root != nil && candidate.Root.Gin != nil {
				err = util.ExecutionCheckpoint(s.ActivateRuntime(s.executionContext()), "gin.statement.validated")
				break
			}
		}
	}
	t.Mu.Lock()
	if err == nil {
	privateForeignFence:
		if stamp := s.IndexesOrZero(); stamp.GinSourceCaptured && stamp.GinSourceRevision != t.GinRevision {
			return ids.ErrCatalogReplaced
		}
		// Only a physical cleanup can advance accepted placement. In particular,
		// ordinary private writes must not acquire normalization's allocations
		// or additional context polls before their final locked preflight.
		if t.GinRevision != 0 {
			s.Stage.Rows, err = index.ReconcileGinWrites(s.Op.Context(), s.Stage.Rows, t.Writes)
			if err != nil {
				return err
			}
			catalog = index.ReconcileGinJournal(catalog, t.Catalog)
		}
		if s.ProjectedRoots {
			writes = s.Stage.Rows
		}
		if !s.ProjectedRoots {
			writes = visibility.PrepareOwnWrites(t.Writes, s.Stage.Rows, s.Stage.Replacing)
		}
		notificationActions, notificationEvents := t.MergeNotifications(s.notificationActions, s.notificationEvents)
		logicalChanges := t.MergeLogicalChanges(s.logicalChanges)
		session := s.Op.Session
		e.Mu.Lock()
		err = s.validateInheritanceRelationshipsLocked(e)
		session.Mu.Lock()
		if err == nil {
			err = PublishOperationLocked(e, s.Op)
		}
		if err == nil && t.Ref.Epoch() != e.Catalog.State.Epoch() {
			err = ids.ErrCatalogReplaced
		}
		if err == nil && s.Catalog != nil {
			err = e.CatalogPreflightLocked(catalog)
		}
		if err == nil {
			err = e.catalogAuthorityPreflightLocked(s.CatalogAuthority, catalog)
		}
		if err == nil && len(s.foreignTablesOrZero().statements) != 0 {
			session.Mu.Unlock()
			e.Mu.Unlock()
			t.Mu.Unlock()
			settleErr := s.finishForeignStatements(nil)
			t.Mu.Lock()
			if settleErr == nil {
				goto privateForeignFence
			}
			err = settleErr
			e.Mu.Lock()
			session.Mu.Lock()
		}
		if err == nil {
			for a, rows := range s.Stage.Rows {
				if !s.Stage.Replacing && len(t.Writes[a]) != 0 {
					copy(writes[a][len(t.Writes[a]):], rows)
				}
			}
			if s.ProjectedRoots {
				catalog = e.deferProjectedDiscardsLocked(t, catalog, writes)
			}
			catalog = e.settleHeapDiscardsLocked(t.Ref, s.Stage.DiscardedHeaps, catalog, writes)
			t.Writes = writes
			t.Deletes = deletes
			t.Catalog = catalog
			t.Stats.Take(&s.Stage.Stats)
			t.NotificationActions = notificationActions
			t.NotificationEvents = notificationEvents
			t.LogicalChanges = logicalChanges
			if s.IndexesOrZero().ConstraintsStarted {
				ownerExtensionOf(t).constraintModes = s.IndexesOrZero().ConstraintModes
			}
			e.reconcileSerializableWritesLocked(t)
			// The owner now owns this exact frontier. Terminal callers can
			// stage another suffix without transferring or publishing it twice.
			s.Stage.Rows, s.Stage.Deletes = nil, nil
			s.Stage.DiscardedHeaps = nil
			s.Stage.Replacing, s.ProjectedRoots = false, false
			s.OwnWrites, s.OwnDeletes = t.Writes, t.Deletes
			s.notificationActions, s.notificationEvents = nil, nil
			s.logicalChanges = nil
		}
		session.Mu.Unlock()
		e.Mu.Unlock()
	}
	return err
}
