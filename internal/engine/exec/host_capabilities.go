package exec

import (
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

// Host.Contrib returns ContribRuntime, the remaining capability group.
// Executor forwarding resolves the live host and owns detached diagnostics
// before calling this group. Like Host, every method is called without
// Engine.mu held.

// ContribRuntime is what the executor's own contrib evaluators call on the
// statement: the bodies behind dblink, pg_buffercache and stock FDW routines.
// Methods that a functions node or a plan wrapper calls are not here: those
// consumers assert expr.Context.FunctionHost.
type ContribRuntime interface {
	StockFDWValidate(plan.StockFDWExpr, [2]sqltype.Value) error
	// PostgresFDWConnections transfers a row-major snapshot using the call's
	// fixed record member descriptors.
	PostgresFDWConnections(n plan.PostgresFDWConnectionExpr, check bool) ([]sqltype.Value, error)
	PostgresFDWDisconnect(n plan.PostgresFDWConnectionExpr, name string) (bool, error)
	ValidateDblinkGetPkey(n plan.InstalledDblinkGetPkeyExpr) error
	DblinkGetPkey(n plan.InstalledDblinkGetPkeyExpr, name string) ([]string, error)
	PgBuffercache(result *sqltype.Descriptor) (expr.SourceCursor, error)
	PgBuffercacheOccupied(result *sqltype.Descriptor) (expr.SourceCursor, error)
	PgBuffercacheNUMA(result *sqltype.Descriptor) (expr.SourceCursor, error)
	PgBuffercacheEviction(n plan.InstalledPgBuffercacheEvictionExpr, input int64) ([3]int64, error)
	PgBuffercacheAggregate(n plan.InstalledPgBuffercacheAggregateExpr) (functions.PgBuffercacheCounts, error)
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
