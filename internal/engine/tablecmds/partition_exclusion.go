package tablecmds

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
)

func executePartitionExclusionAddAndUnlock(
	e *core.Engine,
	scope *core.StatementScope,
	op *session.Operation,
	auth core.AuthorizationView,
	raw *parser.AlterTable,
	table *catalog.Relation,
) (core.Result, error) {
	ref := e.Catalog.Domain.Ref(auth.Catalog.Epoch(), table.Address())
	e.Mu.Unlock()
	if err := scope.AcquirePartitionDescendants(ref, lock.AccessExclusive); err != nil {
		return core.Result{}, err
	}
	e.Mu.Lock()
	stage, err := stagePartitionExclusionsLocked(e, scope, op, raw, table)
	e.Mu.Unlock()
	defer e.DiscardCatalogStage(stage)
	if err != nil {
		return core.Result{}, err
	}
	if _, err = e.ValidateCatalogStage(op.Context(), stage); err != nil {
		return core.Result{}, err
	}
	return core.Result{}, e.StageCatalogOverlay(scope, stage, scope.PendingCatalog().Clone())
}

// stagePartitionExclusionsLocked is the lock window of executePartitionExclusionAddAndUnlock.
// Engine.Mu is held on entry and on every return.
func stagePartitionExclusionsLocked(
	e *core.Engine,
	scope *core.StatementScope,
	op *session.Operation,
	raw *parser.AlterTable,
	table *catalog.Relation,
) (*core.CatalogStage, error) {
	auth, err := e.StatementAuthorizationLocked(op, raw)
	if err != nil {
		return nil, err
	}
	if auth.Catalog.Get(table.Address()) != table {
		return nil, ids.ErrCatalogReplaced
	}
	stage := e.BeginAuthorizedCatalogStage(auth, op.Session)
	stage.Indexes().Output = scope.Output
	for _, descriptor := range scope.PartitionRelations {
		stage.DomainBases = append(stage.DomainBases, descriptor)
	}
	err = partition.StageExclusions(NewTableHost(e, op, stage), auth, scope.Input, table, raw)
	return stage, err
}
