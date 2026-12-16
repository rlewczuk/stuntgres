package schemacmds

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/fdw"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/tablecmds"
	"stuntgres/internal/parser"
)

// ExecuteForeignDDL runs the foreign-data DDL: FOREIGN DATA WRAPPER, SERVER
// and USER MAPPING statements, CREATE, ALTER and DROP FOREIGN TABLE, and
// IMPORT FOREIGN SCHEMA. Wrapper validations run with Engine.Mu released,
// before one publication.
func ExecuteForeignDDL(scope *core.StatementScope, s *parser.ForeignDDL, count int) (outcome core.Result, err error) {
	defer scope.CompleteUtilityOnSuccess(&err)
	e := scope.Engine()
	if count != 0 {
		return core.Result{}, fmt.Errorf("stuntgres: got %d arguments, want 0", count)
	}
	if s.Kind == "table" && s.Action == "alter" {
		return tablecmds.ExecuteForeignTableAlter(scope, s)
	}
	if s.Action == "import" {
		return executeForeignImport(scope, s)
	}
	op := scope.Op
	e.Mu.Lock()
	stage, pending, jobs, roots, err := stageForeignDDLLocked(scope, s)
	e.Mu.Unlock()
	defer e.DiscardCatalogStage(stage)
	if err != nil {
		return core.Result{}, err
	}
	if err := pending.Finish(scope); err != nil {
		return core.Result{}, err
	}
	if len(roots) != 0 {
		for _, address := range roots {
			stage.MarkDrop(address, catalog.DropProvenance{Original: true})
		}
		drop := core.StageDropProvider(op.Context(), stage, scope, nil, nil)
		dependencies, err := drop.PrepareExpressionDependencies(roots, s.Mode, ids.ObjectAddress{})
		if err != nil {
			return core.Result{}, err
		}
		if err = stage.ApplySelectedDropRoots(dependencies); err != nil {
			return core.Result{}, err
		}
		if err = drop.ApplyExpressionDependencies(dependencies); err != nil {
			return core.Result{}, err
		}
		if err := drop.ApplyOwnedExpressionDependencies(dependencies); err != nil {
			return core.Result{}, err
		}
	}
	scope.ReleaseReplacementRead()
	if s.Kind == "table" && s.Action == "create" {
		created, err := finishForeignTableCreation(scope, stage, jobs)
		return core.Result{Created: created}, err
	}
	if err := fdw.RunValidations(op.Context(), scope, jobs); err != nil {
		return core.Result{}, err
	}
	err = e.ValidateAndPublishCatalogStage(scope, stage, stage.Base.Epoch())
	return core.Result{}, err
}

// stageForeignDDLLocked is the lock window of ExecuteForeignDDL.
// Engine.Mu is held on entry and on every return.
func stageForeignDDLLocked(scope *core.StatementScope, s *parser.ForeignDDL) (
	*core.CatalogStage,
	*tablecmds.PendingPartitionDefinition,
	[]fdw.Validation,
	[]ids.ObjectAddress,
	error,
) {
	e := scope.Engine()
	op := scope.Op
	auth, err := e.AuthorizationLocked(op)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	stage := e.BeginAuthorizedCatalogStage(auth, op.Session)
	var pending *tablecmds.PendingPartitionDefinition
	var jobs []fdw.Validation
	var roots []ids.ObjectAddress
	if s.Action == "create" && s.Kind == "table" && s.Table.PartitionOf != nil {
		host := tablecmds.NewTableHost(e, op, stage)
		jobs, roots, err = fdw.StageTableUsing(host, auth, s, scope.Input, func(syntax *parser.CreateTable, namespace ids.ObjectAddress) error {
			var createErr error
			pending, createErr = tablecmds.SchemaPartitionTableLocked(e, scope, auth, stage, syntax, namespace, catalog.ForeignRelation)
			return createErr
		})
	} else {
		jobs, roots, err = stageForeignLocked(scope, auth, stage, s)
	}
	return stage, pending, jobs, roots, err
}

// stageForeignLocked stages WRAPPER, SERVER, USER MAPPING and CREATE or
// DROP FOREIGN TABLE through fdw.StageDDL on the statement's ddlHost.
func stageForeignLocked(
	scope *core.StatementScope,
	auth core.AuthorizationView,
	stage *core.CatalogStage,
	s *parser.ForeignDDL,
) ([]fdw.Validation, []ids.ObjectAddress, error) {
	e := scope.Engine()
	host := tablecmds.NewTableHost(e, scope.Op, stage)
	if s.Action == "drop" {
		if err := host.RecordDependencyPath(auth); err != nil {
			return nil, nil, err
		}
	}
	return fdw.StageDDL(host, auth, s, scope.Input)
}
