package plan

import (
	"context"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// InstalledRuntime is what extension nodes ask of the executor, grouped by
// extension family: each accessor returns the per-node Eval, Open and Advance
// methods of one family. Runtime.Installed returns it; the engine's evaluation
// context is its only implementation.
type InstalledRuntime interface {
	Scalar() InstalledScalarRuntime
	Dblink() InstalledDblinkRuntime
	Pageinspect() InstalledPageinspectRuntime
	PgBuffercache() InstalledPgBuffercacheRuntime
	PgFreespace() InstalledPgFreespaceRuntime
	PgStatStatements() InstalledPgStatStatementsRuntime
	Pgvisibility() InstalledPgvisibilityRuntime
	PostgresFDW() InstalledPostgresFDWRuntime
}

// InstalledScalarRuntime is the per-wrapper contract of the installed scalar
// and other single-family extension nodes.
type InstalledScalarRuntime interface {
	OpenExtensionPaths(ExtensionPathsExpr) ([]sqltype.Value, error)

	EvalInsertUsername(InsertUsernameExpr) (sqltype.Value, error)

	EvalAmcheck(InstalledAmcheckExpr) (sqltype.Value, error)

	EvalInstalledAutoinc(InstalledAutoincExpr) (sqltype.Value, error)

	EvalAutoprewarm(InstalledAutoprewarmExpr) (sqltype.Value, error)

	EvalInstalledBtreeGiST(InstalledBtreeGiSTExpr) (sqltype.Value, error)

	InitializePgcrypto(*catalog.Procedure, ids.ObjectRef) error

	EvalInstalledCubeSpatial(InstalledCubeSpatialExpr) (sqltype.Value, error)

	EvalInstalledEarthPoint(InstalledEarthPointExpr) (sqltype.Value, error)

	EvalInstalledSegInterval(InstalledSegIntervalExpr) (sqltype.Value, error)

	EvalInstalledText(InstalledTextExpr) (sqltype.Value, error)

	EvalXML2(InstalledXML2Expr) (sqltype.Value, error)

	EvalStockFDW(StockFDWExpr) (sqltype.Value, error)

	EvalPgPrewarm(InstalledPgPrewarmExpr) (sqltype.Value, error)

	EvalPgStatStatementsReset(InstalledPgStatStatementsResetExpr) (sqltype.Value, error)

	EvalPgstattuple(InstalledPgstattupleExpr) (sqltype.Value, error)

	EvalPgstattupleStats(InstalledPgstattupleStatsExpr) (sqltype.Value, error)

	EvalPgsurgery(InstalledPgsurgeryExpr) (sqltype.Value, error)
}

// InstalledDblinkRuntime is the per-wrapper contract of dblink nodes.
type InstalledDblinkRuntime interface {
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
}

// InstalledPageinspectRuntime is the per-wrapper contract of pageinspect nodes.
type InstalledPageinspectRuntime interface {
	EvalPageinspect(InstalledPageinspectExpr) (sqltype.Value, error)
	OpenPageinspect(InstalledPageinspectExpr) (expr.SourceCursor, error)
	AdvancePageinspect(InstalledPageinspectExpr, context.Context, *expr.SourceCursor) (sqltype.Value, bool, error)
}

// InstalledPgBuffercacheRuntime is the per-wrapper contract of pg_buffercache nodes.
type InstalledPgBuffercacheRuntime interface {
	EvalPgBuffercacheAggregate(InstalledPgBuffercacheAggregateExpr) (sqltype.Value, error)
	OpenPgBuffercacheAggregate(InstalledPgBuffercacheAggregateExpr) (expr.SourceCursor, error)
	AdvancePgBuffercacheAggregate(InstalledPgBuffercacheAggregateExpr, context.Context, *expr.SourceCursor) (sqltype.Value, bool, error)

	EvalPgBuffercacheEviction(InstalledPgBuffercacheEvictionExpr) (sqltype.Value, error)
	OpenPgBuffercacheEviction(InstalledPgBuffercacheEvictionExpr) (expr.SourceCursor, error)
	AdvancePgBuffercacheEviction(InstalledPgBuffercacheEvictionExpr, context.Context, *expr.SourceCursor) (sqltype.Value, bool, error)

	OpenPgBuffercache(InstalledPgBuffercacheExpr) (expr.SourceCursor, error)
	AdvancePgBuffercache(InstalledPgBuffercacheExpr, context.Context, *expr.SourceCursor) (sqltype.Value, bool, error)
}

// InstalledPgFreespaceRuntime is the per-wrapper contract of pg_freespacemap nodes.
type InstalledPgFreespaceRuntime interface {
	EvalPgFreespace(InstalledPgFreespaceExpr) (sqltype.Value, error)
	OpenPgFreespace(InstalledPgFreespaceExpr) (expr.SourceCursor, error)
	AdvancePgFreespace(InstalledPgFreespaceExpr, context.Context, *expr.SourceCursor) (sqltype.Value, bool, error)
}

// InstalledPgStatStatementsRuntime is the per-wrapper contract of pg_stat_statements nodes.
type InstalledPgStatStatementsRuntime interface {
	OpenPgStatStatements(InstalledPgStatStatementsExpr) (expr.SourceCursor, error)
	EvalPgStatStatements(InstalledPgStatStatementsExpr) (sqltype.Value, error)
}

// InstalledPgvisibilityRuntime is the per-wrapper contract of pg_visibility nodes.
type InstalledPgvisibilityRuntime interface {
	EvalPgvisibility(InstalledPgvisibilityExpr) (sqltype.Value, error)
	OpenPgvisibility(InstalledPgvisibilityExpr) (expr.SourceCursor, error)
	AdvancePgvisibility(InstalledPgvisibilityExpr, context.Context, *expr.SourceCursor) (sqltype.Value, bool, error)
}

// InstalledPostgresFDWRuntime is the per-wrapper contract of postgres_fdw nodes.
type InstalledPostgresFDWRuntime interface {
	EvalPostgresFDWConnection(PostgresFDWConnectionExpr) (sqltype.Value, error)
	OpenPostgresFDWConnections(PostgresFDWConnectionExpr) (expr.SourceCursor, error)
}
