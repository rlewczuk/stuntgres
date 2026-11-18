package schemacmds

import (
	"fmt"
	"stuntgres/internal/engine/exec"

	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/fdw"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/tablecmds"
	"stuntgres/internal/parser"

	"stuntgres/internal/sqlstate"
)

func executeForeignImport(e *core.Engine, scope *core.StatementScope, s *parser.ForeignDDL) (core.Result, error) {
	if err := core.CheckRestoreEffect(scope.Op); err != nil {
		return core.Result{}, err
	}
	e.Mu.Lock()
	stage, selection, request, wrapperName, err := planForeignImportLocked(e, scope, s)
	e.Mu.Unlock()
	defer e.DiscardCatalogStage(stage)
	if err != nil {
		return core.Result{}, err
	}
	scope.ReleaseReplacementRead()
	methods, err := selection.Methods(core.HostOf(scope))
	if err != nil {
		return core.Result{}, err
	}
	importer, ok := methods.(fdw.SchemaImporter)
	if !ok {
		return core.Result{}, sqlstate.New("HV00P", fmt.Sprintf(`foreign-data wrapper "%s" does not support IMPORT FOREIGN SCHEMA`, wrapperName))
	}
	definitions, err := importer.ImportForeignSchema(scope.Op.Context(), request)
	if err != nil {
		return core.Result{}, err
	}
	// Completed definitions join the current statement's private catalog, never
	// the committed root. Finish alone publishes the complete IMPORT and effects.
	if scope.Catalog == nil {
		scope.Catalog = scope.PendingCatalog().Clone()
	}
	for _, definition := range definitions {
		if err := scope.Op.Context().Err(); err != nil {
			return core.Result{}, err
		}
		if !fdw.ImportSelected(s, definition.Name) {
			continue
		}
		table, err := fdw.ImportedTable(scope.Op.Context(), definition, s)
		if err != nil {
			return core.Result{}, fdw.ImportError(err, definition.Name)
		}
		if err := executeImportedDefinition(e, scope, table, definition.Name, stage.Base.Epoch()); err != nil {
			return core.Result{}, err
		}
	}
	if err = scope.AcquireDefinitionProviders(stage); err != nil {
		return core.Result{}, err
	}
	err = e.ValidateAndPublishCatalogStage(scope, stage, stage.Base.Epoch())
	return core.Result{}, err
}

// planForeignImportLocked is the lock window of executeForeignImport.
// Engine.Mu is held on entry and on every return.
func planForeignImportLocked(e *core.Engine, scope *core.StatementScope, s *parser.ForeignDDL) (
	*core.CatalogStage,
	exec.ForeignHandlerSelection,
	fdw.ImportRequest,
	string,
	error,
) {
	auth, err := e.AuthorizationLocked(scope.Op)
	if err != nil {
		return nil, exec.ForeignHandlerSelection{}, fdw.ImportRequest{}, "", err
	}
	stage := e.BeginAuthorizedCatalogStage(auth, scope.Op.Session)
	selection, request, wrapperName, err := fdw.PlanImport(tablecmds.NewTableHost(e, scope.Op, stage), auth, s, auth.RestrictedRelations())
	return stage, selection, request, wrapperName, err
}

// Each definition consumes a fresh stage over the newest private predecessor.
// The initial IMPORT stage separately retains discovery dependencies, including
// when the provider returns no selected definitions.
func executeImportedDefinition(e *core.Engine, scope *core.StatementScope, table *parser.ForeignDDL, name string, epoch ids.CatalogEpoch) error {
	e.Mu.Lock()
	stage, validations, err := stageImportedTableLocked(e, scope, table, epoch)
	e.Mu.Unlock()
	defer e.DiscardCatalogStage(stage)
	if err != nil {
		return fdw.ImportError(err, name)
	}
	_, err = finishForeignTableCreation(e, scope, stage, validations)
	return fdw.ImportError(err, name)
}

// stageImportedTableLocked checks that the catalog epoch of IMPORT FOREIGN
// SCHEMA is still current and stages one imported foreign table. The stage is
// nil only when that check fails.
// Engine.Mu is held on entry and on every return.
func stageImportedTableLocked(
	e *core.Engine,
	scope *core.StatementScope,
	table *parser.ForeignDDL,
	epoch ids.CatalogEpoch,
) (*core.CatalogStage, []fdw.Validation, error) {
	auth, err := e.AuthorizationLocked(scope.Op)
	if err == nil && e.Catalog.State.Epoch() != epoch {
		err = ids.ErrCatalogReplaced
	}
	if err != nil {
		return nil, nil, err
	}
	stage := e.BeginAuthorizedCatalogStage(auth, scope.Op.Session)
	validations, _, err := fdw.StageTable(tablecmds.NewTableHost(e, scope.Op, stage), auth, table, scope.Input)
	return stage, validations, err
}
