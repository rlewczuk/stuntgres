package core

import (
	"fmt"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core/contrib"
	"stuntgres/internal/engine/plan"
)

func (s *StatementScope) dblinkNotify(
	n plan.InstalledDblinkNotifyExpr,
	name string,
	caller authorization.PrincipalRef,
) (events []catalog.ExternalSQLNotification, err error) {
	s.ReleaseReplacementRead()
	ctx := catalog.WithoutExternalSQLContext(s.executionContext())
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	e := s.Engine()
	e.Mu.Lock()
	current, err := s.dblinkNotifyAuthorityLocked(n, caller)
	e.Mu.Unlock()
	if err != nil {
		return nil, err
	}
	n.Procedure, n.RoutineReference = current, current
	// The native expression initializer already owns the subject transition.
	leave, err := s.enterRoutineEnvironmentMode(current, false)
	if err != nil {
		return nil, err
	}
	defer func() { err = leave(err) }()

	// Capture under Engine -> physical Session -> Holder. No provider code
	// executes until all three locks and the replacement read are released.
	e.Mu.Lock()
	_, err = s.dblinkNotifyAuthorityLocked(n, caller)
	var connection catalog.ExternalSQLConnection
	if err == nil {
		physical := s.Op.Session
		physical.Mu.Lock()
		if holder := PayloadOf(physical).externalSQL; holder != nil {
			connection = holder.LookupDblinkConnection(name, n.Named)
		}
		physical.Mu.Unlock()
	}
	e.Mu.Unlock()
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if connection == nil {
		if n.Named {
			return nil, dblinkSQLError("08003", fmt.Sprintf(`connection "%s" not available`, name))
		}
		return nil, nil
	}

	events, err = connection.DrainNotifications(ctx)
	if err != nil {
		return nil, err
	}
	// Drain is destructive: never retry it on another generation, even if
	// cancellation or admission changes before we hand back the owned batch.
	e.Mu.Lock()
	_, err = s.dblinkNotifyAuthorityLocked(n, caller)
	e.Mu.Unlock()
	if err != nil {
		return nil, err
	}
	return events, ctx.Err()
}

// Engine.Mu is held. The caller, not a SECURITY DEFINER body's effective role,
// owns EXECUTE and namespace admission, including the fence after provider work.
func (s *StatementScope) dblinkNotifyAuthorityLocked(n plan.InstalledDblinkNotifyExpr, caller authorization.PrincipalRef) (*catalog.Procedure, error) {
	auth, err := s.RoutineAuthorizationLocked()
	if err != nil {
		return nil, err
	}
	auth.State.CurrentUser = caller
	if err := contrib.ValidateDblinkNotify(auth, n); err != nil {
		return nil, err
	}
	current, _ := auth.Catalog.Procedure(n.Ref.Address)
	return current, nil
}
