package core

import (
	"maps"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/parser"
)

// Prepare descriptor-owned actions only at an outer successful commit. The
// transaction/savepoint roots remain untouched until the ordinary final install.
func (e *Engine) prepareTemporaryCommit(
	op *session.Operation,
	ref ids.TxRef,
	writes map[ids.ObjectAddress][]storage.RowVersion,
	deletes map[ids.ObjectAddress]*visibility.PrivateDeletes,
	c *session.Journal,
	scope *StatementScope,
) (map[ids.ObjectAddress][]storage.RowVersion, map[ids.ObjectAddress]*visibility.PrivateDeletes, *session.Journal, error) {
	e.Mu.Lock()
	if ref.Epoch() != e.Catalog.State.Epoch() {
		e.Mu.Unlock()
		return nil, nil, nil, ids.ErrCatalogReplaced
	}
	base := e.PrivateCatalogLocked(c)
	if c == nil && op.Session.TemporaryNamespace == (ids.ObjectAddress{}) {
		e.Mu.Unlock()
		return writes, deletes, c, nil
	}
	var cleared, dropped []ids.ObjectAddress
	for a, table := range base.Relations() {
		if table.RelationKind != catalog.TableRelation || table.OnCommit != parser.OnCommitDelete && table.OnCommit != parser.OnCommitDrop {
			continue
		}
		ns := base.MustNamespace(table.Namespace())
		if ns.Temporary != op.Session.SessionToken {
			continue
		}
		if table.OnCommit == parser.OnCommitDrop {
			dropped = append(dropped, a)
			continue
		}
		store := e.PrivateStorageLocked(c, a)
		if store != nil && (len(store.Versions) != 0 || len(writes[a]) != 0 || deletes[a] != nil) {
			cleared = append(cleared, a)
		}
	}
	if len(cleared) == 0 && len(dropped) == 0 {
		e.Mu.Unlock()
		return writes, deletes, c, nil
	}
	next := c.Clone()
	nextWrites, nextDeletes := maps.Clone(writes), maps.Clone(deletes)
	for _, a := range cleared {
		shape, exists := next.Storage[a]
		if !exists {
			store := e.Storage.Relations[a]
			shape = session.StorageChange{
				Shape: storage.RowShape{
					Original:           store,
					Root:               store.Versions,
					ObservedLength:     len(store.Versions),
					ObservedEnds:       store.Ends,
					ObservedVisibility: store.Visibility,
					ObservedAuxiliary:  store.Auxiliary,
					Generation:         store.Generation,
				},
			}
		}
		shape.Shape.Replacement = &storage.Relation{}
		shape.Shape.PreservesVisibility = false
		shape.Truncated = false
		shape.Relation = base.MustRelation(a)
		next.Storage[a] = shape
		e.fenceEmptyIndexStorageLocked(base.State(), next, a)
		delete(nextWrites, a)
		delete(nextDeletes, a)
	}
	e.Mu.Unlock()
	for _, address := range cleared {
		if err := index.TransportEmptyIndexStorage(op.Context(), base, next, nil, address, next.Storage[address].Shape.Replacement); err != nil {
			return nil, nil, nil, err
		}
	}
	if len(dropped) != 0 {
		stage := e.BeginCatalogStage(base)
		stage.Drop.cleanupOrigin = dropCleanupOnCommit
		defer e.DiscardCatalogStage(stage)
		input, output := op.EffectiveSettings().Presentation()
		ctx := op.Context()
		if scope != nil {
			ctx = scope.executionContext()
		}
		evaluation := exec.Context{
			EvalStatement: exec.EvalStatement{Context: ctx, Host: HostOf(scope), Input: input, Output: output, Catalog: base},
			EvalFrame:     exec.EvalFrame{Scope: 1, Frame: 1},
		}
		project := func(old, replacement *catalog.Relation) error {
			owner := op.Session.Transactions
			snapshot, exists := owner.Roots[old.Address()]
			rows, deleted, _, err := stagePrivateColumnShape(&evaluation, stagePrivateColumnShapeInput{
				Stage:          stage,
				Changes:        next,
				Old:            old,
				Next:           replacement,
				Writes:         nextWrites[old.Address()],
				Deletes:        nextDeletes[old.Address()],
				Snapshot:       snapshot,
				SnapshotExists: exists,
				Stable:         owner.Isolation.Stable(),
			})
			if err != nil {
				return err
			}
			if rows != nil || nextWrites != nil {
				if nextWrites == nil {
					nextWrites = make(map[ids.ObjectAddress][]storage.RowVersion)
				}
				nextWrites[old.Address()] = rows
			}
			if deleted != nil || nextDeletes != nil {
				if nextDeletes == nil {
					nextDeletes = make(map[ids.ObjectAddress]*visibility.PrivateDeletes)
				}
				nextDeletes[old.Address()] = deleted
			}
			return nil
		}
		drop := StageDropProvider(op.Context(), stage, nil, next, project)
		dependencies, err := drop.PrepareExpressionDependencies(dropped, parser.DropCascade, ids.ObjectAddress{})
		if err != nil {
			return nil, nil, nil, err
		}
		for _, a := range dropped {
			if err := stage.Remove(e.Catalog.Domain.Ref(base.Epoch(), a)); err != nil {
				return nil, nil, nil, err
			}
		}
		if err := drop.ApplyExpressionDependencies(dependencies); err != nil {
			return nil, nil, nil, err
		}
		if err := drop.ApplyOwnedExpressionDependencies(dependencies); err != nil {
			return nil, nil, nil, err
		}
		e.Mu.Lock()
		err = EvolveStageIndexesLocked(stage, ids.ObjectAddress{}, nil)
		if err == nil {
			for a := range stage.Descriptors() {
				original, observed := next.Originals[a]
				if !observed {
					original = base.Get(a)
				}
				if e.Catalog.State.Get(a) != original {
					err = catalog.Conflict{}
					break
				}
			}
			for a := range stage.Removals() {
				original, observed := next.Originals[a]
				if !observed {
					original = base.Get(a)
				}
				if e.Catalog.State.Get(a) != original {
					err = catalog.Conflict{}
					break
				}
			}
		}
		if err == nil {
			e.stageCatalogChangesLocked(stage, next)
			for a := range stage.Removals() {
				delete(nextWrites, a)
				delete(nextDeletes, a)
			}
		}
		e.Mu.Unlock()
		if err != nil {
			return nil, nil, nil, err
		}
	}
	return nextWrites, nextDeletes, next, nil
}
