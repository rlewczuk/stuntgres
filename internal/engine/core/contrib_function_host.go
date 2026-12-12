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

func (h *functionHost) Contrib() functions.ContribRuntime { return contrib.RuntimeOf(h.host()) }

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

func (h *functionHost) ValidateVerifyHeapam(n plan.InstalledVerifyHeapamExpr) error {
	return contrib.ValidateVerifyHeapam(h.host(), n)
}

func (r contribRuntime) DblinkAsync(
	n plan.InstalledDblinkAsyncExpr,
	values [2]sqltype.Value,
	caller authorization.PrincipalRef,
) (sqltype.Value, error) {
	return r.Host.scope().dblinkAsync(n, values, caller)
}

func (r contribRuntime) DblinkConnection(
	n plan.InstalledDblinkConnectionExpr,
	values [3]sqltype.Value,
	caller authorization.PrincipalRef,
) (sqltype.Value, error) {
	return r.Host.scope().dblinkConnection(n, values, caller)
}

func (r contribRuntime) DblinkCursor(
	n plan.InstalledDblinkCursorExpr,
	values [4]sqltype.Value,
	caller authorization.PrincipalRef,
) (sqltype.Value, error) {
	return r.Host.scope().dblinkCursor(n, values, caller)
}

func (r contribRuntime) DblinkFetch(
	n plan.InstalledDblinkFetchExpr,
	values [4]sqltype.Value,
	caller authorization.PrincipalRef,
	input sqltype.InputEnvironment,
) ([]sqltype.Value, error) {
	return r.Host.scope().dblinkFetch(n, values, caller, input)
}

func (r contribRuntime) DblinkGetResult(
	n plan.InstalledDblinkGetResultExpr,
	values [2]sqltype.Value,
	caller authorization.PrincipalRef,
	input sqltype.InputEnvironment,
) ([]sqltype.Value, error) {
	return r.Host.scope().dblinkGetResult(n, values, caller, input)
}

func (r contribRuntime) DblinkQuery(
	n plan.InstalledDblinkQueryExpr,
	values [3]sqltype.Value,
	caller authorization.PrincipalRef,
	input sqltype.InputEnvironment,
) ([]sqltype.Value, error) {
	return r.Host.scope().dblinkQuery(n, values, caller, input)
}

func (r contribRuntime) DblinkNotify(
	n plan.InstalledDblinkNotifyExpr,
	name string,
	caller authorization.PrincipalRef,
) ([]catalog.ExternalSQLNotification, error) {
	return r.Host.scope().dblinkNotify(n, name, caller)
}
