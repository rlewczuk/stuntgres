package plan

import (
	"context"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// InstalledRuntime is what extension nodes ask of the executor: per node, the Eval, Open and
// Advance it cannot do from its kernel alone. One group per node, in node-name order.
// Runtime.Installed returns it; the engine's evaluation context is its only implementation.
type InstalledRuntime interface {
	OpenExtensionPaths(ExtensionPathsExpr) ([]sqltype.Value, error)

	EvalInsertUsername(InsertUsernameExpr) (sqltype.Value, error)

	EvalAmcheck(InstalledAmcheckExpr) (sqltype.Value, error)

	EvalInstalledAutoinc(InstalledAutoincExpr) (sqltype.Value, error)

	EvalAutoprewarm(InstalledAutoprewarmExpr) (sqltype.Value, error)

	EvalInstalledBtreeGiST(InstalledBtreeGiSTExpr) (sqltype.Value, error)

	InitializePgcrypto(*catalog.Procedure, ids.ObjectRef) error

	EvalInstalledCubeSpatial(InstalledCubeSpatialExpr) (sqltype.Value, error)

	EvalDblinkAsync(InstalledDblinkAsyncExpr) (sqltype.Value, error)

	EvalDblinkBuildSQLDelete(InstalledDblinkBuildSQLDeleteExpr) (sqltype.Value, error)

	EvalDblinkBuildSQLInsert(InstalledDblinkBuildSQLInsertExpr) (sqltype.Value, error)

	EvalDblinkBuildSQLUpdate(InstalledDblinkBuildSQLUpdateExpr) (sqltype.Value, error)

	EvalDblinkConnection(InstalledDblinkConnectionExpr) (sqltype.Value, error)

	EvalDblinkCursor(InstalledDblinkCursorExpr) (sqltype.Value, error)
	OpenDblinkFetch(InstalledDblinkFetchExpr) (expr.SourceCursor, error)

	OpenDblinkGetPkey(InstalledDblinkGetPkeyExpr) (expr.SourceCursor, error)
	AdvanceDblinkGetPkey(InstalledDblinkGetPkeyExpr, context.Context, *expr.SourceCursor) (sqltype.Value, bool, error)

	OpenDblinkGetResult(InstalledDblinkGetResultExpr) (expr.SourceCursor, error)

	OpenDblinkQuery(InstalledDblinkQueryExpr) (expr.SourceCursor, error)

	EvalInstalledEarthPoint(InstalledEarthPointExpr) (sqltype.Value, error)

	EvalPageinspect(InstalledPageinspectExpr) (sqltype.Value, error)
	OpenPageinspect(InstalledPageinspectExpr) (expr.SourceCursor, error)
	AdvancePageinspect(InstalledPageinspectExpr, context.Context, *expr.SourceCursor) (sqltype.Value, bool, error)

	EvalPgBuffercacheAggregate(InstalledPgBuffercacheAggregateExpr) (sqltype.Value, error)
	OpenPgBuffercacheAggregate(InstalledPgBuffercacheAggregateExpr) (expr.SourceCursor, error)
	AdvancePgBuffercacheAggregate(InstalledPgBuffercacheAggregateExpr, context.Context, *expr.SourceCursor) (sqltype.Value, bool, error)

	EvalPgBuffercacheEviction(InstalledPgBuffercacheEvictionExpr) (sqltype.Value, error)
	OpenPgBuffercacheEviction(InstalledPgBuffercacheEvictionExpr) (expr.SourceCursor, error)
	AdvancePgBuffercacheEviction(InstalledPgBuffercacheEvictionExpr, context.Context, *expr.SourceCursor) (sqltype.Value, bool, error)

	OpenPgBuffercache(InstalledPgBuffercacheExpr) (expr.SourceCursor, error)
	AdvancePgBuffercache(InstalledPgBuffercacheExpr, context.Context, *expr.SourceCursor) (sqltype.Value, bool, error)

	EvalPgFreespace(InstalledPgFreespaceExpr) (sqltype.Value, error)
	OpenPgFreespace(InstalledPgFreespaceExpr) (expr.SourceCursor, error)
	AdvancePgFreespace(InstalledPgFreespaceExpr, context.Context, *expr.SourceCursor) (sqltype.Value, bool, error)

	EvalPgPrewarm(InstalledPgPrewarmExpr) (sqltype.Value, error)

	OpenPgStatStatements(InstalledPgStatStatementsExpr) (expr.SourceCursor, error)
	EvalPgStatStatements(InstalledPgStatStatementsExpr) (sqltype.Value, error)

	EvalPgStatStatementsReset(InstalledPgStatStatementsResetExpr) (sqltype.Value, error)

	EvalPgstattuple(InstalledPgstattupleExpr) (sqltype.Value, error)

	EvalPgstattupleStats(InstalledPgstattupleStatsExpr) (sqltype.Value, error)

	EvalPgsurgery(InstalledPgsurgeryExpr) (sqltype.Value, error)

	EvalPgvisibility(InstalledPgvisibilityExpr) (sqltype.Value, error)
	OpenPgvisibility(InstalledPgvisibilityExpr) (expr.SourceCursor, error)
	AdvancePgvisibility(InstalledPgvisibilityExpr, context.Context, *expr.SourceCursor) (sqltype.Value, bool, error)

	EvalInstalledSegInterval(InstalledSegIntervalExpr) (sqltype.Value, error)

	EvalInstalledText(InstalledTextExpr) (sqltype.Value, error)

	EvalXML2(InstalledXML2Expr) (sqltype.Value, error)

	EvalPostgresFDWConnection(PostgresFDWConnectionExpr) (sqltype.Value, error)
	OpenPostgresFDWConnections(PostgresFDWConnectionExpr) (expr.SourceCursor, error)

	EvalStockFDW(StockFDWExpr) (sqltype.Value, error)
}
