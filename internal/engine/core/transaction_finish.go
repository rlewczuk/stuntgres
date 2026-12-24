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

// Finish publishes or discards the statement and releases what it holds. Its
// callbacks (triggers, index expressions, held cursors, providers) can panic:
// Finish then ends the statement as failed before the panic leaves it.
func (s *StatementScope) Finish(err error) (result error) {
	if s == nil || s.self != s {
		return errors.New("stuntgres: foreign or missing statement scope")
	}
	defer s.endIndexProgress(s.progress.indexing)
	defer s.progress.analyzing.End()
	if s.Finished {
		return s.outcome.result
	}
	s.Op.AwaitShutdownCancellation()
	result = util.ErrUnwound // Unless a return replaces it.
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
	// Finishing still consumes held cursors, foreign-action recipes and index
	// expressions. Their borrowed admission context ends only after those users.
	defer s.resetScopeState()
	defer func() { s.captureStatementStatsTerminal(s.stmtStats.frame) }()
	// ERROR recovery stops the budget before rollback/root cleanup. Restoring
	// a positive setting below is not an explicit assignment and cannot rearm it.
	if err != nil {
		s.Op.Session.FinishScopeTimeout(&s.lease, s.Op, s.outcome.message, s.TxRef, true)
	}
	if s.outcome.control == controlExecuted || (s.outcome.control == controlDescribed && err == nil) {
		return s.finishControlStatement(err)
	}
	return s.settle(err, progress)
}

// FinishUnwound finishes s, or the message it belongs to, as failed unless that
// is done. Callers defer it where their ordinary path finishes s itself and only
// a panic or runtime.Goexit can leave it open. It does not stop the panic.
func (s *StatementScope) FinishUnwound() {
	util.CleanUpUnwound(func() {
		if s.outcome.message {
			_ = s.FinishMessage(util.ErrUnwound)
		} else if !s.Finished {
			_ = s.Finish(util.ErrUnwound)
		}
	})
}

// FinishDeferred is Finish for a function that ends with its statement:
//
//	defer scope.FinishDeferred(&err)
//
// Nothing has failed yet when a panic unwinds, so err alone would publish the
// effects. The panic is finished as a failure and goes on with its own value.
func (s *StatementScope) FinishDeferred(err *error) {
	if interrupted := recover(); interrupted != nil {
		s.FinishUnwound()
		*err = util.ErrUnwound
		panic(interrupted)
	}
	*err = s.Finish(*err)
}

func (s *StatementScope) settle(err error, progress *copyProgress) error {
	t, e := s.Owner, s.Engine()
	var endedTicket *lock.Ticket
	returned := false
	defer func() {
		if !returned {
			discard := !s.Finished && !s.outcome.published
			util.CleanUpUnwound(
				func() {
					if discard {
						_ = s.prepareFinishEffects(util.ErrUnwound, nil)
					}
				},
				func() {
					if discard {
						_, _ = s.publishOrMergeEffects(util.ErrUnwound)
					}
				},
				func() {
					if !s.Finished {
						endedTicket = s.rollbackOrAbortStatement(util.ErrUnwound)
					}
				},
				func() {
					s.ReleaseReplacementRead()
					_ = drainCursorCleanup(t, s.Op.Context(), s)
				},
			)
			s.outcome.result = util.ErrUnwound
		}
		s.ReleaseReplacementRead()
		e.EndLockOwner(endedTicket)
		s.releaseCopyReservation()
		if !s.outcome.message {
			statsIdle(s.Op.Session, false)
			t.Admission.Unlock()
		}
	}()
	copyState := s.CopyFrom
	err = s.prepareFinishEffects(err, progress)
	postgresPrivateChanged, err := s.publishOrMergeEffects(err)
	endedTicket = s.rollbackOrAbortStatement(err)
	s.ReleaseReplacementRead()
	if cleanupErr := drainCursorCleanup(t, s.Op.Context(), s); err == nil {
		err = cleanupErr
	}
	if err == nil && !s.outcome.published && postgresPrivateChanged {
		err = s.invalidatePostgresPrivate()
	}
	s.outcome.result = err
	if err == nil {
		copyState.Success(s.Op)
	}
	returned = true
	return err
}

