package contrib

import (
	"fmt"
	"iter"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/remote"
	"stuntgres/internal/sqlstate"
)

// dblinkHost is the statement host of dblink.
type dblinkHost[A Authority] interface {
	Host[A]
	// ActivateContribRoutineCommand installs an authenticated routine's lexical
	// command policy. The caller restores it after all nested cursors close.
	ActivateContribRoutineCommand(*catalog.Procedure) func()
	// EnterContribRoutineEnvironment installs an admitted installed routine's
	// definer owner and configuration without the sepgsql subject transition;
	// nothing held. The caller passes its result through leave.
	EnterContribRoutineEnvironment(*catalog.Procedure) (leave func(error) error, err error)
	// ExternalSQLHolderLocked is the session's external-SQL holder, or nil
	// before its first attach.
	ExternalSQLHolderLocked() *remote.Holder
	// AttachExternalSQLHolderLocked is the session's external-SQL holder, attaching it on first use. Engine.Mu held.
	AttachExternalSQLHolderLocked() (*remote.Holder, error)
	// LookupDblinkConnectionLocked captures an established dblink connection under Session.Mu, then the holder lock; nil if none. Engine.Mu held.
	LookupDblinkConnectionLocked(name string, named bool) catalog.ExternalSQLConnection
	// DblinkProvider is the stock dblink external-SQL provider.
	DblinkProvider() *catalog.ExternalSQLProviderDefinition
	// ForeignProcedureTokens yields the installation's genuine foreign procedure tokens.
	ForeignProcedureTokens() iter.Seq[*catalog.ForeignProcedure]
	// AuthorizationAs is auth with its current user replaced by user; nothing
	// else changes.
	AuthorizationAs(auth A, user authorization.PrincipalRef) A
	ReleaseReplacementRead()
}

func dblinkSQLError(code, message string) *sqlstate.Error {
	return sqlstate.New(code, message)
}

func dblinkNamedNotAvailable(name string) *sqlstate.Error {
	return dblinkSQLError("08003", fmt.Sprintf(`connection "%s" not available`, name))
}

// dblinkAuthorizationLocked(n, caller, validate) captures the routine
// authorization and validates the caller's EXECUTE against the current
// installed declaration.
func dblinkAuthorizationLocked[A Authority, N any](h dblinkHost[A], n N, caller authorization.PrincipalRef, validate func(A, N) error) (A, error) {
	auth, err := h.RoutineAuthorizationLocked()
	if err != nil {
		var zero A
		return zero, err
	}
	return auth, validate(h.AuthorizationAs(auth, caller), n)
}

// admitDblinkLinkLocked(n, caller, validate, name, named) authorizes the
// caller and captures the established dblink link in one lock window.
func admitDblinkLinkLocked[A Authority, N any](h dblinkHost[A], n N, caller authorization.PrincipalRef, validate func(A, N) error, name string, named bool) (remote.DblinkQueryLink, error) {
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
