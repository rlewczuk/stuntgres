package core

import (
	"fmt"
	"maps"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/util"
)

// Projection owns complete private roots, including earlier commands and the
// current statement's callback suffix. Retained predecessors stay immutable.
func (scope *StatementScope) projectPrivateRoots() {
	if scope.ProjectedRoots {
		return
	}
	rows := maps.Clone(scope.OwnWrites)
	for address, staged := range scope.Stage.Rows {
		if rows == nil {
			rows = make(map[ids.ObjectAddress][]storage.RowVersion)
		}
		rows[address] = visibility.MergePrivateRows(rows[address], staged, true)
	}
	deletes := visibility.MergeDeletions(scope.OwnDeletes, scope.Stage.Deletes)
	if len(scope.Stage.Deletes) == 0 {
		deletes = maps.Clone(deletes)
	}
	scope.Stage.Rows, scope.Stage.Deletes = rows, deletes
	scope.ProjectedRoots, scope.Stage.Replacing = true, true
}

func (scope *StatementScope) ColumnProjectionRoots(address ids.ObjectAddress) ([]storage.RowVersion, *visibility.PrivateDeletes) {
	scope.projectPrivateRoots()
	return scope.Stage.Rows[address], scope.Stage.Deletes[address]
}

func (scope *StatementScope) StageProjectedColumnRoots(address ids.ObjectAddress, writes []storage.RowVersion, deletes *visibility.PrivateDeletes) {
	scope.projectPrivateRoots()
	if len(writes) == 0 {
		delete(scope.Stage.Rows, address)
	} else {
		if scope.Stage.Rows == nil {
			scope.Stage.Rows = make(map[ids.ObjectAddress][]storage.RowVersion)
		}
		scope.Stage.Rows[address] = writes
	}
	if deletes.Len() == 0 {
		delete(scope.Stage.Deletes, address)
	} else {
		if scope.Stage.Deletes == nil {
			scope.Stage.Deletes = make(map[ids.ObjectAddress]*visibility.PrivateDeletes)
		}
		scope.Stage.Deletes[address] = deletes
	}
}

func (scope *StatementScope) stagePrivateColumnShape(stage *CatalogStage, changes *session.Journal, old, next *catalog.Relation) error {
	return scope.StageColumnShape(stage, changes, old, next, false)
}

func (scope *StatementScope) StageColumnShape(stage *CatalogStage, changes *session.Journal, old, next *catalog.Relation, metadataPrepared bool) error {
	writes, deletes := scope.ColumnProjectionRoots(old.Address())
	stage.Owner.Mu.Lock()
	snapshot, snapshotExists := scope.Owner.Roots[old.Address()]
	stage.Owner.Mu.Unlock()
	evaluation := exec.Context{
		EvalStatement: exec.EvalStatement{Context: scope.executionContext(), Host: HostOf(scope), Input: scope.Input, Output: scope.Output},
		EvalFrame:     exec.EvalFrame{Scope: 1, Frame: 1},
	}
	writes, deletes, projected, err := stagePrivateColumnShapeMetadata(&evaluation, stagePrivateColumnShapeMetadataInput{
		Stage:            stage,
		Changes:          changes,
		Old:              old,
		Next:             next,
		Writes:           writes,
		Deletes:          deletes,
		Snapshot:         snapshot,
		SnapshotExists:   snapshotExists,
		Stable:           scope.Owner.Isolation.Stable(),
		MetadataPrepared: metadataPrepared,
	})
	if err == nil && projected {
		scope.StageProjectedColumnRoots(old.Address(), writes, deletes)
	}
	return err
}

// stagePrivateColumnShapeInput carries the arguments of stagePrivateColumnShape.
type stagePrivateColumnShapeInput struct {
	Stage          *CatalogStage
	Changes        *session.Journal
	Old            *catalog.Relation
	Next           *catalog.Relation
	Writes         []storage.RowVersion
	Deletes        *visibility.PrivateDeletes
	Snapshot       visibility.Root
	SnapshotExists bool
	Stable         bool
}

func stagePrivateColumnShape(evaluation *exec.Context, in stagePrivateColumnShapeInput) ([]storage.RowVersion, *visibility.PrivateDeletes, bool, error) {
	return stagePrivateColumnShapeMetadata(evaluation, stagePrivateColumnShapeMetadataInput{
		Stage:            in.Stage,
		Changes:          in.Changes,
		Old:              in.Old,
		Next:             in.Next,
		Writes:           in.Writes,
		Deletes:          in.Deletes,
		Snapshot:         in.Snapshot,
		SnapshotExists:   in.SnapshotExists,
		Stable:           in.Stable,
		MetadataPrepared: false,
	})
}

// stagePrivateColumnShapeMetadataInput carries the arguments of stagePrivateColumnShapeMetadata.
type stagePrivateColumnShapeMetadataInput struct {
	Stage            *CatalogStage
	Changes          *session.Journal
	Old              *catalog.Relation
	Next             *catalog.Relation
	Writes           []storage.RowVersion
	Deletes          *visibility.PrivateDeletes
	Snapshot         visibility.Root
	SnapshotExists   bool
	Stable           bool
	MetadataPrepared bool
}

