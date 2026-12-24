package indexcmds

import (
	"fmt"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/parser"
)

type concurrentPhase struct {
	stage *core.CatalogStage
	auth  core.AuthorizationView
	next  *catalog.Relation
}

func executeConcurrentIndex(scope *core.StatementScope, syntax *parser.CreateIndex, initial *catalog.Relation) (core.Result, error) {
	scope.IndexProgressPhase("waiting for writers before build")
	if err := waitIndexWriters(scope, initial.Address()); err != nil {
		return core.Result{}, err
	}
	if _, err := publishConcurrentIndexRoot(scope, syntax, initial.Address(), true); err != nil {
		return core.Result{}, err
	}
	scope.IndexProgressPhase("waiting for writers before validation")
	if err := waitIndexWriters(scope, initial.Address()); err != nil {
		return core.Result{}, err
	}
	xmin, err := publishConcurrentIndexRoot(scope, syntax, initial.Address(), false)
	if err != nil {
		return core.Result{}, err
	}
	scope.IndexProgressPhase("waiting for old snapshots")
	if err := waitOlderIndexSnapshots(scope, xmin, initial.Address()); err != nil {
		return core.Result{}, err
	}
	if err := publishConcurrentIndexValid(scope, syntax, initial.Address()); err != nil {
		return core.Result{}, err
	}
	scope.CompleteUtility()
	if scope.LockedDescriptor.(*catalog.Relation).Persistence == "temporary" {
		// PostgreSQL builds the index of a temporary table without phases.
		scope.CommitAfterExecute()
	}
	return core.Result{}, nil
}

func concurrentIndexAuthorityLocked(
	scope *core.StatementScope,
	syntax *parser.CreateIndex,
	address ids.ObjectAddress,
) (*catalog.Relation, *catalog.Relation, core.AuthorizationView, error) {
	e := scope.Engine()
	if err := scope.RefreshRelationGrantsLocked(); err != nil {
		return nil, nil, core.AuthorizationView{}, err
	}
	auth, err := e.StatementAuthorizationLocked(scope.Op, syntax)
	if err != nil {
		return nil, nil, auth, err
	}
	if err = scope.CaptureIdentityLocked(auth); err != nil {
		return nil, nil, auth, err
	}
	index, ok := e.Catalog.State.Relation(address)
	if !ok || index.SQLIndex == nil || index.SQLIndex.Parent != scope.LockedRef.Address {
		return nil, nil, auth, ids.ErrCatalogReplaced
	}
	parent, ok := e.Catalog.State.Relation(index.SQLIndex.Parent)
	if !ok {
		return nil, nil, auth, ids.ErrCatalogReplaced
	}
	if err = auth.CheckCreate(e.Catalog.Domain.Ref(e.Catalog.State.Epoch(), parent.Namespace())); err != nil {
		return nil, nil, auth, err
	}
	return index, parent, auth, nil
}

