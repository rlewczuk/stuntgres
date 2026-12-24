package core

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/util"
)

// Ordinary key providers run only on detached storage captures, never under
// publication locks. The committed baseline remains distinct from own rows;
// reconstructing the overlay validates CREATE/REINDEX at this statement, with
// build diagnostics, rather than incorrectly delaying errors until COMMIT.
func (e *Engine) prepareCatalogOverlayIndexes(scope *StatementScope, stage *CatalogStage, c *session.Journal) error {
	e.Mu.Lock()
	view, captures, err := e.captureOverlayIndexSourcesLocked(scope, stage, c)
	e.Mu.Unlock()
	if err != nil {
		return err
	}
	ctx := scope.ActivateRuntime(scope.executionContext())
	for i := range captures {
		capture := &captures[i]
		idx, parent := capture.Index, capture.Parent
		if stage.Alter.deferredRows[parent.Address()] {
			continue
		}
		if capture.PresentationSource != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
			root, err := index.RebindGinPresentationRoot(stage.Base, view, capture.SourceParent, parent, capture.PresentationSource, idx, capture.PresentationRoot)
			if err != nil {
				return err
			}
			writes, deletes := scope.ColumnProjectionRoots(parent.Address())
			updated, changed, err := index.TransportGinPresentationOutputs(ctx, writes, capture.PresentationSource, idx)
			if err != nil {
				return err
			}
			if changed {
				scope.StageProjectedColumnRoots(parent.Address(), updated, deletes)
			}
			if err := capture.RetainGinPresentation(c, root); err != nil {
				return err
			}
			continue
		}
		if err := util.ExecutionCheckpoint(ctx, "index.overlay.build"); err != nil {
			return err
		}
		writes, deletes := scope.ColumnProjectionRoots(parent.Address())
		if stage.Initial.tables[parent.Address()] != nil {
			writes = scope.Stage.Rows[parent.Address()]
		}
		var build *index.AlterIndexBuild
		if err := scope.WithMaintenanceOwnerOver(view, parent, func(evaluation *exec.Context, auth *AuthorizationView) (err error) {
			evaluation.Context, evaluation.Output = ctx, scope.Output
			build, err = buildOverlayIndex(scope, stage, c, evaluation, auth, capture, writes, deletes)
			return err
		}); err != nil {
			return err
		}
		updated, changed, err := index.AttachIndexBuildOutputs(scope.Op.Context(), writes, map[string]*index.AlterIndexBuild{idx.Name(): build})
		if err != nil {
			return err
		}
		if changed {
			if stage.Initial.tables[parent.Address()] != nil {
				// These rows were produced by this CREATE statement, not an
				// earlier transaction prefix owned by the projection helper.
				scope.Stage.Rows[parent.Address()] = updated
			} else {
				scope.StageProjectedColumnRoots(parent.Address(), updated, deletes)
			}
		}
		stage.IndexesOrZero().Progress.Complete(idx.Address())
	}
	e.Mu.Lock()
	defer e.Mu.Unlock()
	if stamp := scope.IndexesOrZero(); stamp.GinSourceCaptured {
		if stamp.GinSourceRevision != scope.Owner.GinRevision {
			return ids.ErrCatalogReplaced
		}
		for _, capture := range captures {
			if capture.GinSource != nil && e.Storage.IndexRoots[capture.Index.Address()] != capture.GinCommittedSource {
				return ids.ErrCatalogReplaced
			}
		}
	}
	return scope.Op.Context().Err()
}

