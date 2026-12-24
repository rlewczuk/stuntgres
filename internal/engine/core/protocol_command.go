package core

import (
	"errors"
	"stuntgres/internal/engine/session"
)

func (e *Engine) StartProtocolCommand(op *session.Operation, cycle *session.ProtocolCycle) (*StatementScope, error) {
	if op == nil || cycle == nil || cycle.Owner != op.Session.Transactions || EngineOf(op.Session) != e {
		return nil, errors.New("stuntgres: foreign protocol cycle")
	}
	s, err := e.StartStatement(op)
	if err != nil {
		return nil, err
	}
	s.Owner.Mu.Lock()
	cycle.Active = true
	err = s.admitTransactionLocked(e)
	s.Owner.Mu.Unlock()
	if err != nil {
		return nil, s.Finish(err)
	}
	s.protocol().command = true
	s.invocation.initialExtended = !s.invocation.atomic
	return s, nil
}

// CompleteSkippedConcurrentIndex finishes the initial protocol transaction at
// the Execute boundary. Unlike a real build, a skip never restarts that
// transaction and leaves no final validity change for Sync.
func (s *StatementScope) CompleteSkippedConcurrentIndex() {
	s.CompleteUtility()
	if p := s.protocolSlot; s.Completed && s.invocation.initialExtended && p != nil && p.command {
		p.finishImplicit = true
	}
}

// CommitAfterExecute ends the implicit transaction of an extended cycle with
// this Execute, so that the next one can be a block-only command too. A
// block-only command calls it when it succeeds in the transaction it started
// in. One that PostgreSQL runs in several transactions (VACUUM, bare CLUSTER,
// REINDEX SCHEMA, the CONCURRENTLY phases) must not: its last transaction stays
// open until Sync. Finish commits any event effects only if all callbacks succeed.
func (s *StatementScope) CommitAfterExecute() {
	if s.admittedInitialExecute() {
		s.protocolSlot.finishImplicit = true
	}
}

func (s *StatementScope) admittedInitialExecute() bool {
	p := s.protocolSlot
	return s.outcome.topLevel && s.invocation.depth == 0 && s.invocation.initialExtended &&
		p != nil && p.command && p.execute != nil
}

// Publish the now-known frontend source without starting another activity or
// reporting transaction statistics again. The current lease and full activity
// identity fence off nested, detached and completed work.
func (s *StatementScope) reportProtocolActivitySource() {
	op := s.Op
	if s.self != s || s.Finished || !s.outcome.topLevel || s.stmtStats.depth != 0 ||
		s.protocolSlot == nil || !s.protocolSlot.command || !op.CommandAdmission || !op.SQLAvailable {
		return
	}
	e, sess := s.Engine(), op.Session
	sess.Mu.Lock()
	defer sess.Mu.Unlock()
	if op.Lease == &s.lease && !op.SQLFinished && session.PublicationOperationLocked(DomainOf(e), op) == nil {
		e.activityProvider().ActivitySource(sess.SessionToken, s.activityCommandIdentity(), s.statementStart, op.OriginalSQL)
	}
}

// ProtocolSimpleQuery applies the released simple-query boundary to a pending
// extended segment. Executed pipelines survive single/empty Q; a multi-Q block
// has its own explicit implicit-block end. Parse/Bind-only work ends with Q.
func (s *StatementScope) ProtocolSimpleQuery(statements int) {
	s.protocol().simple = statements != 0
	s.Owner.Mu.Lock()
	if c := s.Owner.ProtocolCycle; c != nil {
		c.Active = c.Executed && statements <= 1
		if !c.Active {
			c.Executed = false
		}
	}
	s.Owner.Mu.Unlock()
	if statements == 0 {
		s.AcceptEmptySQL()
	}
}

func (e *Engine) SyncProtocolCycle(op *session.Operation, cycle *session.ProtocolCycle) error {
	if op == nil || cycle == nil || cycle.Owner != op.Session.Transactions || EngineOf(op.Session) != e {
		return errors.New("stuntgres: foreign protocol cycle")
	}
	s, err := e.StartStatement(op)
	if err != nil {
		return err
	}
	t := s.Owner
	t.Mu.Lock()
	state, ref := t.State, t.Ref
	cycle.Active, cycle.Executed = false, false
	t.Mu.Unlock()
	defer s.FinishUnwound()
	if state == session.TxImplicit {
		_, err = e.endAdmitted(op, t, ref, true, restartNone, true, s.statementStart, s)
		if err == nil {
			// Deferred checks can mark this terminal scope worked, but its
			// segment is already published. Finish only the control lifecycle.
			s.outcome.control = controlExecuted
		}
	}
	return s.Finish(err)
}
