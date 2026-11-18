package tablecmds

import (
	"fmt"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

// Called with e.mu held; every return releases it. Preflight the whole group
// and its stable-column AUTO sequence dependencies before publication.
func DropTableAndUnlock(
	e *core.Engine,
	scope *core.StatementScope,
	op *session.Operation,
	auth core.AuthorizationView,
	s *parser.DropTable,
	count int,
) (core.Result, error) {
	if count != 0 {
		e.Mu.Unlock()
		return core.Result{}, fmt.Errorf("stuntgres: got %d arguments, want 0", count)
	}
	if len(s.Names) == 0 || s.Mode != parser.DropRestrict && s.Mode != parser.DropCascade {
		e.Mu.Unlock()
		return core.Result{}, fmt.Errorf("stuntgres: invalid table drop")
	}
	refs, notices, err := table.DropTargets(NewTableHost(e, op, nil), auth, s)
	if err != nil {
		e.Mu.Unlock()
		return core.Result{}, err
	}
	temporary := true
	for _, ref := range refs {
		relation := auth.Catalog.Get(ref.Address)
		namespace := auth.Catalog.MustNamespace(relation.Namespace())
		if namespace.Temporary != op.Session.SessionToken {
			temporary = false
			break
		}
	}
	if len(refs) == 0 {
		e.Mu.Unlock()
		for _, notice := range notices {
			op.EmitNotice(session.LevelNotice, notice)
		}
		return core.Result{}, nil
	}
	// Ordinary roots need AX too; the partition closure helper below cannot
	// supply this hold for nonpartitioned tables. Readmit the captured group
	// after all waits, before constructing its one private candidate.
	e.Mu.Unlock()
	slices.SortFunc(refs, ids.CompareRefObjectID)
	for _, ref := range refs {
		if err := scope.AcquireSequence(ref, lock.AccessExclusive, true); err != nil {
			return core.Result{}, err
		}
	}
	e.Mu.Lock()
	stage, base, changes, notices, err := restageTableDropLocked(e, scope, op, s, refs, temporary)
	e.Mu.Unlock()
	defer e.DiscardCatalogStage(stage)
	if err != nil {
		return core.Result{}, err
	}
	for _, ref := range refs {
		stage.MarkDrop(ref.Address, catalog.DropProvenance{Original: true})
		if err := scope.AcquirePartitionDropLocks(ref); err != nil {
			return core.Result{}, err
		}
	}
	targets := make([]ids.ObjectAddress, len(refs))
	for i, ref := range refs {
		targets[i] = ref.Address
	}
	drop := core.StageDropProvider(op.Context(), stage, scope, changes, nil)
	dependencies, err := drop.PrepareExpressionDependencies(targets, s.Mode, ids.ObjectAddress{})
	if err != nil {
		return core.Result{}, err
	}
	for _, ref := range refs {
		if err := stage.Remove(ref); err != nil {
			return core.Result{}, err
		}
	}
	if err = drop.ApplyExpressionDependencies(dependencies); err != nil {
		return core.Result{}, err
	}
	if err := drop.ApplyOwnedExpressionDependencies(dependencies); err != nil {
		return core.Result{}, err
	}
	if err := scope.CheckPendingRelationDrops(stage); err != nil {
		return core.Result{}, err
	}
	prepared, err := e.ValidateCatalogStage(op.Context(), stage)
	if err != nil {
		return core.Result{}, err
	}
	if temporary {
		if err := e.StageCatalogOverlay(scope, stage, changes); err != nil {
			return core.Result{}, err
		}
		scope.Owner.AccessedTemporary = true
		view.EmitCascade(op, stage.Drop.CascadeNames)
		for _, notice := range notices {
			op.EmitNotice(session.LevelNotice, notice)
		}
		return core.Result{}, nil
	}
	_, err = e.PublishCatalogOperation(op, scope, prepared, core.PublishToken{Epoch: base.Epoch()})
	if err != nil {
		return core.Result{}, err
	}
	scope.CompleteUtility()
	view.EmitCascade(op, append(stage.Drop.SchemaCascadeNames, stage.Drop.CascadeNames...))
	for _, notice := range notices {
		op.EmitNotice(session.LevelNotice, notice)
	}
	return core.Result{}, nil
}

// restageTableDropLocked reauthorizes DROP TABLE after its lock waits, checks
// that the targets resolve to the same relations and begins the drop stage.
// It returns the catalog the stage began from, the private journal of a
// temporary-only drop and the fresh notices. A stage that began before a
// failed check is returned with the error, so that the caller discards it.
// Engine.Mu is held on entry and on every return.
func restageTableDropLocked(
	e *core.Engine,
	scope *core.StatementScope,
	op *session.Operation,
	s *parser.DropTable,
	refs []ids.ObjectRef,
	temporary bool,
) (*core.CatalogStage, catalog.Read, *session.Journal, []sqlstate.Error, error) {
	auth, err := e.AuthorizationLocked(op)
	if err != nil {
		return nil, catalog.Read{}, nil, nil, err
	}
	for _, ref := range refs {
		if auth.Catalog.Get(ref.Address) == nil {
			return nil, catalog.Read{}, nil, nil, ids.ErrCatalogReplaced
		}
	}
	fresh, notices, err := table.DropTargets(NewTableHost(e, op, nil), auth, s)
	if err != nil {
		return nil, catalog.Read{}, nil, nil, err
	}
	if len(fresh) != len(refs) {
		return nil, catalog.Read{}, nil, nil, ids.ErrCatalogReplaced
	}
	slices.SortFunc(fresh, ids.CompareRefObjectID)
	for i := range refs {
		if fresh[i] != refs[i] {
			return nil, catalog.Read{}, nil, nil, ids.ErrCatalogReplaced
		}
	}
	base := auth.Catalog
	var changes *session.Journal
	if temporary {
		changes = scope.PendingCatalog().Clone()
	}
	stage := e.BeginCatalogStage(base)
	stage.AuthorizeLocked(auth, op.Session)
	path, err := core.ReferencePath(auth)
	if err != nil {
		return stage, catalog.Read{}, nil, nil, err
	}
	stage.Drop.DependencyPath = path
	return stage, base, changes, notices, nil
}
