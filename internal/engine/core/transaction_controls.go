package core

import (
	"errors"
	"fmt"
	"time"

	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
	"stuntgres/internal/util"
)

type controlOutcome uint8

const (
	controlOrdinary controlOutcome = iota
	controlDescribed
	controlExecuted
)

type transactionRestart uint8

const (
	restartNone transactionRestart = iota
	restartSQLChain
	restartPL
	restartPLChain
)

func sqlRestart(chain bool) transactionRestart {
	if chain {
		return restartSQLChain
	}
	return restartNone
}

// Entry admission checks the caller context only after structural membership.
// Begin, Rollback and statement admission reject cancellation without mutation.
// Native Commit deliberately admits cancellation to dispose its valid old
// incarnation, preserving the established failed-commit contract.
func (e *Engine) transactionAdmission(op *session.Operation) error {
	if err := session.TransactionAuthority(DomainOf(e), op); err != nil {
		return err
	}
	return op.Context().Err()
}

// Admission is held by the Go entrypoint or the SQL scope, never recursively.
func (e *Engine) beginAdmitted(op *session.Operation, t *session.TransactionOwner, start time.Time) (ids.TxRef, error) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if err := e.transactionAdmission(op); err != nil {
		return ids.TxRef{}, err
	}
	if t.State != session.TxIdle {
		return ids.TxRef{}, errors.New("stuntgres: transaction already active")
	}
	if err := e.beginOwnerHeld(op, t, session.TxActive, start); err != nil {
		return ids.TxRef{}, err
	}
	ref := t.Ref
	t.Mu.Unlock()
	ticket, err := e.registerTransactionLocks(ref)
	t.Mu.Lock()
	if err != nil {
		clearTransaction(t, nil, false)
		t.Session.RetireTransactionTimeout()
		return ids.TxRef{}, err
	}
	t.Ticket = ticket
	return ref, nil
}

// The owner lock precedes Engine.mu -> Session.mu. Rollback deliberately does
// not validate the old epoch, so native replacement always permits recovery.
func (e *Engine) endPreflight(op *session.Operation) error {
	e.Mu.Lock()
	defer e.Mu.Unlock()
	op.Session.Mu.Lock()
	defer op.Session.Mu.Unlock()
	return PublishOperationLocked(e, op)
}

