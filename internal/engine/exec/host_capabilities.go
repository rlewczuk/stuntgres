package exec

import (
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// Host.Contrib returns ContribRuntime, the remaining capability group.
// Executor forwarding resolves the live host and owns detached diagnostics
// before calling this group. Like Host, every method is called without
// Engine.mu held.

// ContribRuntime supplies remaining executor and plan-validation contrib
// capabilities; host-backed function nodes use their functions Runtime directly.
type ContribRuntime interface {
	StockFDWValidate(plan.StockFDWExpr, [2]sqltype.Value) error
	ValidatePgrowlocks(n plan.InstalledPgrowlocksExpr) error
	ValidateDblinkGetPkey(n plan.InstalledDblinkGetPkeyExpr) error
	DblinkGetPkey(n plan.InstalledDblinkGetPkeyExpr, name string) ([]string, error)
	ValidatePgpArmorHeaders(n plan.InstalledPgpArmorHeadersExpr) error
	ValidateTablefuncNormal(n plan.InstalledTablefuncNormalExpr) error
	ValidateConnectby(n plan.InstalledConnectbyExpr) error
	ValidateTablefuncCrosstab(n plan.InstalledTablefuncCrosstabExpr) error
	ValidateXML2XPathTable(plan.InstalledXML2XPathTableExpr) error
	PgBuffercache(result *sqltype.Descriptor) (expr.SourceCursor, error)
	PgBuffercacheNUMA(result *sqltype.Descriptor) (expr.SourceCursor, error)
	PgBuffercacheEviction(n plan.InstalledPgBuffercacheEvictionExpr, input int64) ([3]int64, error)
	PgBuffercacheAggregate(n plan.InstalledPgBuffercacheAggregateExpr) (functions.PgBuffercacheCounts, error)
	ValidateVerifyHeapam(n plan.InstalledVerifyHeapamExpr) error
	Amcheck(n plan.InstalledAmcheckExpr, oid uint32, options [3]bool) error
	PgstattupleStats(n plan.InstalledPgstattupleStatsExpr, input sqltype.Value) ([8]int64, [2]float64, error)
	Pgstattuple(n plan.InstalledPgstattupleExpr, input sqltype.Value) (storage.HeapStatistics, error)
	DblinkBuildSQLDelete(n plan.InstalledDblinkBuildSQLDeleteExpr, values [4]sqltype.Value) (string, error)
	DblinkConnection(n plan.InstalledDblinkConnectionExpr, values [2]sqltype.Value, caller authorization.PrincipalRef) (sqltype.Value, error)
	PgPrewarm(n plan.InstalledPgPrewarmExpr, oid uint32, request storage.PrewarmRequest) (int64, error)
	PgFreespace(n plan.InstalledPgFreespaceExpr, oid uint32, block int64) (storage.FreespaceLayout, error)
	PgFreespaceExtent(n plan.InstalledPgFreespaceExpr, oid uint32) (storage.FreespaceLayout, bool, error)
	DblinkBuildSQLInsert(n plan.InstalledDblinkBuildSQLInsertExpr, values [5]sqltype.Value) (string, error)
	DblinkBuildSQLUpdate(n plan.InstalledDblinkBuildSQLUpdateExpr, values [5]sqltype.Value) (string, error)
	Pgvisibility(n plan.InstalledPgvisibilityExpr, oid uint32, block int64) (storage.VisibilityMap, error)
	PgvisibilityCheck(n plan.InstalledPgvisibilityExpr, oid uint32) ([]ids.VersionID, error)
	PgvisibilityTruncate(n plan.InstalledPgvisibilityExpr, oid uint32) error
	Pgsurgery(n plan.InstalledPgsurgeryExpr, oid uint32, tids sqltype.Value) error
	Pageinspect(n plan.InstalledPageinspectExpr, index uint32) ([]sqltype.BrinStoredColumn, error)
	PageinspectHeap(n plan.InstalledPageinspectExpr, relation uint32) ([]sqltype.HeapStoredColumn, error)
	PageinspectNotice(notice sqlstate.Error)
}
