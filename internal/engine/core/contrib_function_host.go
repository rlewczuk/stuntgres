package core

import (
	"errors"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core/contrib"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

// contribHost serves exec.ContribRuntime, the methods the executor's contrib
// evaluators call. Its name is matched as a stack frame by
// pgbuffercache_evict_cancellation_test.go and must not change.

func (h *functionHost) GenericFileList(kind functions.GenericFileListKind, dirname string) error {
	return contrib.GenericFileList(h.host(), kind, dirname)
}

func (h *functionHost) GenericFileRead(kind functions.GenericFileReadKind, filename string, length int64, hasLength bool) error {
	return contrib.GenericFileRead(h.host(), kind, filename, length, hasLength)
}

func (h *functionHost) GenericFileTmpdir(oid uint32) error {
	return contrib.GenericFileTmpdir(h.host(), oid)
}

func (h *functionHost) Pgrowlocks(text string, result *sqltype.Descriptor) ([]sqltype.Value, error) {
	return contrib.Pgrowlocks(h.host(), text, result)
}

func (h *functionHost) ValidatePgrowlocks(n plan.InstalledPgrowlocksExpr) error {
	return contrib.ValidatePgrowlocks(h.host(), n)
}

func (h *contribHost) ValidateDblinkGetPkey(n plan.InstalledDblinkGetPkeyExpr) error {
	return contrib.ValidateDblinkGetPkey(h.host(), n)
}

func (h *contribHost) DblinkGetPkey(n plan.InstalledDblinkGetPkeyExpr, name string) ([]string, error) {
	return contrib.DblinkGetPkey(h.host(), n, name)
}

func (h *functionHost) ValidatePgpArmorHeaders(n plan.InstalledPgpArmorHeadersExpr) error {
	return contrib.ValidatePgpArmorHeaders(h.host(), n)
}

func (h *functionHost) ValidateTablefuncNormal(n plan.InstalledTablefuncNormalExpr) error {
	return contrib.ValidateTablefuncNormal(h.host(), n)
}

func (h *functionHost) ValidateConnectby(n plan.InstalledConnectbyExpr) error {
	return contrib.ValidateConnectby(h.host(), n)
}

func (h *functionHost) Connectby(request functions.ConnectbyRequest) ([]sqltype.Value, error) {
	return contrib.Connectby(h.host(), request)
}

func (h *functionHost) TablefuncCrosstab(text, categories string, hash bool, result *sqltype.Descriptor) ([]sqltype.Value, error) {
	return contrib.TablefuncCrosstab(h.host(), text, categories, hash, result)
}

func (h *functionHost) ValidateTablefuncCrosstab(n plan.InstalledTablefuncCrosstabExpr) error {
	return contrib.ValidateTablefuncCrosstab(h.host(), n)
}

func (h *functionHost) XML2XPathTable(args [5]string, result *sqltype.Descriptor, reference expr.RoutineReference) ([]sqltype.Value, error) {
	procedure, ok := reference.(*catalog.Procedure)
	if !ok || procedure == nil {
		return nil, errors.New("xpath_table lacks installed statement authority")
	}
	return contrib.XML2XPathTable(h.host(), args, result, procedure)
}

func (h *functionHost) ValidateXML2XPathTable(n plan.InstalledXML2XPathTableExpr) error {
	return contrib.ValidateXML2XPathTable(h.host(), n)
}

func (h *functionHost) VerifyHeapam(args [6]sqltype.Value, result *sqltype.Descriptor) ([]sqltype.Value, error) {
	return contrib.VerifyHeapam(h.host(), args, result)
}

func (h *functionHost) ValidateVerifyHeapam(n plan.InstalledVerifyHeapamExpr) error {
	return contrib.ValidateVerifyHeapam(h.host(), n)
}

func (h *contribHost) Amcheck(n plan.InstalledAmcheckExpr, oid uint32, flags [3]bool) error {
	return contrib.Amcheck(h.host(), n, oid, flags)
}

func (h *contribHost) PgstattupleStats(n plan.InstalledPgstattupleStatsExpr, input sqltype.Value) ([8]int64, [2]float64, error) {
	return contrib.PgstattupleStats(h.host(), n, input)
}

func (h *contribHost) Pgstattuple(n plan.InstalledPgstattupleExpr, input sqltype.Value) (storage.HeapStatistics, error) {
	return contrib.Pgstattuple(h.host(), n, input)
}

func (h *contribHost) DblinkConnection(
	n plan.InstalledDblinkConnectionExpr,
	values [2]sqltype.Value,
	caller authorization.PrincipalRef,
) (sqltype.Value, error) {
	return h.host().scope().dblinkConnection(n, values, caller)
}

func (h *contribHost) DblinkBuildSQLDelete(n plan.InstalledDblinkBuildSQLDeleteExpr, values [4]sqltype.Value) (string, error) {
	return contrib.DblinkBuildSQLDelete(h.host(), n, values)
}
func (h *contribHost) DblinkBuildSQLInsert(n plan.InstalledDblinkBuildSQLInsertExpr, values [5]sqltype.Value) (string, error) {
	return contrib.DblinkBuildSQLInsert(h.host(), n, values)
}
func (h *contribHost) DblinkBuildSQLUpdate(n plan.InstalledDblinkBuildSQLUpdateExpr, values [5]sqltype.Value) (string, error) {
	return contrib.DblinkBuildSQLUpdate(h.host(), n, values)
}

func (h *contribHost) PgPrewarm(n plan.InstalledPgPrewarmExpr, oid uint32, request storage.PrewarmRequest) (int64, error) {
	return contrib.PgPrewarm(h.host(), n, oid, request)
}
func (h *contribHost) PgFreespace(n plan.InstalledPgFreespaceExpr, oid uint32, block int64) (storage.FreespaceLayout, error) {
	return contrib.PgFreespace(h.host(), n, oid, block)
}
func (h *contribHost) PgFreespaceExtent(n plan.InstalledPgFreespaceExpr, oid uint32) (storage.FreespaceLayout, bool, error) {
	return contrib.PgFreespaceExtent(h.host(), n, oid)
}
func (h *contribHost) Pgvisibility(n plan.InstalledPgvisibilityExpr, oid uint32, block int64) (storage.VisibilityMap, error) {
	return contrib.Pgvisibility(h.host(), n, oid, block)
}
func (h *contribHost) PgvisibilityCheck(n plan.InstalledPgvisibilityExpr, oid uint32) ([]ids.VersionID, error) {
	return contrib.PgvisibilityCheck(h.host(), n, oid)
}
func (h *contribHost) PgvisibilityTruncate(n plan.InstalledPgvisibilityExpr, oid uint32) error {
	return contrib.PgvisibilityTruncate(h.host(), n, oid)
}
func (h *contribHost) Pgsurgery(n plan.InstalledPgsurgeryExpr, oid uint32, tids sqltype.Value) error {
	return contrib.Pgsurgery(h.host(), n, oid, tids)
}

func (h *contribHost) Pageinspect(n plan.InstalledPageinspectExpr, oid uint32) ([]sqltype.BrinStoredColumn, error) {
	return contrib.Pageinspect(h.host(), n, oid)
}

func (h *contribHost) PageinspectHeap(n plan.InstalledPageinspectExpr, oid uint32) ([]sqltype.HeapStoredColumn, error) {
	return contrib.PageinspectHeap(h.host(), n, oid)
}
