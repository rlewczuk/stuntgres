package core

import (
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/remote"
)

func (h *statementHost) EnterContribRoutineEnvironment(p *catalog.Procedure) (leave func(error) error, err error) {
	return h.scope().enterRoutineEnvironmentMode(p, false)
}

func (h *statementHost) ExternalSQLHolderLocked() *remote.Holder {
	return h.scope().dblinkOwnerLocked()
}

func (h *statementHost) AuthorizationAs(auth AuthorizationView, user authorization.PrincipalRef) AuthorizationView {
	auth.State.CurrentUser = user
	return auth
}