func (e *Engine) endAdmitted(
	op *session.Operation,
	t *session.TransactionOwner,
	ref ids.TxRef,
	commit bool,
	restart transactionRestart,
	sqlEnd bool,
	nextStart time.Time,
	scope *StatementScope,
) (EndResult, error) {
	chain := restart != restartNone
	// Registration can fail. A short replacement fence keeps the prospective
	// ticket's epoch current through installation, without a lifetime fence.
	chainFence := false
	if chain {
		e.ReplacementMu.RLock()
		chainFence = true
	}
	defer func() {
		if chainFence {
			e.ReplacementMu.RUnlock()
		}
	}()
	t.Mu.Lock()
	var old, candidate *lock.Ticket
	var next ids.TxRef
	installedNext := false
	var terminalScope *StatementScope
	var restoreTerminalOperation func()
	committed, floorInstalled := false, false
	// ending is set while callbacks run between the admission of the end and
	// dispose, which ends the old incarnation. t.Mu is held outside callbacks.
	ending := false
	dispose := func(err error) {
		ending = false
		if !committed {
			op.AwaitShutdownCancellation()
		}
		if err != nil && scope != nil {
			scope.AbortStatsPopulation()
			t.Stats.Take(&scope.Stage.Stats)
		}
		if !committed && scope != nil && !scope.Finished && scope.TxRef == t.Ref {
			e.Mu.Lock()
			t.InstallJournal(e.discardWritesLocked(t.Ref, t.Ticket, scope.PendingCatalog(), scope.Stage.Rows, t.Writes, t.Journal(), scope.Stage.DiscardedHeaps))
			e.Mu.Unlock()
		}
		old = t.Ticket
		t.Ticket = nil
		captureOwnerStatementStats(t, scope)
		t.Session.Settings.FinishTransaction(committed)
		e.endSerializable(t.Ref, committed)
		clearTransaction(t, old, committed)
		t.Session.RetireTransactionTimeout()
	}
	defer func() {
		if ending { // A callback panicked.
			util.CleanUpUnwound(
				func() {
					if scope != nil && !committed {
						t.Unlocked(func() { _ = scope.finishForeignStatements(util.ErrUnwound) })
					}
				},
				func() {
					if scope != nil && !committed {
						t.Unlocked(func() { _ = scope.discardForeignHoldPromotions(util.ErrUnwound) })
					}
				},
			)
			if floorInstalled {
				e.setCanonicalXIDFloor(t, 0)
			}
			dispose(util.ErrUnwound)
		}
		if !installedNext {
			e.endSerializable(next, false)
		}
		finishNotificationBoundary(t)
		t.Mu.Unlock()
		if restoreTerminalOperation != nil {
			restoreTerminalOperation()
		}
		if terminalScope != nil {
			terminalScope.releaseTerminalScope()
		}
		e.EndLockOwner(candidate)
		e.EndLockOwner(old)
	}()
	if err := session.TransactionAuthority(DomainOf(e), op); err != nil {
		return EndResult{}, err
	}
	if err := t.Validate(ref); err != nil {
		return EndResult{}, err
	}
	if !sqlEnd {
		// Only exact lease/ref authority reaches this real post-admission
		// context check. A failed native Commit disposes the accepted old
		// incarnation; Rollback still rejects cancellation without clearing it.
		if err := op.Context().Err(); err != nil {
			if commit {
				old = t.Ticket
				t.Ticket = nil
				t.Session.Settings.FinishTransaction(false)
				e.endSerializable(t.Ref, false)
				clearTransaction(t, old, false)
				t.Session.RetireTransactionTimeout()
			}
			return EndResult{}, err
		}
	}
	var modes session.TxOptions
	if chain {
		modes = t.ChainModes(commit)
		if t.Next == ids.TxID(^uint64(0)) {
			return EndResult{}, errors.New("stuntgres: transaction identity exhausted")
		}
		e.Mu.Lock()
		op.Session.Mu.Lock()
		err := PublishOperationLocked(e, op)
		var diagnostic uint32
		if err == nil {
			diagnostic, err = e.Visibility.NextDiagnosticTxLocked()
		}
		if err == nil {
			t.Next++
			next = e.Catalog.Domain.Tx(t.Session.SessionToken, t.Next, e.Catalog.State.Epoch(), t, diagnostic)
			if restart == restartSQLChain || restart == restartPLChain {
				e.enrollSerializableLocked(next, modes.Isolation)
			}
		}
		op.Session.Mu.Unlock()
		e.Mu.Unlock()
		if err != nil {
			return EndResult{}, err
		}
		t.Mu.Unlock()
		var errRegister error
		candidate, errRegister = e.registerTransactionLocks(next)
		t.Mu.Lock()
		if errRegister != nil {
			return EndResult{}, errRegister
		}
	}
	// Invalid refs never reach disposal. An admitted failed commit, unlike a
	// failed rollback preflight, ends the old incarnation with its original error.
	var err error
	if commit && t.State != session.TxAborted {
		if len(ownerExtensionOrZero(t).constraintModes.Events) != 0 || PayloadOf(op.Session).Cursors.hasCurrentHold(ref) {
			if scope == nil || scope.Finished {
				scope = newStatementScope(op, t, op.StatementStart())
				terminalScope = scope
			}
		}
		if scope != nil && !scope.Finished {
			scope.attachTransactionLocked()
			restoreTerminalOperation = scope.borrowTerminalOperation()
		} else if scope != nil {
			scope = nil
		}
		floorInstalled = e.enterTerminalCanonicalXIDs(t)
		ending = true
		t.Unlocked(func() {
			if chainFence {
				e.ReplacementMu.RUnlock()
				chainFence = false
			}
			err = holdPrecommit(op, t, nextStart, scope)
			if err == nil {
				if scope != nil {
					err = e.checkTransactionConstraints(scope)
				}
			}
			if floorInstalled {
				t.Mu.Lock()
				e.setCanonicalXIDFloor(t, 0)
				t.Mu.Unlock()
				floorInstalled = false
			}
			if scope != nil && ownerHasForeign(t) {
				scope.ReleaseReplacementRead()
			}
			if err != nil {
				discardStatementStatsPortals(t)
			}
			if cleanupErr := disposeSQLCursors(op.Context(), PayloadOf(t.Session).Cursors.endTransaction(ref), scope); err == nil {
				err = cleanupErr
			}
			hasForeign := ownerHasForeign(t)
			if chain {
				e.ReplacementMu.RLock()
				chainFence = true
				e.Mu.Lock()
				if err == nil && next.Epoch() != e.Catalog.State.Epoch() {
					err = ids.ErrCatalogReplaced
				}
				e.Mu.Unlock()
				if hasForeign {
					e.ReplacementMu.RUnlock()
					chainFence = false
				}
			}
			if err == nil {
				t.Mu.Lock()
				writes, deletes := t.Writes, t.Deletes
				t.Mu.Unlock()
				err = e.publishWrites(op, ref, writes, deletes, scope)
				committed = err == nil
			}
			if scope != nil && len(scope.foreignTablesOrZero().statements) != 0 {
				err = scope.finishForeignStatements(err)
			}
			if scope != nil {
				if hasForeign && !committed {
					err = scope.discardForeignHoldPromotions(err)
				} else {
					scope.foreignTablesSlot.clearHoldPromotions()
				}
			}
			// Old publication truth is independent of prospective CHAIN readmission.
			if chain && hasForeign {
				e.ReplacementMu.RLock()
				chainFence = true
				e.Mu.Lock()
				if err == nil && next.Epoch() != e.Catalog.State.Epoch() {
					err = ids.ErrCatalogReplaced
				}
				e.Mu.Unlock()
			}
		})
	} else {
		err = e.endPreflight(op)
		// Replacement also fences SQL recovery commits of aborted blocks.
		if err == nil && commit {
			e.Mu.Lock()
			if ref.Epoch() != e.Catalog.State.Epoch() {
				err = ids.ErrCatalogReplaced
			}
			e.Mu.Unlock()
		}
	}
	if err != nil && !commit {
		return EndResult{}, err
	}
	if !commit || t.State == session.TxAborted {
		if chainFence {
			e.ReplacementMu.RUnlock()
			chainFence = false
		}
		ending = true
		var cleanupErr error
		t.Unlocked(func() {
			discardStatementStatsPortals(t)
			cleanupErr = disposeSQLCursors(op.Context(), PayloadOf(t.Session).Cursors.endTransaction(ref), scope)
			if chain {
				e.ReplacementMu.RLock()
				chainFence = true
				e.Mu.Lock()
				if cleanupErr == nil && next.Epoch() != e.Catalog.State.Epoch() {
					cleanupErr = ids.ErrCatalogReplaced
				}
				e.Mu.Unlock()
			}
		})
		if err == nil {
			err = cleanupErr
		}
	}
	dispose(err)
	if err != nil {
		return EndResult{Committed: committed}, err
	}
	// All fallible work/allocation is over. Publication survives late cancel,
	// and old waiters wake only after this fresh empty incarnation is installed.
	if chain {
		t.InstallChain(next, modes, nextStart, candidate)
		if restart == restartPL {
			settings := t.Session.Settings
			settings.Mu.Lock()
			t.BeginLocked(settings, session.TxImplicit, nextStart)
			settings.Mu.Unlock()
			e.Mu.Lock()
			e.enrollSerializableLocked(next, t.Isolation)
			e.Mu.Unlock()
		} else if restart == restartPLChain {
			t.State = session.TxImplicit
		}
		syncCharacteristics(t)
		candidate = nil
		installedNext = true
		t.Session.Mu.Lock()
		t.Session.BeginTimeoutLocked(next, restart == restartSQLChain, time.Now())
		t.Session.Mu.Unlock()
	}
	return EndResult{Committed: committed}, nil
}

