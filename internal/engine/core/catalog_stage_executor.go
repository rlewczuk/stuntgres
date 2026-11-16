package core

import (
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
)

// BeginAuthorizedCatalogStage begins a catalog stage over the catalog read of
// auth and records auth as the authority the stage is built under. It reads
// only its arguments, so it has no Engine.Mu contract: a caller may begin a
// stage inside or outside a lock window.
func (e *Engine) BeginAuthorizedCatalogStage(auth AuthorizationView, sess *session.Session) *CatalogStage {
	stage := e.BeginCatalogStage(auth.Catalog)
	stage.AuthorizeLocked(auth, sess)
	return stage
}

// ValidateAndPublishCatalogStage validates stage and publishes it for the
// statement of scope. The publish fails with ids.ErrCatalogReplaced unless
// the stage was begun over the catalog of epoch. Engine.Mu is not held on
// entry or on return. The stage is not discarded here: the caller that began
// it discards it.
func (e *Engine) ValidateAndPublishCatalogStage(scope *StatementScope, stage *CatalogStage, epoch ids.CatalogEpoch) error {
	validated, err := e.ValidateCatalogStage(scope.Op.Context(), stage)
	if err != nil {
		return err
	}
	_, err = e.PublishCatalogOperation(scope.Op, scope, validated, PublishToken{Epoch: epoch})
	return err
}
