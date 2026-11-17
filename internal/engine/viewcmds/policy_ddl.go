package viewcmds

import (
	"fmt"

	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

// ExecutePolicy runs CREATE, ALTER and DROP POLICY: the preflight, then
// view.PlanPolicy under Engine.mu, then publishRelationChangeAndUnlock.
func ExecutePolicy(e *core.Engine, scope *core.StatementScope, stmt parser.Statement, count int) (core.Result, error) {
	op := scope.Op
	e.Mu.Lock()
	auth, change, err := planPolicyLocked(e, scope, stmt, count, op)
	if err != nil {
		e.Mu.Unlock()
		return core.Result{}, err
	}
	return publishRelationChangeAndUnlock(e, scope, auth, change)
}

// planPolicyLocked is the lock window of ExecutePolicy.
// Engine.Mu is held on entry and on every return.
func planPolicyLocked(
	e *core.Engine,
	scope *core.StatementScope,
	stmt parser.Statement,
	count int,
	op *session.Operation,
) (core.AuthorizationView, view.RelationChange, error) {
	if count != 0 {
		return core.AuthorizationView{}, view.RelationChange{}, fmt.Errorf("stuntgres: got %d arguments, want 0", count)
	}
	auth, err := e.StatementAuthorizationLocked(op, stmt)
	if err != nil {
		return core.AuthorizationView{}, view.RelationChange{}, err
	}
	if err = view.PolicyPreflight(op, auth.View, stmt, false); err != nil {
		return core.AuthorizationView{}, view.RelationChange{}, err
	}
	change, err := view.PlanPolicy(newViewHost(e, op, nil), auth, stmt, scope.LockedRef, scope.Input)
	if err != nil {
		return core.AuthorizationView{}, view.RelationChange{}, err
	}
	return auth, change, nil
}

// Engine.mu is held on entry and released on every return. Even a missing-object
// success observes final cancellation/session/epoch fences before its notice.
func finishPolicyNoticeAndUnlock(e *core.Engine, scope *core.StatementScope, message string) (core.Result, error) {
	op := scope.Op
	op.Session.Mu.Lock()
	err := core.PublishOperationLocked(e, op)
	op.Session.Mu.Unlock()
	if err == nil {
		err = op.Context().Err()
	}
	e.Mu.Unlock()
	if err != nil {
		return core.Result{}, err
	}
	scope.CompleteUtility()
	op.EmitNotice(session.LevelNotice, sqlstate.Error{Severity: "NOTICE", SeverityUnlocalized: "NOTICE", Code: "00000", Message: message})
	return core.Result{}, nil
}
