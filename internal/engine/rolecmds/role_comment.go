package rolecmds

import (
	"fmt"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/role"
	"stuntgres/internal/parser"
)

// ExecuteRoleComment runs COMMENT ON ROLE. Like PostgreSQL's
// get_object_address it locks the named role against other comments and DROP
// ROLE, but not against ALTER ROLE, before it checks the user's authority, and
// gives up the lock when the name denotes another role after the wait.
func ExecuteRoleComment(scope *core.StatementScope, s *parser.Comment, count int) (outcome core.Result, err error) {
	defer scope.CompleteUtilityOnSuccess(&err)
	if count != 0 {
		return core.Result{}, fmt.Errorf("stuntgres: got %d arguments, want 0", count)
	}
	name, text := s.Name.Parts[0].Text, s.Text
	if s.Null {
		text = ""
	}
	e, op := scope.Engine(), scope.Op
	var locked authorization.PrincipalRef
	var before lock.Checkpoint
	e.Mu.Lock()
	defer e.Mu.Unlock()
	for {
		auth, err := e.StatementAuthorizationLocked(op, s)
		if err != nil {
			return core.Result{}, err
		}
		if err := op.Context().Err(); err != nil {
			return core.Result{}, err
		}
		// The name can denote another role, or none, after a wait.
		if target, ok := auth.Roles.Lookup(name); ok && target.Ref != locked && scope.LockTicket != nil {
			e.Mu.Unlock()
			if locked == (authorization.PrincipalRef{}) {
				before = e.Locks.Checkpoint(scope.LockTicket)
			} else {
				e.Locks.Restore(scope.LockTicket, before)
			}
			err := scope.AcquireRolePrincipal(target.Ref, lock.ShareUpdateExclusive, false)
			e.Mu.Lock()
			if err != nil {
				return core.Result{}, err
			}
			locked = target.Ref
			continue
		}
		roles, err := role.PlanRoleComment(auth.View, name, text)
		if err != nil {
			return core.Result{}, err
		}
		op.Session.Mu.Lock()
		defer op.Session.Mu.Unlock()
		if err := core.PublishOperationLocked(e, op); err != nil {
			return core.Result{}, err
		}
		return core.Result{}, core.InstallOperationRolesLocked(e, op, roles)
	}
}