func (s *StatementScope) resetScopeState() {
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
	s.commit = session.CommitEffects{}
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
}

func (s *StatementScope) finishControlStatement(err error) error {
	// A completed control has already settled its segment and transaction.
	// Release terminal resources without advancing or rechecking the
	// incarnation installed by CHAIN after its linearization.
	s.ReleaseReplacementRead()
	s.outcome.result = util.ErrUnwound
	defer func() {
		s.Owner.Mu.Lock()
		finishNotificationBoundary(s.Owner)
		s.Owner.Mu.Unlock()
		s.releaseTerminalScope()
		s.Op.Session.FinishScopeTimeout(&s.lease, s.Op, s.outcome.message, s.TxRef, s.outcome.result != nil)
		s.releaseCopyReservation()
		if !s.outcome.message {
			statsIdle(s.Op.Session, false)
			s.Owner.Admission.Unlock()
		}
	}()
	if cleanupErr := drainCursorCleanup(s.Owner, s.Op.Context(), s); err == nil {
		err = cleanupErr
	}
	s.outcome.result = err
	return err
}

func (s *StatementScope) prepareFinishEffects(err error, progress *copyProgress) error {
	// Provider reentry and the Execute-to-Finish interval must not retain
	// prospective ALTER name claims. Acquire them at the real publication
	// boundary; the unchanged original name observations still reject a peer
	// collision after admission.
	if err == nil {
		err = s.acquireAlterCatalogNames()
	}
	t := s.Owner
	e := s.Engine()
	t.Mu.Lock()
	if p := s.protocolSlot; p != nil && p.finishImplicit && err == nil && t.State == session.TxImplicit {
		if cycle := t.ProtocolCycle; cycle != nil {
			cycle.Active, cycle.Executed = false, false
		}
	}
	// Parsing can fail before classification; admitted failures still abort
	// explicit work. Completed row/catalog/session utilities have already passed
	// their installation preflight; later cancellation cannot retract success.
	if err == nil && s.outcome.worked && (!s.Completed || s.StatementCatalog() != nil) {
		err = e.validateOperation(s.Op)
	}
	implicitFinal := t.State == session.TxImplicit && !t.RetainsTransaction()
	t.Mu.Unlock()
	if err == nil && s.outcome.worked && s.StatementCatalog() != nil {
		e.Mu.Lock()
		err = s.AcquireJournalRoleDependenciesRelock(s.StatementCatalog())
		e.Mu.Unlock()
	}
	// Implicit HOLD declaration installation is not its external completion:
	// unfetched targets must settle before publication and ON COMMIT actions.
	if err == nil && s.outcome.worked && implicitFinal {
		err = s.materializeHeldCursors()
	}
	if err == nil && s.outcome.worked {
		err = s.completeCommandEffects(implicitFinal, false)
		if err == nil && implicitFinal {
			err = s.checkConstraintEvents(true, nil)
		}
	}
	if s.foreignTablesOrZero().holder != nil {
		err = s.finishForeignHolder(s.foreignTablesOrZero().holder, err)
	}
	err = s.finishForeignModifications(err)
	for _, program := range s.rls.programs {
		err = program.FinishSources(err)
	}
	if progress != nil {
		s.endCopyProgress(progress)
	}
	if err == nil && s.outcome.worked {
		err = s.captureSepgsqlObservations()
	}
	return err
}

