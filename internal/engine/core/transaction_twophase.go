package core

import (
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/statistics"
	"stuntgres/internal/parser"
	"time"
)

func (e *Engine) twoPhasePublishPreflightLocked(op *session.Operation, p *session.TwoPhasePublish) error {
	if p == nil {
		return nil
	}
	if err := e.twoPhase.PublishPreflightLocked(p); err != nil || p.Preparing {
		return err
	}
	return e.twoPhaseActorLocked(op, p.Entry)
}

// Engine.mu and the finishing Session.mu are held at final installation.
func (e *Engine) twoPhaseActorLocked(op *session.Operation, entry *session.TwoPhaseTransaction) error {
	roles := e.RoleStore.PublishedRead(&e.Catalog.Owner, e.Catalog.Current())
	return entry.CheckActor(roles, op.Session.Authorization.State.CurrentUser)
}

// Called at the canonical publisher's callback-free final boundary.
func (e *Engine) installTwoPhaseLocked(p *session.TwoPhasePublish) {
	p.Entry.Catalog, p.TemporaryReservations = detachPreparedEnumTemp(p.Entry.Catalog)
	e.releaseLogicalChildrenLocked(p.Origin, 0)
	prepare := logicalCommitIdentity{xid: e.Visibility.AssignedXIDLocked(p.Entry.Ref), stamp: time.Now().UnixMicro() - postgresEpochUnixMicros}
	if c := e.advanceOriginSessionLocked(p.Entry.Ref, p.Origin.Session); c != nil {
		prepare.origin = uint32(c.id)
	}
	e.appendLogicalPrepareLocked(p.Entry, prepare)
	e.Visibility.SerializableTwoPhaseLocked(p.Entry.Ref)
	e.Visibility.DropSnapshotLocked(p.Entry.Ref)
	e.twoPhase.InstallLocked(p.Entry)
	p.Origin.Ticket = nil
	e.Cluster.prepareReplicationOriginsLocked(p.Entry.Ref, true)
	statsTransactionStopped(p.Origin)
	clearTransactionContents(p.Origin)
	p.Origin.Session.RetireTransactionTimeoutLocked()
}

func (e *Engine) finishTwoPhaseLocked(p *session.TwoPhasePublish) {
	if p == nil {
		return
	}
	if p.Entry.Catalog != nil {
		e.settleHeapDiscardsLocked(p.Entry.Ref, p.Entry.Catalog.DiscardedHeaps, nil, nil)
	}
	e.twoPhase.RemoveLocked(p.Entry.GID)
	e.Cluster.prepareReplicationOriginsLocked(p.Entry.Ref, false)
	e.Cluster.releaseReplicationOriginsLocked(p.Entry.Ref)
	e.endSerializableLocked(p.Entry.Ref, true)
}

func (s *StatementScope) executeTwoPhase(control *parser.TransactionControl, step session.ControlStep, state session.TxState, ref ids.TxRef) error {
	e, t := s.Engine(), s.Owner
	switch step.Action {
	case session.ControlRefuse:
		return step.Err
	case session.ControlComplete:
		err := e.completeTwoPhase(s.Op, control.GID, control.Kind == parser.KindCommitPrepared)
		s.statsControlOutcome(err == nil)
		if err == nil && s.admittedInitialExecute() {
			// As CommitAfterExecute, for a control that skips the ordinary Finish.
			t.Mu.Lock()
			t.ProtocolCycle.Active, t.ProtocolCycle.Executed = false, false
			t.Mu.Unlock()
			_, err = e.endAdmitted(s.Op, t, ref, true, restartNone, true, s.statementStart, s)
		}
		return err
	}
	if step.Warning != nil {
		s.Op.EmitNotice(session.LevelWarning, *step.Warning)
	}
	if step.Action == session.ControlWarn {
		s.statsControlOutcome(true)
		return nil
	}
	// Every admitted PREPARE, even failure, ends the whole incarnation.
	s.outcome.control = controlExecuted
	if state == session.TxAborted {
		_, err := e.endAdmitted(s.Op, t, ref, false, restartNone, true, s.statementStart, s)
		return err
	}
	t.Mu.Lock()
	floorInstalled, settled := false, false
	fail := func() {
		settled = true
		if floorInstalled {
			e.setCanonicalXIDFloor(t, 0)
		}
		s.Op.AwaitShutdownCancellation()
		s.AbortStatsPopulation()
		t.Stats.Take(&s.Stage.Stats)
		e.Mu.Lock()
		t.InstallJournal(e.discardWritesLocked(ref, t.Ticket, s.PendingCatalog(), s.Stage.Rows, t.Writes, t.Journal(), s.Stage.DiscardedHeaps))
		e.Mu.Unlock()
		ticket := t.Ticket
		t.Ticket = nil
		e.endSerializable(ref, false)
		clearTransaction(t, ticket, false)
		t.Session.RetireTransactionTimeout()
		t.Session.Settings.FinishTransaction(false)
		t.Mu.Unlock()
		e.EndLockOwner(ticket)
	}
	defer func() {
		if !settled { // A trigger or an index expression panicked.
			fail()
		}
	}()
	err := t.PrepareRefusal(control.GID, PayloadOf(t.Session).Cursors.hasCurrentHold(ref), ownerForeignParticipation(t))
	var entry *session.TwoPhaseTransaction
	var phase *session.TwoPhasePublish
	if err == nil {
		auth, authErr := OperationAuthorization(s.Op)
		err = authErr
		if err == nil {
			entry = t.TwoPhaseEntry(control.GID, ref, auth.State.CurrentUser, s.Op.Session.DatabaseName, time.Now().UTC().Truncate(time.Microsecond))
			e.Mu.Lock()
			e.twoPhase.ReserveLocked()
			e.Mu.Unlock()
			s.attachTransactionLocked()
			t.Unlocked(func() {
				err = e.Locks.CheckTwoPhaseAdvisory(entry.Ticket)
				if err == nil {
					t.Mu.Lock()
					floorInstalled = e.enterTerminalCanonicalXIDs(t)
					t.Mu.Unlock()
					err = e.checkTransactionConstraints(s)
				}
			})
			if floorInstalled {
				e.setCanonicalXIDFloor(t, 0)
				floorInstalled = false
			}
			if err == nil {
				// Settlement may have replaced complete maps and the journal.
				entry.Writes, entry.Deletes, entry.Catalog, entry.Stats = t.Writes, t.Deletes, t.Journal(), t.Stats
				entry.GinRevision = t.GinRevision
				entry.Roots, entry.Frontier = t.Roots, t.Frontier
				phase = &session.TwoPhasePublish{Entry: entry, Preparing: true, Origin: t}
				t.Unlocked(func() {
					err = e.publishTransaction(
						s.Op,
						ref,
						entry.Writes,
						entry.Deletes,
						entry.Catalog,
						s.CatalogAuthority,
						phase,
						s,
					)
				})
			}
		}
	}
	if err != nil {
		fail()
		return err
	}
	settled = true
	t.Session.Settings.FinishTransaction(true)
	t.Mu.Unlock()
	if len(phase.TemporaryReservations) != 0 {
		mark := e.Locks.Checkpoint(entry.Ticket)
		for _, address := range phase.TemporaryReservations {
			ref := entry.Ref.Domain().Ref(entry.Ref.Epoch(), address)
			resource := lock.Resource{ObjectRef: ref}
			hold, ok := mark[resource]
			if !ok {
				continue
			}
			hold.Mode &^= lock.ShareUpdateExclusive
			mark[resource] = hold
		}
		e.Locks.Restore(entry.Ticket, mark)
	}
	e.Locks.DetachTwoPhase(entry.Ticket)
	return nil
}