// The prepared path consumes the same physical projector after the immutable
// descriptor/index/lineage effects have been applied to this sole stage.
func stagePrivateColumnShapeMetadata(
	evaluation *exec.Context,
	in stagePrivateColumnShapeMetadataInput,
) ([]storage.RowVersion, *visibility.PrivateDeletes, bool, error) {
	writes := in.Writes
	deletes := in.Deletes
	ctx := evaluation.Context
	e := in.Stage.Owner
	e.Mu.Lock()
	store, shape, err := captureColumnShapeStorageLocked(in, e)
	e.Mu.Unlock()
	if err != nil {
		return nil, nil, false, err
	}
	sourceWrites := writes
	shape, writes, deletes, err = session.ProjectColumnShapeRoots(ctx, session.ProjectColumnShapeRootsInput{
		Stable:         in.Stable,
		Old:            shape.Relation,
		Next:           in.Next,
		Store:          store,
		Shape:          shape,
		Snapshot:       in.Snapshot,
		SnapshotExists: in.SnapshotExists,
		Writes:         writes,
		Deletes:        deletes,
	})
	if err != nil {
		return nil, nil, false, err
	}
	if !in.MetadataPrepared {
		if err = in.Stage.Replace(in.Next); err != nil {
			return nil, nil, false, err
		}
	}
	e.Mu.Lock()
	if !in.MetadataPrepared {
		err = EvolveStageIndexesLocked(in.Stage, in.Old.Address(), nil)
	}
	if err == nil {
		for address, descriptor := range in.Stage.Descriptors() {
			index, ok := descriptor.(*catalog.Relation)
			if ok && index.SQLIndex != nil && index.SQLIndex.Parent == in.Old.Address() {
				e.CatalogChangeLocked(in.Changes, address, index)
			}
		}
	}
	evaluation.Catalog = e.StageRead(in.Stage)
	e.Mu.Unlock()
	if err != nil {
		return nil, nil, false, err
	}
	if scope := ScopeOf(evaluation.Host); scope != nil {
		ctx = scope.ActivateRuntime(ctx)
		evaluation.Context = ctx
	} else {
		evaluation.Context = util.ActivateExecutionPause(ctx)
	}
	in.Changes.Storage[in.Old.Address()] = shape
	var transported bool
	writes, transported, err = TransportIndexLayouts(evaluation, in.Stage, in.Changes, in.Next, store, shape.Shape.Replacement, sourceWrites, writes)
	if err != nil {
		return nil, nil, false, err
	}
	if err = index.PrepareAlterIndexRoots(evaluation, in.Changes, in.Stage.Base, in.Next, shape.Shape.Replacement, nil, false); err != nil {
		return nil, nil, false, err
	}
	return writes, deletes, shape.Shape.Replacement != store || transported, nil
}

// captureColumnShapeStorageLocked is the lock window of stagePrivateColumnShapeMetadata.
// Engine.Mu is held on entry and on every return.
func captureColumnShapeStorageLocked(in stagePrivateColumnShapeMetadataInput, e *Engine) (*storage.Relation, session.StorageChange, error) {
	original := e.Storage.Relations[in.Old.Address()]
	store := e.PrivateStorageLocked(in.Changes, in.Old.Address())
	shape, exists := in.Changes.Storage[in.Old.Address()]
	if store == nil || original == nil && !exists {
		return nil, session.StorageChange{}, fmt.Errorf("stuntgres: relation storage is missing")
	}
	if !exists {
		storageOwner, ok := in.Stage.Base.Relation(in.Old.Address())
		if !ok {
			return nil, session.StorageChange{}, fmt.Errorf("stuntgres: relation storage descriptor is missing")
		}
		shape = session.StorageChange{
			Shape: storage.RowShape{
				Original:           original,
				Root:               original.Versions,
				ObservedLength:     len(original.Versions),
				ObservedEnds:       original.Ends,
				ObservedVisibility: original.Visibility,
				ObservedAuxiliary:  original.Auxiliary,
				Generation:         original.Generation,
				Replacement:        store,
			},
			Relation: storageOwner,
		}
	}
	return store, shape, nil
}

// Generic utility stages already project their baseline storage. Reuse the
// canonical column projection for earlier own writes, deletions and stable
// snapshots without projecting that physical baseline a second time.
func (scope *StatementScope) projectCatalogOverlayShapes(stage *CatalogStage, changes *session.Journal) error {
	for address, rowShape := range stage.RowShapes {
		old, oldOK := stage.Base.Relation(address)
		if source := stage.Alter.RowSources[address]; source != nil {
			old, oldOK = source, true
		}
		next, nextOK := stage.Get(address).(*catalog.Relation)
		if !oldOK || !nextOK || slices.Equal(old.Attributes, next.Attributes) {
			continue
		}
		shape := changes.Storage[address]
		if !rowShape.Rewritten {
			shape.MergeFills(rowShape.Fills, next)
		}
		if !rowShape.OwnProjected {
			projection, err := session.NewColumnProjection(old, next, shape.Shape.Fills)
			if err != nil {
				return err
			}
			writes, deletes := scope.ColumnProjectionRoots(address)
			projected, err := projection.Versions(scope.Op.Context(), writes)
			if err != nil {
				return err
			}
			scope.StageProjectedColumnRoots(address, projected, session.ProjectDeletions(deletes, rowShape.Replacement))
		}
		stage.Owner.Mu.Lock()
		snapshot, snapshotExists := scope.Owner.Roots[address]
		stage.Owner.Mu.Unlock()
		if scope.Owner.Isolation.Stable() && snapshotExists && !shape.Shape.Rewritten {
			projected, err := session.ProjectVersions(scope.Op.Context(), snapshot.Versions, snapshot.Relation, next, shape.Shape.Fills)
			if err != nil {
				return err
			}
			shape.Snapshot, shape.HasSnapshot = projected, true
		}
		changes.Storage[address] = shape
	}
	return nil
}
