package tablecmds

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/parser"
)

// Called by the existing ALTER executor with Engine.mu held. Flag-only and
// relation-option lists stage only metadata: no storage clone, row scan, policy
// copy or definition OID reminting. StatementScope owns merge/publication.
func stageRowSecurityFlagsAndUnlock(
	scope *core.StatementScope,
	auth core.AuthorizationView,
	old, next *catalog.Relation,
	actions []parser.AlterTableAction,
) (core.Result, error) {
	e := scope.Engine()
	op := scope.Op
	changes, err := captureRowSecurityFlagsLocked(scope, auth, old, next, actions)
	e.Mu.Unlock()
	if err != nil {
		return core.Result{}, err
	}
	if next == old {
		return core.Result{}, op.Context().Err()
	}
	if old.Revision() == ids.DefinitionRevision(^uint64(0)) {
		return core.Result{}, fmt.Errorf("stuntgres: definition revision exhausted")
	}
	next.ObjectRevision = old.Revision() + 1
	stage := e.BeginAuthorizedCatalogStage(auth, op.Session)
	defer e.DiscardCatalogStage(stage)
	if err := stage.Replace(next); err != nil {
		return core.Result{}, err
	}
	if _, err := e.ValidateCatalogStage(op.Context(), stage); err != nil {
		return core.Result{}, err
	}
	e.Mu.Lock()
	err = scope.ValidateLockedRelation()
	if err == nil {
		e.CatalogChangeLocked(changes, old.Address(), next)
		scope.InstallCatalog(changes)
	}
	e.Mu.Unlock()
	return core.Result{}, err
}

// captureRowSecurityFlagsLocked records the catalog authority of the ALTER,
// runs the sepgsql post-alter checks of the flag actions and captures the
// statement's pending catalog. It captures nothing when next is old.
// Engine.Mu is held on entry and on every return.
func captureRowSecurityFlagsLocked(
	scope *core.StatementScope,
	auth core.AuthorizationView,
	old, next *catalog.Relation,
	actions []parser.AlterTableAction,
) (*session.Journal, error) {
	e := scope.Engine()
	scope.CatalogAuthority = auth.CatalogAuthorityLocked(scope.LockedRef, e.Catalog.State.Get(old.Address()))
	for _, action := range actions {
		if table.RelationOptionsAction(action.Action) && len(action.Options) == 0 {
			continue
		}
		if err := auth.View.SepgsqlRelationPostAlter(next); err != nil {
			return nil, err
		}
	}
	if next == old {
		return nil, nil
	}
	return scope.PendingCatalog().Clone(), nil
}
