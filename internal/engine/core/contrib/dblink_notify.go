package contrib

import (
	"fmt"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/plan"
)

func (rt Runtime[A, H]) DblinkNotify(
	n plan.InstalledDblinkNotifyExpr,
	name string,
	caller authorization.PrincipalRef,
) (events []catalog.ExternalSQLNotification, err error) {
	h := rt.Host
	h.ReleaseReplacementRead()
	ctx := catalog.WithoutExternalSQLContext(h.Context())
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	h.LockEngine()
	current, err := dblinkNotifyAuthorityLocked(h, n, caller)
	h.UnlockEngine()
	if err != nil {
		return nil, err
	}
	n.Procedure, n.RoutineReference = current, current
	// The native expression initializer already owns the subject transition.
	leave, err := h.EnterContribRoutineEnvironment(current)
	if err != nil {
		return nil, err
	}
	defer func() { err = leave(err) }()

	// Capture under Engine -> physical Session -> Holder. No provider code
	// executes until all three locks and the replacement read are released.
	h.LockEngine()
	_, err = dblinkNotifyAuthorityLocked(h, n, caller)
	var connection catalog.ExternalSQLConnection
	if err == nil {
		connection = h.LookupDblinkConnectionLocked(name, n.Named)
	}
	h.UnlockEngine()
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
	h.LockEngine()
	_, err = dblinkNotifyAuthorityLocked(h, n, caller)
	h.UnlockEngine()
	if err != nil {
		return nil, err
	}
	return events, ctx.Err()
}

// Engine.Mu is held. The caller, not a SECURITY DEFINER body's effective role,
// owns EXECUTE and namespace admission, including the fence after provider work.
func dblinkNotifyAuthorityLocked[A Authority](h dblinkHost[A], n plan.InstalledDblinkNotifyExpr, caller authorization.PrincipalRef) (*catalog.Procedure, error) {
	auth, err := dblinkAuthorizationLocked(h, n, caller, ValidateDblinkNotify[A])
	if err != nil {
		return nil, err
	}
	current, _ := auth.Access().Catalog.Procedure(n.Ref.Address)
	return current, nil
}
