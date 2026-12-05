package schemacmds

import (
	"fmt"
	"slices"
	"strings"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

// ExecuteDropExtension runs DROP EXTENSION: it removes the selected
// extensions and their dependents in one ownership stage, after taking the
// relation locks with Engine.Mu released.
func ExecuteDropExtension(scope *core.StatementScope, s *parser.DropExtension, count int) (core.Result, error) {
	e := scope.Engine()
	if count != 0 {
		return core.Result{}, fmt.Errorf("stuntgres: got %d arguments, want 0", count)
	}
	e.Mu.Lock()
	selected, roots, stage, err := stageDropExtensionLocked(scope, s)
	e.Mu.Unlock()
	if err != nil {
		return core.Result{}, err
	}
	defer e.DiscardCatalogStage(stage)
	for _, address := range access.OwnershipRelationLocks(stage.Base, roots, nil) {
		if err := scope.AcquireSequence(e.Catalog.Domain.Ref(stage.Base.Epoch(), address), lock.AccessExclusive, true); err != nil {
			return core.Result{}, err
		}
	}
	for _, address := range roots {
		stage.MarkDrop(address, catalog.DropProvenance{Original: slices.Contains(selected, address)})
	}
	subject := ids.ObjectAddress{}
	if len(selected) == 1 {
		subject = selected[0]
	}
	drop := core.StageDropProvider(scope.Op.Context(), stage, scope, nil, nil)
	dependencies, err := drop.PrepareExpressionDependencies(roots, s.Mode, subject)
	if err != nil {
		if diagnostic, ok := err.(*sqlstate.Error); ok && diagnostic.Code == "2BP01" && len(selected) > 1 {
			diagnostic.Message = "cannot drop desired object(s) because other objects depend on them"
		}
		return core.Result{}, err
	}
	e.Mu.Lock()
	for _, address := range roots {
		if err = stage.RemoveObjectLocked(e.Catalog.Domain.Ref(stage.Base.Epoch(), address), false); err != nil {
			break
		}
	}
	e.Mu.Unlock()
	if err != nil {
		return core.Result{}, err
	}
	if err = drop.ApplyExpressionDependencies(dependencies); err != nil {
		return core.Result{}, err
	}
	if err = drop.ApplyOwnedExpressionDependencies(dependencies); err != nil {
		return core.Result{}, err
	}
	scope.ReleaseReplacementRead()
	result, err := core.PublishOwnership(e, scope, stage)
	if err == nil && s.Mode == parser.DropCascade && len(stage.Drop.CascadeNames) > 0 {
		message, detail := stage.Drop.CascadeNames[0], ""
		if len(stage.Drop.CascadeNames) > 1 {
			message = fmt.Sprintf("drop cascades to %d other objects", len(stage.Drop.CascadeNames))
			detail = strings.Join(stage.Drop.CascadeNames, "\n")
		}
		scope.Op.EmitNotice(session.LevelNotice, sqlstate.Error{Severity: "NOTICE", SeverityUnlocalized: "NOTICE", Code: "00000", Message: message, Detail: detail})
	}
	return result, err
}

// stageDropExtensionLocked is the lock window of ExecuteDropExtension.
// Engine.Mu is held on entry and on every return.
func stageDropExtensionLocked(
	scope *core.StatementScope,
	s *parser.DropExtension,
) ([]ids.ObjectAddress, []ids.ObjectAddress, *core.CatalogStage, error) {
	e := scope.Engine()
	auth, err := e.AuthorizationLocked(scope.Op)
	if err != nil {
		return nil, nil, nil, err
	}
	selected, err := extension.DropTargets(auth, auth.View, s, func(n sqlstate.Error) { scope.Op.EmitNotice(session.LevelNotice, n) })
	if err != nil {
		return nil, nil, nil, err
	}
	roots := extension.RemovalRoots(auth.Catalog, selected)
	stage := core.OwnershipStage(e, auth, scope.Op)
	stage.Drop.DependencyPath, _ = core.ReferencePath(auth)
	return selected, roots, stage, nil
}
