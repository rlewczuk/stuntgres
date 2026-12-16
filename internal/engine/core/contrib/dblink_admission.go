package contrib

import (
	"fmt"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/remote"
	"stuntgres/internal/sqlstate"
)

func dblinkSQLError(code, message string) *sqlstate.Error {
	return sqlstate.New(code, message)
}

func dblinkNamedNotAvailable(name string) *sqlstate.Error {
	return dblinkSQLError("08003", fmt.Sprintf(`connection "%s" not available`, name))
}

// dblinkAuthorizationLocked(n, caller, validate) captures the routine
// authorization and validates the caller's EXECUTE against the current
// installed declaration.
func dblinkAuthorizationLocked[A Authority, N any](h Host[A], n N, caller authorization.PrincipalRef, validate func(A, N) error) (A, error) {
	auth, err := h.RoutineAuthorizationLocked()
	if err != nil {
		var zero A
		return zero, err
	}
	return auth, validate(h.AuthorizationAs(auth, caller), n)
}

// admitDblinkLinkLocked(n, caller, validate, name, named) authorizes the
// caller and captures the established dblink link in one lock window.
func admitDblinkLinkLocked[A Authority, N any](h Host[A], n N, caller authorization.PrincipalRef, validate func(A, N) error, name string, named bool) (remote.DblinkQueryLink, error) {
	var noLink remote.DblinkQueryLink
	if _, err := dblinkAuthorizationLocked(h, n, caller, validate); err != nil {
		return noLink, err
	}
	owner := h.ExternalSQLHolderLocked()
	if owner != nil {
		if link, ok := owner.LookupDblink(name, named); ok {
			return link, nil
		}
	}
	if named {
		return noLink, dblinkNamedNotAvailable(name)
	}
	return noLink, dblinkSQLError("08003", "connection not available")
}
