package plan

import (
	"context"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// InstalledRuntime is what extension nodes ask of the executor: each accessor
// returns the capability or family contract of one extension provider or
// family. Runtime.Installed returns it; the engine's evaluation context is its
// only implementation.
type InstalledRuntime interface {
	ExtensionPaths() ExtensionPathsRuntime
	InsertUsername() InsertUsernameRuntime
	Amcheck() AmcheckRuntime
	Autoinc() AutoincRuntime
	Autoprewarm() AutoprewarmRuntime
	BtreeGiST() BtreeGiSTRuntime
	Pgcrypto() PgcryptoRuntime
	Cube() CubeRuntime
	Earth() EarthRuntime
	Seg() SegRuntime
	InstalledText() InstalledTextRuntime
	XML2() XML2Runtime
	StockFDW() StockFDWRuntime
	PgPrewarm() PgPrewarmRuntime
	PgStatStatementsReset() PgStatStatementsResetRuntime
	Pgstattuple() PgstattupleRuntime
	Pgsurgery() PgsurgeryRuntime

	Dblink() InstalledDblinkRuntime
	Pageinspect() InstalledPageinspectRuntime
	PgBuffercache() InstalledPgBuffercacheRuntime
	PgFreespace() InstalledPgFreespaceRuntime
	PgStatStatements() InstalledPgStatStatementsRuntime
	Pgvisibility() InstalledPgvisibilityRuntime
	PostgresFDW() InstalledPostgresFDWRuntime
}

// ExtensionPathsRuntime is the per-wrapper contract of pg_extension_update_paths sources.
type ExtensionPathsRuntime interface {
	OpenExtensionPaths(ExtensionPathsExpr) ([]sqltype.Value, error)
}

// InsertUsernameRuntime is the per-wrapper contract of insert_username nodes.
type InsertUsernameRuntime interface {
	EvalInsertUsername(InsertUsernameExpr) (sqltype.Value, error)
}

// AmcheckRuntime is the per-wrapper contract of amcheck nodes.
type AmcheckRuntime interface {
	EvalAmcheck(InstalledAmcheckExpr) (sqltype.Value, error)
}

// AutoincRuntime is the per-wrapper contract of autoinc nodes.
type AutoincRuntime interface {
	EvalInstalledAutoinc(InstalledAutoincExpr) (sqltype.Value, error)
}

// AutoprewarmRuntime is the per-wrapper contract of autoprewarm nodes.
type AutoprewarmRuntime interface {
	EvalAutoprewarm(InstalledAutoprewarmExpr) (sqltype.Value, error)
}

// BtreeGiSTRuntime is the per-wrapper contract of btree_gist nodes.
type BtreeGiSTRuntime interface {
	EvalInstalledBtreeGiST(InstalledBtreeGiSTExpr) (sqltype.Value, error)
}

// PgcryptoRuntime is the per-wrapper contract of pgcrypto nodes.
type PgcryptoRuntime interface {
	InitializePgcrypto(*catalog.Procedure, ids.ObjectRef) error
}

// CubeRuntime is the per-wrapper contract of cube nodes.
type CubeRuntime interface {
	EvalInstalledCubeSpatial(InstalledCubeSpatialExpr) (sqltype.Value, error)
}

// EarthRuntime is the per-wrapper contract of earthdistance nodes.
type EarthRuntime interface {
	EvalInstalledEarthPoint(InstalledEarthPointExpr) (sqltype.Value, error)
}

// SegRuntime is the per-wrapper contract of seg nodes.
type SegRuntime interface {
	EvalInstalledSegInterval(InstalledSegIntervalExpr) (sqltype.Value, error)
}

// InstalledTextRuntime is the per-wrapper contract of installed text nodes.
type InstalledTextRuntime interface {
	EvalInstalledText(InstalledTextExpr) (sqltype.Value, error)
}

// XML2Runtime is the per-wrapper contract of xml2 nodes.
type XML2Runtime interface {
	EvalXML2(InstalledXML2Expr) (sqltype.Value, error)
}

// StockFDWRuntime is the per-wrapper contract of stock FDW nodes.
type StockFDWRuntime interface {
	EvalStockFDW(StockFDWExpr) (sqltype.Value, error)
}

// PgPrewarmRuntime is the per-wrapper contract of pg_prewarm nodes.
type PgPrewarmRuntime interface {
	EvalPgPrewarm(InstalledPgPrewarmExpr) (sqltype.Value, error)
}

// PgStatStatementsResetRuntime is the per-wrapper contract of pg_stat_statements reset nodes.
type PgStatStatementsResetRuntime interface {
	EvalPgStatStatementsReset(InstalledPgStatStatementsResetExpr) (sqltype.Value, error)
}

// PgstattupleRuntime is the per-wrapper contract of pgstattuple nodes.
type PgstattupleRuntime interface {
	EvalPgstattuple(InstalledPgstattupleExpr) (sqltype.Value, error)
	EvalPgstattupleStats(InstalledPgstattupleStatsExpr) (sqltype.Value, error)
}

// PgsurgeryRuntime is the per-wrapper contract of pg_surgery nodes.
type PgsurgeryRuntime interface {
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