// buildOverlayIndex evaluates one index over the statement's rows in the owner
// environment of its table and retains the committed baseline in c.
func buildOverlayIndex(
	scope *StatementScope,
	stage *CatalogStage,
	c *session.Journal,
	evaluation *exec.Context,
	auth *AuthorizationView,
	capture *index.OverlayCapture,
	writes []storage.RowVersion,
	deletes *visibility.PrivateDeletes,
) (*index.AlterIndexBuild, error) {
	idx, parent, view, ctx := capture.Index, capture.Parent, evaluation.Catalog, evaluation.Context
	if idx.SQLIndex.HasRuntimeDomainConversion() {
		var err error
		evaluation.Input.TypeDiagnosticName, err = CaptureTypeDiagnosticName(*auth)
		if err != nil {
			return nil, err
		}
	}
	visible, err := index.BuildVisibleStore(scope.Op.Context(), &capture.Store, writes, deletes)
	if err != nil {
		return nil, err
	}
	var outputs *index.BuildCapture
	if idx.SQLIndex.HasRuntimeDomainConversion() || len(writes) != 0 || idx.SQLIndex.Method == catalog.BrinMethod {
		outputs = &index.BuildCapture{Index: idx, Outputs: make([]storage.IndexOutput, len(visible.Versions))}
	}
	if observer := stage.IndexesOrZero().Progress.ObserverFor(idx.Address()); observer != nil {
		if outputs == nil {
			outputs = &index.BuildCapture{}
		}
		outputs.Progress = observer
	}
	method, err := exec.InitializeIndexMethod(evaluation, idx.SQLIndex.MethodIdentity())
	if err != nil {
		return nil, err
	}
	full, err := index.BuildRelationIndexRoot(evaluation, parent, idx, method, visible, outputs)
	if err != nil {
		return nil, err
	}
	if capture.GinSource != nil {
		full, err = index.TransportConcurrentGin(ctx, idx, &capture.GinPredecessor, capture.GinSource, full, visible, scope.OwnWrites[parent.Address()], outputs)
		if err != nil {
			return nil, err
		}
	}
	replacement := stage.MaterializedOrZero().Replacement
	if err := (index.KeyCheck{
		Parent: parent,
		Index:  idx,
		Schema: view.Get(parent.Namespace()).Name(),
		Output: evaluation.Output,
		View:   &auth.View,
		Env:    DisclosureEnv(auth),
		// REFRESH CONCURRENTLY maintains the index of a live view.
		Building: replacement == nil || !replacement.Concurrent || replacement.Original.Address() != parent.Address(),
		Input:    evaluation.FunctionInput(),
	}).Root(scope.Op.Context(), full); err != nil {
		return nil, err
	}
	build := &index.AlterIndexBuild{Index: idx, Root: full, Store: visible}
	if outputs != nil {
		build.Outputs = outputs.Outputs
	}
	var positions map[index.RowIdentity]int
	if visible != &capture.Store {
		positions, err = index.BuildPositions(scope.Op.Context(), &capture.Store)
		if err != nil {
			return nil, err
		}
	}
	baseline, err := build.BaselineRoot(evaluation, idx, &capture.Store, positions)
	if err != nil {
		return nil, err
	}
	index.RetainIndexBuild(c, idx, &capture.Store, baseline)
	return build, nil
}

// captureOverlayIndexSourcesLocked is the lock window of prepareCatalogOverlayIndexes.
// Engine.Mu is held on entry and on every return.
func (e *Engine) captureOverlayIndexSourcesLocked(
	scope *StatementScope,
	stage *CatalogStage,
	c *session.Journal,
) (catalog.Read, []index.OverlayCapture, error) {
	if scope.TxRef.Epoch() != e.Catalog.State.Epoch() {
		return catalog.Read{}, nil, ids.ErrCatalogReplaced
	}
	view := e.PrivateCatalogLocked(c)
	captures, err := index.SelectOverlayCapturesLocked(&e.Storage, view, &stage.Candidate, stage.IndexesOrZero(), scope.PendingCatalog(), c)
	for _, capture := range captures {
		if capture.GinSource != nil {
			scope.indexes().GinSourceCaptured = true
			scope.indexes().GinSourceRevision = scope.Owner.GinRevision
			break
		}
	}
	return view, captures, err
}
