package core

import (
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
)

// The exec.Host capability groups. Like statementHost, each is a defined type
// over StatementScope, so an accessor is a free pointer conversion: the
// one-word interface it returns never allocates. A group's methods leave
// statementHost; code shared with other groups stays on the scope.
type (
	// functionHost implements the Runtime interfaces of package functions.
	// Its methods are entry points only: each enters a leaf package or
	// statement code with the statement host.
	functionHost           StatementScope
	contribHost            StatementScope
	textSearchHost         StatementScope
	catalogInquiryHost     StatementScope
	sessionInquiryHost     StatementScope
	transactionInquiryHost StatementScope
)

var (
	_ exec.ContribRuntime            = (*contribHost)(nil)
	_ exec.TextSearchRuntime         = (*textSearchHost)(nil)
	_ exec.CatalogInquiryRuntime     = (*catalogInquiryHost)(nil)
	_ exec.SessionInquiryRuntime     = (*sessionInquiryHost)(nil)
	_ exec.TransactionInquiryRuntime = (*transactionInquiryHost)(nil)
)

func (h *statementHost) Contrib() exec.ContribRuntime       { return (*contribHost)(h) }
func (h *statementHost) TextSearch() exec.TextSearchRuntime { return (*textSearchHost)(h) }
func (h *statementHost) CatalogInquiry() exec.CatalogInquiryRuntime {
	return (*catalogInquiryHost)(h)
}
func (h *statementHost) SessionInquiry() exec.SessionInquiryRuntime {
	return (*sessionInquiryHost)(h)
}
func (h *statementHost) TransactionInquiry() exec.TransactionInquiryRuntime {
	return (*transactionInquiryHost)(h)
}

func (h *statementHost) FunctionHost() any     { return (*functionHost)(h) }
func (h *functionHost) host() *statementHost   { return (*statementHost)(h) }
func (h *functionHost) scope() *StatementScope { return (*StatementScope)(h) }

// evaluation is the executor context a function node was evaluated in.
// *exec.Context is the only expr.Context that reaches a statement.
func evaluation(c expr.Context) *exec.Context {
	e, _ := c.(*exec.Context)
	return e
}

var (
	_ functions.BlockingRuntime = (*functionHost)(nil)
)

// host is the statement host behind a group, for the shared host methods
// (environments, notices) a group body calls.
func (h *contribHost) host() *statementHost            { return (*statementHost)(h) }
func (h *textSearchHost) host() *statementHost         { return (*statementHost)(h) }
func (h *catalogInquiryHost) host() *statementHost     { return (*statementHost)(h) }
func (h *sessionInquiryHost) host() *statementHost     { return (*statementHost)(h) }
func (h *transactionInquiryHost) host() *statementHost { return (*statementHost)(h) }
