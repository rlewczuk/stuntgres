package core

import (
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
)

// functionHost implements the host-backed Runtime interfaces of package
// functions. Like statementHost, it is a defined type over StatementScope, so
// FunctionHost is a free pointer conversion: the one-word interface it returns
// never allocates. Its methods are entry points only: each enters a leaf
// package or statement code with the statement host. Shared state stays on
// the scope.
type functionHost StatementScope

func (h *statementHost) FunctionHost() any     { return (*functionHost)(h) }
func (h *functionHost) host() *statementHost   { return (*statementHost)(h) }
func (h *functionHost) scope() *StatementScope { return (*StatementScope)(h) }

// evaluation is the executor context a function node was evaluated in.
// *exec.Context is the only expr.Context that reaches a statement.
func evaluation(c expr.Context) *exec.Context {
	e, _ := c.(*exec.Context)
	return e
}

var _ functions.FunctionHost = (*functionHost)(nil)

// QueueNotification and LargeObject are shared with nativetrig.Host.
func (h *functionHost) QueueNotification(channel, payload string) error {
	return h.scope().queueNotification(channel, payload)
}

func (h *functionHost) LargeObject(r functions.LargeObjectRequest) (functions.LargeObjectResult, error) {
	return h.host().LargeObject(r)
}

// The installed wrappers of package plan validate against the function host.
var _ interface {
	ValidatePgrowlocks(plan.InstalledPgrowlocksExpr) error
	ValidatePgpArmorHeaders(plan.InstalledPgpArmorHeadersExpr) error
	ValidateTablefuncNormal(plan.InstalledTablefuncNormalExpr) error
	ValidateConnectby(plan.InstalledConnectbyExpr) error
	ValidateTablefuncCrosstab(plan.InstalledTablefuncCrosstabExpr) error
	ValidateVerifyHeapam(plan.InstalledVerifyHeapamExpr) error
	ValidateXML2XPathTable(plan.InstalledXML2XPathTableExpr) error
} = (*functionHost)(nil)
