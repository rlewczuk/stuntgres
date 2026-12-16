package core

import (
	"iter"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/remote"
)

func (h *statementHost) EnterContribRoutineEnvironment(p *catalog.Procedure) (leave func(error) error, err error) {
	return h.scope().enterRoutineEnvironmentMode(p, false)
}

func (h *statementHost) ExternalSQLHolderLocked() *remote.Holder {
	physical := h.scope().Op.Session
	physical.Mu.Lock()
	owner := PayloadOf(physical).externalSQL
	physical.Mu.Unlock()
	return owner
}

func (h *statementHost) AttachExternalSQLHolderLocked() (*remote.Holder, error) {
	return h.scope().externalSQLHolder()
}

func (h *statementHost) LookupDblinkConnectionLocked(name string, named bool) catalog.ExternalSQLConnection {
	physical := h.scope().Op.Session
	physical.Mu.Lock()
	var connection catalog.ExternalSQLConnection
	if holder := PayloadOf(physical).externalSQL; holder != nil {
		connection = holder.LookupDblinkConnection(name, named)
	}
	physical.Mu.Unlock()
	return connection
}

func (h *statementHost) DblinkProvider() *catalog.ExternalSQLProviderDefinition {
	return h.scope().Engine().Foreign.DblinkProvider()
}

func (h *statementHost) ForeignProcedureTokens() iter.Seq[*catalog.ForeignProcedure] {
	return h.scope().Engine().Foreign.ProcedureTokens()
}

func (h *statementHost) AuthorizationAs(auth AuthorizationView, user authorization.PrincipalRef) AuthorizationView {
	auth.State.CurrentUser = user
	return auth
}