func prepareConcurrentBuildLocked(
	scope *core.StatementScope,
	auth core.AuthorizationView,
	parent, idx *catalog.Relation,
	address ids.ObjectAddress,
	first bool,
) (concurrentIndexBuildAttempt, uint64, error) {
	e := scope.Engine()
	if err := e.VisibilityWriteLocked(scope.TxRef); err != nil {
		return concurrentIndexBuildAttempt{}, 0, err
	}
	// Every retry captures snapshot ownership with the actual immutable row root.
	e.Visibility.WithdrawSnapshotLocked(scope.TxRef)
	safe, err := index.SimpleConcurrentIndex(parent, idx.SQLIndex)
	if err != nil {
		return concurrentIndexBuildAttempt{}, 0, err
	}
	xmin, err := e.VisibilitySnapshotLocked(scope.TxRef, safe)
	if err != nil {
		return concurrentIndexBuildAttempt{}, 0, err
	}
	store := e.Storage.Relations[parent.Address()]
	if store == nil {
		return concurrentIndexBuildAttempt{}, 0, ids.ErrCatalogReplaced
	}
	snapshot := *store
	snapshot.IndexSource = store.IndexIdentity()
	next, definition := *idx, *idx.SQLIndex
	definition.Ready = true
	next.SQLIndex = &definition
	next.ObjectRevision, err = e.Catalog.RevisionLocked()
	if err != nil {
		return concurrentIndexBuildAttempt{}, 0, err
	}
	stage := e.BeginAuthorizedCatalogStage(auth, scope.Op.Session)
	stage.Indexes().Parents = map[ids.ObjectAddress]*catalog.Relation{parent.Address(): parent}
	stage.Indexes().Progress = scope.BeginCreateIndexProgressLocked(parent.Address(), address)
	namespace := auth.Catalog.Get(parent.Namespace()).Name()
	return concurrentIndexBuildAttempt{
		scope:     scope,
		stage:     stage,
		auth:      &auth,
		parent:    parent,
		next:      &next,
		address:   address,
		store:     store,
		snapshot:  &snapshot,
		namespace: namespace,
		first:     first,
	}, xmin, nil
}

func captureConcurrentIndexBuildLocked(
	scope *core.StatementScope,
	syntax *parser.CreateIndex,
	address ids.ObjectAddress,
	first bool,
) (concurrentIndexBuildAttempt, uint64, error) {
	idx, parent, auth, err := concurrentIndexAuthorityLocked(scope, syntax, address)
	if err != nil {
		return concurrentIndexBuildAttempt{}, 0, err
	}
	if idx.SQLIndex.Valid || !idx.SQLIndex.Live || idx.SQLIndex.Ready == first {
		return concurrentIndexBuildAttempt{}, 0, fmt.Errorf("stuntgres: invalid concurrent index phase")
	}
	return prepareConcurrentBuildLocked(scope, auth, parent, idx, address, first)
}

func publishConcurrentIndexRoot(scope *core.StatementScope, syntax *parser.CreateIndex, address ids.ObjectAddress, first bool) (uint64, error) {
	e := scope.Engine()
	for {
		e.Mu.Lock()
		attempt, xmin, err := captureConcurrentIndexBuildLocked(scope, syntax, address, first)
		e.Mu.Unlock()
		if err != nil {
			return 0, err
		}
		retry, err := runConcurrentIndexBuildAttempt(attempt)
		if retry {
			if err := scope.Op.Context().Err(); err != nil {
				return 0, err
			}
			continue
		}
		if err != nil {
			return 0, err
		}
		if first {
			e.Mu.Lock()
			e.Visibility.ResetPhaseLocked(scope.TxRef)
			e.Mu.Unlock()
		}
		return xmin, nil
	}
}

type concurrentIndexBuildAttempt struct {
	scope     *core.StatementScope
	stage     *core.CatalogStage
	auth      *core.AuthorizationView
	parent    *catalog.Relation
	next      *catalog.Relation
	address   ids.ObjectAddress
	store     *storage.Relation
	snapshot  *storage.Relation
	namespace string
	first     bool
}

func runConcurrentIndexBuildAttempt(attempt concurrentIndexBuildAttempt) (bool, error) {
	e := attempt.scope.Engine()
	defer e.DiscardCatalogStage(attempt.stage)

	var root *storage.IndexRoot
	if err := attempt.scope.WithMaintenanceOwnerOver(attempt.auth.Catalog, attempt.parent, func(evaluation *exec.Context, owner *core.AuthorizationView) (err error) {
		root, err = buildConcurrentIndexRoot(attempt, evaluation, owner)
		return err
	}); err != nil {
		return false, err
	}
	attempt.stage.Indexes().Candidates = map[ids.ObjectAddress]index.RootCandidate{
		attempt.address: {
			Root:       root,
			Index:      attempt.next,
			Storage:    attempt.store,
			Generation: attempt.snapshot.Generation,
			Ends:       attempt.snapshot.Ends,
			Length:     len(attempt.snapshot.Versions),
		},
	}
	err := attempt.stage.Replace(attempt.next)
	if err == nil {
		var validated *core.ValidatedCatalogPublish
		validated, err = e.ValidateCatalogStage(attempt.scope.Op.Context(), attempt.stage)
		if err == nil {
			err = e.PublishConcurrentIndexPhase(attempt.scope, validated, core.PublishToken{Epoch: attempt.auth.Catalog.Epoch()})
		}
	}
	if _, conflict := err.(catalog.Conflict); conflict {
		return true, err
	}
	return false, err
}

