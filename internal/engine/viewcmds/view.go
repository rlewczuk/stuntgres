package viewcmds

import (
	"fmt"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/session"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

// ExecuteCreateView runs CREATE [OR REPLACE] VIEW, including TEMP views,
// which publish through the session's catalog overlay.
func ExecuteCreateView(e *core.Engine, scope *core.StatementScope, createView *parser.CreateView, count int) (core.Result, error) {
	op := scope.Op
	e.Mu.Lock()
	b, base, stage, err := stageCreateViewLocked(e, scope, createView, count, op)
	e.Mu.Unlock()
	defer e.DiscardCatalogStage(stage)
	if err != nil {
		return core.Result{}, err
	}
	if err := acquireViewDefinitionReferences(scope, b); err != nil {
		return core.Result{}, err
	}
	scope.ReleaseReplacementRead()
	prepared, err := e.ValidateCatalogStage(op.Context(), stage)
	if err != nil {
		e.DiscardCatalogStage(stage)
		return core.Result{}, err
	}
	if scope.ViewCreationOrZero().Changes != nil {
		// TEMP definitions publish through the overlay rather than the ordinary
		// publication hook. Admit the same checked procedure sources before
		// either explicit or inferred TEMP state can enter that overlay.
		if err := scope.AcquireRoutineDefinitionProviders(stage); err != nil {
			return core.Result{}, err
		}
		scope.Owner.AccessedTemporary = true
		if err := e.StageCatalogOverlay(scope, stage, scope.ViewCreationOrZero().Changes); err != nil {
			return core.Result{}, err
		}
		return core.Result{}, nil
	}
	_, err = e.PublishCatalogOperation(op, scope, prepared, core.PublishToken{Epoch: base.Epoch()})
	if err == nil {
		scope.CompleteUtility()
	}
	return core.Result{}, err
}

// stageCreateViewLocked is the lock window of ExecuteCreateView.
// Engine.Mu is held on entry and on every return.
func stageCreateViewLocked(
	e *core.Engine,
	scope *core.StatementScope,
	createView *parser.CreateView,
	count int,
	op *session.Operation,
) (analyze.Binding, catalog.Read, *core.CatalogStage, error) {
	if err := scope.ValidateLockedRelation(e); err != nil {
		return analyze.Binding{}, catalog.Read{}, nil, err
	}
	auth, err := e.AuthorizationLocked(op)
	if err != nil {
		return analyze.Binding{}, catalog.Read{}, nil, err
	}
	ns := scope.ViewCreationOrZero().Namespace
	if scope.ViewCreationOrZero().Changes != nil {
		auth.Catalog = e.PrivateCatalogLocked(scope.ViewCreationOrZero().Changes)
		auth.Recapture(auth.Catalog)
		if table, ok := scope.ViewCreationOrZero().Changes.Descriptors[ns.Address].(*catalog.Namespace); ok &&
			!table.TemporaryToast &&
			table.Temporary == op.Session.SessionToken {
			auth.StagedTemporary = table.Address()
		}
	}
	if err == nil {
		err = auth.CheckCreate(ns)
		if core.OperationReplayOrZero(op).Ambient.TableDestination {
			bootstrap, guardErr := auth.Roles.Descriptor(auth.State.Authenticated)
			if guardErr != nil || !bootstrap.Superuser || e.Import.Targets == nil {
				return analyze.Binding{}, catalog.Read{}, nil, fmt.Errorf("stuntgres: invalid trusted restore destination authority")
			}
			if denied, ok := err.(*sqlstate.Error); ok && denied.Code == "42501" {
				err = nil
			}
		}
	}
	if err != nil {
		return analyze.Binding{}, catalog.Read{}, nil, err
	}
	old, err := view.CreateTarget(auth.View, auth, createView, ns, scope.LockedRef)
	if err != nil {
		return analyze.Binding{}, catalog.Read{}, nil, err
	}
	b := scope.ViewCreationOrZero().Binding
	if err := scope.ValidateQuerySources(b.QuerySources); err != nil {
		return analyze.Binding{}, catalog.Read{}, nil, err
	}
	if count != 0 {
		return analyze.Binding{}, catalog.Read{}, nil, fmt.Errorf("stuntgres: got %d arguments, want 0", count)
	}
	options, err := view.CheckCreate(auth.Catalog, createView, b, old)
	if err != nil {
		return analyze.Binding{}, catalog.Read{}, nil, err
	}
	base := auth.Catalog
	stage := e.BeginCatalogStage(base)
	stage.AuthorizeLocked(auth, op.Session)
	err = view.StageCreate(newViewHost(e, op, stage), auth, createView, old, ns, b, options, scope.ViewCreationOrZero().Persistence == "temporary")
	if err == nil && old != nil {
		if next, ok := stage.StageRead().Relation(old.Address()); ok {
			err = stage.SepgsqlPostAlter(next, next.Address(), false)
		} else {
			err = fmt.Errorf("stuntgres: missing produced view replacement")
		}
	}
	return b, base, stage, err
}