func (s *StatementScope) publishOrMergeEffects(err error) (postgresPrivateChanged bool, outErr error) {
	t := s.Owner
	e := s.Engine()
	if err == nil && s.outcome.worked {
		t.Mu.Lock()
		ownerCatalog := t.Journal()
		catalog, changesCatalog := s.PendingCatalog(), s.StatementChangesCatalog()
		implicitFinal := t.State == session.TxImplicit && !t.RetainsTransaction()
		txRef := t.Ref
		t.Mu.Unlock()
		if implicitFinal {
			if !s.Completed || s.StatementCatalog() != nil {
				err = e.publishRows(s.Op, txRef, s.Stage.Rows, s.Stage.Deletes, catalog, s.CatalogAuthority, s)
				s.outcome.published = err == nil
			}
		} else if !s.sessionCompleted || changesCatalog {
			// A session utility can run routines (FETCH, MOVE, the parameter
			// checks of Bind), whose catalog and role changes it staged.
			if s.StatementCatalog() != nil {
				e.Mu.Lock()
				postgresPrivateChanged = postgresFDWJournalChanged(e.PrivateCatalogLocked(ownerCatalog), e.PrivateCatalogLocked(s.StatementCatalog()), s.StatementCatalog())
				e.Mu.Unlock()
			}
			err = s.mergeSegment()
		}
		if err == nil {
			t.Mu.Lock()
			e.Mu.Lock()
			s.finishLogicalStatementLocked(true)
			e.Mu.Unlock()
			t.Command++
			t.Mu.Unlock()
		}
	}
	if err != nil {
		t.Mu.Lock()
		cleanupForeignImplicit := t.State == session.TxImplicit && ownerHasForeign(t)
		txRef := t.Ref
		t.Mu.Unlock()
		if cleanupForeignImplicit {
			s.ReleaseReplacementRead()
			discardStatementStatsPortals(t)
			_ = disposeSQLCursors(s.Op.Context(), PayloadOf(t.Session).Cursors.endTransaction(txRef), s)
		}
	}
	if len(s.foreignTablesOrZero().statements) != 0 {
		err = s.finishForeignStatements(err)
	}
	if len(s.foreignTablesOrZero().holdPromotions) != 0 {
		discardPromotions := false
		if err != nil && !s.outcome.published {
			t.Mu.Lock()
			discardPromotions = ownerHasForeign(t)
			t.Mu.Unlock()
		}
		if discardPromotions {
			err = s.discardForeignHoldPromotions(err)
		} else {
			s.foreignTablesSlot.clearHoldPromotions()
		}
	}
	return postgresPrivateChanged, err
}

func (s *StatementScope) rollbackOrAbortStatement(err error) *lock.Ticket {
	t := s.Owner
	e := s.Engine()
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if err != nil {
		s.Op.Session.FinishScopeTimeout(&s.lease, s.Op, s.outcome.message, s.TxRef, true)
		s.Op.AwaitShutdownCancellation()
		if !s.outcome.published {
			e.Mu.Lock()
			s.finishLogicalStatementLocked(false)
			t.InstallJournal(e.discardWritesLocked(s.TxRef, t.Ticket, s.PendingCatalog(), s.Stage.Rows, t.Writes, t.Journal(), s.Stage.DiscardedHeaps))
			e.Mu.Unlock()
		}
		s.AbortStatsPopulation()
		t.Stats.Take(&s.Stage.Stats)
	}
	// A foreign savepoint callback below can panic.
	defer s.releaseStatementOwnerHeld(err)
	var diagnostic *sqlstate.Error
	admittedFailure := s.outcome.worked || errors.Is(err, util.ErrUnwound) || errors.As(err, &diagnostic) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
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
		clearTransaction(t, endedTicket, err == nil)
		t.Session.RetireTransactionTimeout()
	} else if err != nil && admittedFailure && (t.State == session.TxActive || t.State == session.TxAborted) {
		endedTicket = e.failExplicitTransactionOwnerHeld(s.Op, t, err)
	}
	return endedTicket
}

