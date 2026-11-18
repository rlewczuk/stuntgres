package core

import (
	"errors"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core/contrib"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

// contribRuntime implements exec.ContribRuntime: the contrib leaf's runtime
// over the statement host, plus the contrib bodies that stay in core
// (pg_buffercache, the stock FDW validator, dblink connections and pageinspect
// notices). It is one pointer wide, so Contrib returns it without allocating.
type contribRuntime struct {
	contrib.Runtime[AuthorizationView, *statementHost]
}

var _ exec.ContribRuntime = contribRuntime{}

func (h *statementHost) Contrib() exec.ContribRuntime { return contribRuntime{contrib.RuntimeOf(h)} }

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

func (r contribRuntime) DblinkConnection(
	n plan.InstalledDblinkConnectionExpr,
	values [2]sqltype.Value,
	caller authorization.PrincipalRef,
) (sqltype.Value, error) {
	return r.Host.scope().dblinkConnection(n, values, caller)
}
