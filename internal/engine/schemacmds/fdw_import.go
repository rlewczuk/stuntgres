package schemacmds

import (
	"context"
	"errors"
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/extension"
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
	stage, plan, err := planForeignImportLocked(e, scope, s)
	e.Mu.Unlock()
	defer e.DiscardCatalogStage(stage)
	if err != nil {
		return core.Result{}, err
	}
	scope.ReleaseReplacementRead()
	methods, err := plan.Selection.Methods(core.HostOf(scope))
	if err != nil {
		return core.Result{}, err
	}
	var definitions []fdw.TableDefinition
	var commands []string
	if methods == extension.StockPostgresFDW && extension.StockPostgresFDW.SupportsHandler(plan.Selection.Procedure) {
		request := extension.PostgresFDWImportRequest{
			RemoteSchema: plan.Request.RemoteSchema,
			Server:       plan.Server.Name(),
			Options:      plan.Request.Options,
			Tables:       plan.Request.Tables,
			Except:       plan.Request.Except,
		}
		commands, err = extension.StockPostgresFDW.ImportSchema(scope.Op.Context(), request, func(ctx context.Context) (catalog.ForeignTransaction, error) {
			return scope.EnlistPostgresFDWImport(ctx, &plan, stage)
		})
	} else if importer, ok := methods.(fdw.SchemaImporter); ok {
		definitions, err = importer.ImportForeignSchema(scope.Op.Context(), plan.Request)
	} else {
		err = sqlstate.New("HV00P", fmt.Sprintf(`foreign-data wrapper "%s" does not support IMPORT FOREIGN SCHEMA`, plan.Wrapper.Name()))
	}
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
		if err := executeImportedDefinition(e, scope, table, stage.Base.Epoch()); err != nil {
			return core.Result{}, fdw.ImportError(err, definition.Name)
		}
	}
	if len(commands) != 0 {
		standard, _ := scope.Op.Setting("standard_conforming_strings")
		options := parser.Options{Context: scope.Op.Context(), StandardConformingStrings: standard == "on", Notice: scope.Op.ParseNotice}
		for _, command := range commands {
			if err := executePostgresImportedCommand(e, scope, s, options, command, plan.Server.Name(), stage.Base.Epoch()); err != nil {
				return core.Result{}, err
			}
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
func planForeignImportLocked(e *core.Engine, scope *core.StatementScope, s *parser.ForeignDDL) (*core.CatalogStage, fdw.ImportPlan, error) {
	auth, err := e.AuthorizationLocked(scope.Op)
	if err != nil {
		return nil, fdw.ImportPlan{}, err
	}
	stage := e.BeginAuthorizedCatalogStage(auth, scope.Op.Session)
	plan, err := fdw.PlanImport(tablecmds.NewTableHost(e, scope.Op, stage), auth, s, auth.RestrictedRelations())
	return stage, plan, err
}

func executePostgresImportedCommand(e *core.Engine, scope *core.StatementScope, s *parser.ForeignDDL, options parser.Options, command, server string, epoch ids.CatalogEpoch) error {
	statements, err := parser.ParseWithOptions(command, options)
	if err != nil {
		return postgresImportError(err, command, "")
	}
	if len(statements) != 1 {
		return errors.New("stuntgres: postgres_fdw import did not generate one CREATE FOREIGN TABLE statement")
	}
	table, ok := statements[0].(*parser.ForeignDDL)
	if !ok || table.Kind != "table" || table.Action != "create" || table.Table == nil ||
		len(table.Name.Parts) != 1 || table.Server.Text != server {
		return errors.New("stuntgres: postgres_fdw import did not generate an unqualified CREATE FOREIGN TABLE on the admitted server")
	}
	name := table.Name.Parts[0]
	if !fdw.ImportSelected(s, name.Text) {
		return nil
	}
	// Namespace insertion is AST-only; all reported positions and the
	// internal query must remain in the original, unqualified command.
	namespace := parser.Identifier{Text: s.LocalSchema.Text, Pos: name.Pos}
	table.Name = parser.ObjectName{Parts: []parser.Identifier{namespace, name}}
	table.Table.Name = table.Name
	err = executeImportedDefinition(e, scope, table, epoch)
	return postgresImportError(err, command, name.Text)
}

func postgresImportError(err error, command, table string) error {
	var diagnostic *sqlstate.Error
	if errors.As(err, &diagnostic) && diagnostic.Position != "" && diagnostic.Position != "0" {
		d := *diagnostic
		d.Position, d.InternalPosition, d.InternalQuery = "", d.Position, command
		err = sqlstate.WithDiagnostic(err, &d)
	}
	if table != "" {
		return fdw.ImportError(err, table)
	}
	return err
}

// Each definition consumes a fresh stage over the newest private predecessor.
// The initial IMPORT stage separately retains discovery dependencies, including
// when the provider returns no selected definitions.
func executeImportedDefinition(e *core.Engine, scope *core.StatementScope, table *parser.ForeignDDL, epoch ids.CatalogEpoch) error {
	e.Mu.Lock()
	stage, validations, err := stageImportedTableLocked(e, scope, table, epoch)
	e.Mu.Unlock()
	defer e.DiscardCatalogStage(stage)
	if err != nil {
		return err
	}
	_, err = finishForeignTableCreation(e, scope, stage, validations)
	return err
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