// buildConcurrentIndexRoot runs in the owner environment of the table.
func buildConcurrentIndexRoot(attempt concurrentIndexBuildAttempt, evaluation *exec.Context, owner *core.AuthorizationView) (*storage.IndexRoot, error) {
	method, err := exec.InitializeIndexMethod(evaluation, attempt.next.SQLIndex.MethodIdentity())
	if err != nil {
		return nil, err
	}
	root, err := index.BuildRelationIndexRoot(
		evaluation,
		attempt.parent,
		attempt.next,
		method,
		attempt.snapshot,
		attempt.stage.Indexes().Progress.Capture(attempt.address),
	)
	if err != nil {
		return nil, err
	}
	return root, (index.KeyCheck{
		Parent:   attempt.parent,
		Index:    attempt.next,
		Schema:   attempt.namespace,
		Output:   attempt.scope.Output,
		View:     &owner.View,
		Env:      core.DisclosureEnv(owner),
		Building: attempt.first,
		Input:    evaluation.FunctionInput(),
	}).Root(attempt.scope.Op.Context(), root)
}

func stageConcurrentIndexValidLocked(scope *core.StatementScope, syntax *parser.CreateIndex, address ids.ObjectAddress) (concurrentPhase, error) {
	e := scope.Engine()
	index, parent, auth, err := concurrentIndexAuthorityLocked(scope, syntax, address)
	if err != nil {
		return concurrentPhase{}, err
	}
	if !index.SQLIndex.Ready || !index.SQLIndex.Live || index.SQLIndex.Valid || e.Storage.IndexRoots[address] == nil {
		return concurrentPhase{}, fmt.Errorf("stuntgres: invalid concurrent index validity phase")
	}
	if err = e.VisibilityWriteLocked(scope.TxRef); err != nil {
		return concurrentPhase{}, err
	}
	next, definition := *index, *index.SQLIndex
	definition.Valid = true
	next.SQLIndex = &definition
	next.ObjectRevision, err = e.Catalog.RevisionLocked()
	if err != nil {
		return concurrentPhase{}, err
	}
	stage := e.BeginAuthorizedCatalogStage(auth, scope.Op.Session)
	stage.Indexes().Parents = map[ids.ObjectAddress]*catalog.Relation{parent.Address(): parent}
	stage.Indexes().ParentStorageIdentityOnly = true
	return concurrentPhase{stage: stage, auth: auth, next: &next}, nil
}

func publishConcurrentIndexValid(scope *core.StatementScope, syntax *parser.CreateIndex, address ids.ObjectAddress) error {
	e := scope.Engine()
	for {
		e.Mu.Lock()
		phase, err := stageConcurrentIndexValidLocked(scope, syntax, address)
		e.Mu.Unlock()
		if err != nil {
			return err
		}
		err = phase.stage.Replace(phase.next)
		if err == nil {
			err = e.ValidateAndPublishCatalogStage(scope, phase.stage, phase.auth.Catalog.Epoch())
		}
		e.DiscardCatalogStage(phase.stage)
		if _, conflict := err.(catalog.Conflict); conflict {
			if err := scope.Op.Context().Err(); err != nil {
				return err
			}
			continue
		}
		if err == nil {
			e.Mu.Lock()
			e.Visibility.ResetPhaseLocked(scope.TxRef)
			e.Mu.Unlock()
		}
		return err
	}
}