func (s *StatementScope) hasInitialProtocolTransaction(state session.TxState) bool {
	return state == session.TxImplicit && s.protocolOrZero().command && !s.invocation.atomic
}

// InOutsideBlockUtilityBlock applies the block gate for utilities that admit
// a top-level first Execute despite the initial physical protocol transaction.
// Callers follow the same owner synchronization as for Owner.InBlock.
func (s *StatementScope) InOutsideBlockUtilityBlock() bool {
	return s.Owner.InBlock() && !(s.invocation.depth == 0 && s.hasInitialProtocolTransaction(s.Owner.State))
}

// prepareTransactionState excludes an extended two-phase control's initial
// physical transaction, without changing genuinely retained or previously
// executed work: an idle first Execute is block-free, while a retained message
// or a later Execute in the same cycle stays inside its implicit block.
func (s *StatementScope) prepareTransactionState(state session.TxState) session.TxState {
	if state == session.TxIdle && s.outcome.message {
		return session.TxImplicit
	}
	if s.hasInitialProtocolTransaction(state) {
		return session.TxIdle
	}
	return state
}

func (s *StatementScope) executeControl(control *parser.TransactionControl, count int) (Result, error) {
	if count != 0 {
		return Result{}, fmt.Errorf("stuntgres: got %d arguments, want 0", count)
	}
	if s.Expected != nil {
		if err := CheckStatementSignature(*s.Expected, Description{}); err != nil {
			return Result{}, err
		}
	}
	// PostgreSQL's utility hook returns before command-end role/GUC cleanup.
	// Retain that genuine acceptance-phase actor while native performs teardown.
	s.captureStatementStatsTerminal(s.stmtStats.frame)
	e := s.Engine()
	if !s.Op.CommandAdmission {
		s.Op.SnapshotNoticeThreshold()
	}
	t := s.Owner
	t.Mu.Lock()
	state, ref := t.State, t.Ref
	t.Mu.Unlock()
	// SQL EXECUTE can complete only a wire-prepared transaction command.
	if s.invocation.sqlExecute && (control.Kind == parser.KindCommitPrepared || control.Kind == parser.KindRollbackPrepared) {
		tag, _, _, _ := session.StatementTraits(control).Completion(state)
		if err := s.PreventInTransactionBlock(tag); err != nil {
			return Result{}, err
		}
	}
	controlState := state
	if control.Kind == parser.KindPrepareTransaction || control.Kind == parser.KindCommitPrepared || control.Kind == parser.KindRollbackPrepared {
		controlState = s.prepareTransactionState(state)
	}
	step := session.ClassifyControl(control.Kind, control.Chain, controlState)
	var err error
	if control.Kind == parser.KindPrepareTransaction || control.Kind == parser.KindCommitPrepared || control.Kind == parser.KindRollbackPrepared {
		err = s.executeTwoPhase(control, step, state, ref)
		if err == nil {
			s.outcome.control = controlExecuted
		}
		return Result{}, err
	}
	switch step.Action {
	case session.ControlBegin:
		_, err = e.beginAdmitted(s.Op, t, s.transactionStart)
		if err == nil {
			t.Mu.Lock()
			err = assignModes(t, control.Modes)
			t.Mu.Unlock()
		}
	case session.ControlPromote:
		err = e.endPreflight(s.Op)
		if err == nil {
			t.Mu.Lock()
			t.State = session.TxActive
			err = assignModes(t, control.Modes)
			t.Mu.Unlock()
			t.Session.Mu.Lock()
			t.Session.Timeouts.Explicit = true
			t.Session.Mu.Unlock()
		}
	case session.ControlPreflight:
		err = e.endPreflight(s.Op)
		if err == nil {
			err = step.Err
		}
		if err == nil {
			s.Op.EmitNotice(session.LevelWarning, *step.Warning)
		}
	case session.ControlRefuse:
		return Result{}, step.Err
	default:
		if step.Warning != nil {
			s.Op.EmitNotice(session.LevelWarning, *step.Warning)
		}
		nextStart := s.statementStart
		if s.outcome.message {
			nextStart = time.Now().UTC().Truncate(time.Microsecond)
		}
		_, err = e.endAdmitted(s.Op, t, ref, control.Kind == parser.KindCommit, sqlRestart(control.Chain), true, nextStart, s)
	}
	if state == session.TxIdle && step.Action == session.ControlPreflight && (control.Kind == parser.KindCommit || control.Kind == parser.KindRollback) {
		s.statsControlOutcome(err == nil && control.Kind == parser.KindCommit)
	}
	if err == nil {
		s.outcome.control = controlExecuted
	}
	return Result{}, err
}