// releaseStatementOwnerHeld ends the statement after its transaction part
// settled. t.Mu is held.
func (s *StatementScope) releaseStatementOwnerHeld(err error) {
	t, e := s.Owner, s.Engine()
	if err != nil {
		retireStatsObjects(e, t.Session, s.TxRef.Epoch(), false, s.StatementCatalog(), t.Journal())
	} else if s.outcome.published {
		retireStatsObjects(e, t.Session, s.TxRef.Epoch(), true, s.StatementCatalog())
	}
	e.Mu.Lock()
	e.Cluster.reconcileReplicationOriginsLocked(t)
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
	s.commit = session.CommitEffects{}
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
		e.Cluster.reconcileReplicationOriginsLocked(t)
		e.Mu.Unlock()
	}()
	if errors.Is(err, ids.ErrCatalogReplaced) {
		ownerExtensionOf(t).detachCursors(PayloadOf(t.Session).Cursors.clear())
		t.TruncateSavepoints(0)
	}
	if len(t.Savepoints) != 0 {
		if t.State == session.TxActive {
			mark := t.Savepoints[len(t.Savepoints)-1]
			restored := false
			defer func() {
				if !restored {
					ownerExtensionOf(t).foreign.RetireAborted()
				}
				restoreSavepoint(t, mark, t.Session.Settings.PrepareSavepointRestore(mark.Settings))
				e.Locks.Restore(t.Ticket, mark.Locks)
				t.State = session.TxAborted
			}()
			t.Unlocked(func() {
				restored = foreignSavepoint(t, op.Context(), fdw.RollbackToMark, mark.Serial) == nil
			})
			return nil
		}
		t.State = session.TxAborted
		return nil
	}
	ownerExtensionOf(t).foreign.RetireAborted()
	ownerExtensionOf(t).largeObjects = largeObjectDescriptors{}
	ownerExtensionOf(t).largeObjectBase = nil
	ownerExtensionOf(t).uniqueKeys = nil
	PayloadOf(t.Session).statsReader.Clear()
	statsTransactionOutcome(t, false)
	settleStatsLedger(e, t.Session, &t.Stats, false)
	retireStatsObjects(e, t.Session, t.Ref.Epoch(), false, t.Journal())
	t.Session.Settings.FinishTransaction(false)
	e.Mu.Lock()
	e.advanceOriginSessionLocked(t.Ref, t.Session)
	e.abortLogicalTransactionLocked(t.Ref)
	e.discardWritesLocked(t.Ref, t.Ticket, t.Journal(), t.Writes, nil, nil, nil)
	e.Cluster.abortSnapshotsLocked(t.Ref)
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

// mergeSegment transfers the checked stage into the transaction owner. Admission
// is held, t.Mu is not.
func (s *StatementScope) mergeSegment() error {
	t := s.Owner
	t.Mu.Lock()
	defer t.Mu.Unlock()
	return s.mergeSegmentOwnerHeld(s.PendingCatalog())
}

// mergeSegmentOwnerHeld is mergeSegment under t.Mu; callbacks temporarily
// release it.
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
	t.Unlocked(func() {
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
	})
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
			catalog = index.ReconcileGinJournal(catalog, t.Journal())
		}
		if s.ProjectedRoots {
			writes = s.Stage.Rows
		}
		if !s.ProjectedRoots {
			writes = visibility.PrepareOwnWrites(t.Writes, s.Stage.Rows, s.Stage.Replacing)
		}
		commit := t.MergeCommitEffects(s.commit)
		sess := s.Op.Session
		e.Mu.Lock()
		err = s.validateInheritanceRelationshipsLocked(e)
		sess.Mu.Lock()
		if err == nil {
			err = PublishOperationLocked(e, s.Op)
		}
		if err == nil && t.Ref.Epoch() != e.Catalog.State.Epoch() {
			err = ids.ErrCatalogReplaced
		}
		if err == nil && s.StatementCatalog() != nil {
			err = e.CatalogPreflightLocked(catalog)
		}
		if err == nil {
			err = e.catalogAuthorityPreflightLocked(s.CatalogAuthority, catalog)
		}
		if err == nil && len(s.foreignTablesOrZero().statements) != 0 {
			sess.Mu.Unlock()
			e.Mu.Unlock()
			var settleErr error
			t.Unlocked(func() { settleErr = s.finishForeignStatements(nil) })
			if settleErr == nil {
				goto privateForeignFence
			}
			err = settleErr
			e.Mu.Lock()
			sess.Mu.Lock()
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
			t.InstallJournal(catalog)
			t.Stats.Take(&s.Stage.Stats)
			t.CommitEffects = commit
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
			s.commit = session.CommitEffects{}
		}
		sess.Mu.Unlock()
		e.Mu.Unlock()
	}
	return err
}
