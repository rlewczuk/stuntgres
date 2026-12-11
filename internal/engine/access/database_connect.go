package access

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/sqlstate"
)

// CheckDatabaseConnect reports whether authenticated may connect to view's
// current database. Only physical admission uses it; identity switches and
// already admitted operations do not call it.
func CheckDatabaseConnect(ctx context.Context, view catalog.Read, roles authorization.Read, authenticated authorization.PrincipalRef) error {
	rights, err := DatabaseRights(ctx, view, roles, authenticated)
	if err != nil || rights&authorization.ConnectPrivilege != 0 {
		return err
	}
	name := ""
	if db, ok := view.Database(view.CatalogOwner().DatabaseAddress()); ok {
		name = db.Name()
	}
	diagnostic := sqlstate.New("42501", fmt.Sprintf(`permission denied for database "%s"`, name))
	diagnostic.Severity, diagnostic.SeverityUnlocalized = "FATAL", "FATAL"
	diagnostic.Detail = "User does not have CONNECT privilege."
	return diagnostic
}