func (e *Engine) completeTwoPhase(op *session.Operation, gid string, commit bool) error {
	e.Mu.Lock()
	auth, err := e.AuthorizationLocked(op)
	var entry *session.TwoPhaseTransaction
	var captured session.TwoPhaseTransaction
	if err == nil {
		entry, err = e.twoPhase.ClaimLocked(gid, auth.Roles, auth.State.CurrentUser)
		if err == nil {
			captured = *entry
		}
	}
	e.Mu.Unlock()
	if err != nil {
		return err
	}
	claimed := true
	defer func() {
		if claimed { // Not finished, or the publication panicked.
			e.Mu.Lock()
			e.twoPhase.ReleaseLocked(entry)
			e.Mu.Unlock()
		}
	}()
	if commit {
		err = e.publishTransaction(op, captured.Ref, captured.Writes, captured.Deletes, captured.Catalog, nil, &session.TwoPhasePublish{Entry: entry}, nil)
	} else {
		e.Mu.Lock()
		op.Session.Mu.Lock()
		err = PublishOperationLocked(e, op)
		if err == nil {
			err = e.twoPhasePublishPreflightLocked(op, &session.TwoPhasePublish{Entry: entry})
		}
		if err == nil {
			rollback := logicalCommitIdentity{stamp: time.Now().UnixMicro() - postgresEpochUnixMicros}
			if c := e.advanceOriginSessionLocked(entry.Ref, op.Session); c != nil {
				rollback.origin = uint32(c.id)
			}
			e.appendLogicalFinishLocked(entry, false, rollback)
			e.discardWritesLocked(entry.Ref, entry.Ticket, entry.Catalog, entry.Writes, nil, nil, nil)
			settleStatsLedger(e, op.Session, &entry.Stats, false)
			retireStatsObjects(e, op.Session, entry.Ref.Epoch(), false, entry.Catalog)
			e.twoPhase.RemoveLocked(gid)
			e.Cluster.prepareReplicationOriginsLocked(entry.Ref, false)
			e.Cluster.releaseReplicationOriginsLocked(entry.Ref)
			e.endSerializableLocked(entry.Ref, false)
		}
		op.Session.Mu.Unlock()
		e.Mu.Unlock()
	}
	if err != nil {
		return err
	}
	claimed = false
	// REL_18_6 FinishPreparedTransaction calls AtEOXact_PgStat after removing
	// the prepared entry. Only this successful claimed completion resolves the
	// original outcome; the admitted finisher command records its own outcome.
	outcome := statistics.DatabaseFact{Rollbacks: 1}
	if commit {
		outcome.Commits, outcome.Rollbacks = 1, 0
	}
	addDatabaseStats(e, op.Session, outcome)
	e.EndLockOwner(entry.Ticket)
	return nil
}
