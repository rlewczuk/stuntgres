package exec

import (
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

// DblinkRuntime is the live statement host's dblink service; core's
// statementHost implements it.
type DblinkRuntime interface {
	ValidateDblinkGetPkey(n plan.InstalledDblinkGetPkeyExpr) error
	DblinkGetPkey(n plan.InstalledDblinkGetPkeyExpr, name string) ([]string, error)
	DblinkAsync(n plan.InstalledDblinkAsyncExpr, values [2]sqltype.Value, caller authorization.PrincipalRef) (sqltype.Value, error)
	DblinkBuildSQLDelete(n plan.InstalledDblinkBuildSQLDeleteExpr, values [4]sqltype.Value) (string, error)
	DblinkConnection(n plan.InstalledDblinkConnectionExpr, values [3]sqltype.Value, caller authorization.PrincipalRef) (sqltype.Value, error)
	DblinkCursor(n plan.InstalledDblinkCursorExpr, values [4]sqltype.Value, caller authorization.PrincipalRef) (sqltype.Value, error)
	DblinkFetch(n plan.InstalledDblinkFetchExpr, values [4]sqltype.Value, caller authorization.PrincipalRef, input sqltype.InputEnvironment) ([]sqltype.Value, error)
	DblinkGetResult(n plan.InstalledDblinkGetResultExpr, values [2]sqltype.Value, caller authorization.PrincipalRef, input sqltype.InputEnvironment) ([]sqltype.Value, error)
	DblinkQuery(n plan.InstalledDblinkQueryExpr, values [3]sqltype.Value, caller authorization.PrincipalRef, input sqltype.InputEnvironment) ([]sqltype.Value, error)
	DblinkNotify(n plan.InstalledDblinkNotifyExpr, name string, caller authorization.PrincipalRef) ([]catalog.ExternalSQLNotification, error)
	DblinkBuildSQLInsert(n plan.InstalledDblinkBuildSQLInsertExpr, values [5]sqltype.Value) (string, error)
	DblinkBuildSQLUpdate(n plan.InstalledDblinkBuildSQLUpdateExpr, values [5]sqltype.Value) (string, error)
}
