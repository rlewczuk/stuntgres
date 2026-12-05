package viewcmds

import (
	"fmt"

	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/parser"
)

// ExecuteTrigger runs CREATE [OR REPLACE], ALTER and DROP TRIGGER. Locks are
// acquired before Engine.mu: the statement admission, and for a rename the
// partition descendants in AccessExclusive. view.PlanTrigger decides the change
// under Engine.mu, and publishRelationChangeAndUnlock stages and publishes it.
func ExecuteTrigger(scope *core.StatementScope, stmt parser.Statement, count int) (core.Result, error) {
	e := scope.Engine()
	if count != 0 {
		return core.Result{}, fmt.Errorf("stuntgres: got %d arguments, want 0", count)
	}
	if s, ok := stmt.(*parser.AlterTrigger); ok && s.Action == parser.AlterTriggerActionRename {
		if err := scope.AcquirePartitionDescendants(scope.LockedRef, lock.AccessExclusive); err != nil {
			return core.Result{}, err
		}
	}
	e.Mu.Lock()
	auth, change, err := planTriggerLocked(scope, stmt)
	if err != nil {
		e.Mu.Unlock()
		return core.Result{}, err
	}
	return publishRelationChangeAndUnlock(scope, auth, change)
}

// planTriggerLocked is the lock window of ExecuteTrigger.
// Engine.Mu is held on entry and on every return.
func planTriggerLocked(scope *core.StatementScope, stmt parser.Statement) (core.AuthorizationView, view.RelationChange, error) {
	e := scope.Engine()
	auth, err := e.StatementAuthorizationLocked(scope.Op, stmt)
	if err != nil {
		return core.AuthorizationView{}, view.RelationChange{}, err
	}
	change, err := view.PlanTrigger(newViewHost(e, scope.Op, nil), auth, stmt, scope.LockedRef, scope.Input)
	if err != nil {
		return core.AuthorizationView{}, view.RelationChange{}, err
	}
	return auth, change, nil
}
