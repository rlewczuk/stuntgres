package viewcmds

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// RefreshMaterializedAndUnlock runs REFRESH MATERIALIZED VIEW, ordinary or
// CONCURRENTLY, WITH DATA or WITH NO DATA.
//
// Engine.mu is held on entry, and is consumed on every return.
func RefreshMaterializedAndUnlock(
	scope *core.StatementScope,
	caller core.AuthorizationView,
	stmt *parser.RefreshMaterializedView,
	count int,
) (core.Result, error) {
	e := scope.Engine()
	if count != 0 {
		e.Mu.Unlock()
		return core.Result{}, fmt.Errorf("stuntgres: REFRESH MATERIALIZED VIEW takes no arguments")
	}
	ref := scope.LockedRef
	if err := view.MaterializedRefreshAccess(caller.View, caller, ref); err != nil {
		e.Mu.Unlock()
		return core.Result{}, err
	}
	d := caller.Catalog.MustRelation(ref.Address)
	if d != scope.LockedDescriptor || caller.StorageLocked(ref.Address) != scope.LockedStorage {
		e.Mu.Unlock()
		return core.Result{}, ids.ErrCatalogReplaced
	}
	concurrent := stmt.Concurrent.Character != 0
	// Concurrent reconciliation may change the replacement row vector, but the
	// command processed the population query's actual output before that diff.
	var processed int64
	var rows [][]sqltype.Value
	var stats view.MaterializedCounts
	var stage *core.CatalogStage
	if stmt.NoData {
		stage = beginRefreshStageLocked(scope, caller, scope.Output)
		defer e.DiscardCatalogStage(stage)
		e.Mu.Unlock()
	} else {
		// Entering the owner's environment takes Engine.mu.
		e.Mu.Unlock()
		var err error
		stage, rows, processed, err = refreshRowsAsOwner(scope, caller, ref, d, concurrent, &stats)
		if stage != nil {
			defer e.DiscardCatalogStage(stage)
		}
		if err != nil {
			return core.Result{}, err
		}
	}
	if err := stageMaterializedRows(e, scope.Op.Context(), stage, d, scope.LockedStorage, rows, !stmt.NoData, scope.TxRef); err != nil {
		return core.Result{}, err
	}
	if concurrent {
		scope.RecordStatsPopulation(ref, stats.Inserts, stats.Deletes, false)
	} else {
		scope.RecordStatsPopulation(ref, int64(len(rows)), 0, true)
	}
	materializedStage(stage).Replacement.Concurrent = concurrent
	// Provider validation may replace the catalog. Exact stage fences, not this
	// admission lease, decide whether this original target can still publish.
	scope.ReleaseReplacementRead()
	err := e.ValidateAndPublishCatalogStage(scope, stage, stage.Base.Epoch())
	if err == nil {
		scope.CompleteStatsPopulation()
		scope.RecordDDLCommand("REFRESH MATERIALIZED VIEW", ref.Address)
		scope.CompleteUtility()
	} else {
		scope.AbortStatsPopulation()
	}
	if err != nil {
		return core.Result{}, err
	}
	return core.Result{UtilityRows: processed}, nil
}

func beginRefreshStageLocked(scope *core.StatementScope, caller core.AuthorizationView, output sqltype.OutputEnvironment) *core.CatalogStage {
	stage := scope.Engine().BeginAuthorizedCatalogStage(caller, scope.Op.Session)
	stage.QuerySources = scope.MaterializedOrZero().Sources
	materializedStage(stage).SourceView = scope.MaterializedOrZero().SourceView
	stage.Indexes().Output = output
	return stage
}

// refreshRowsAsOwner runs the population query, and for CONCURRENTLY the
// comparison with the rows of before, as the view's owner in a restricted
// operation. The stage belongs to the caller of the command, who publishes it
// after the return. It is also returned with an error, once it has begun.
func refreshRowsAsOwner(
	scope *core.StatementScope,
	caller core.AuthorizationView,
	ref ids.ObjectRef,
	d *catalog.Relation,
	concurrent bool,
	stats *view.MaterializedCounts,
) (stage *core.CatalogStage, rows [][]sqltype.Value, processed int64, err error) {
	e := scope.Engine()
	output := scope.Output
	evaluation, leave, err := scope.EnterMaintenanceOwner(d.Owner)
	if err != nil {
		return nil, nil, 0, err
	}
	defer leave()
	e.Mu.Lock()
	// Engine.mu was free since the checks of the command. One window from here
	// covers the target, the stage base and the sources of the query.
	current, err := e.AuthorizationLocked(scope.Op)
	if err == nil && (current.Catalog.Epoch() != caller.Catalog.Epoch() ||
		current.Catalog.Get(ref.Address) != d || current.StorageLocked(ref.Address) != scope.LockedStorage) {
		err = ids.ErrCatalogReplaced
	}
	if err != nil {
		e.Mu.Unlock()
		return nil, nil, 0, err
	}
	var indices []*catalog.Relation
	var previous storage.Relation
	var oldEntries []storage.IndexEntry
	var ownRows []storage.RowVersion
	var ownDeletes *visibility.PrivateDeletes
	frontier := e.Visibility.CommitSeq()
	if concurrent {
		indices = view.MaterializedEligibleIndexes(current.Catalog, d)
		previous = *scope.LockedStorage
		var root *storage.IndexRoot
		if len(indices) != 0 {
			root = index.EffectiveRoot(e.Storage.IndexRoots, scope.PendingCatalog(), indices[0].Address())
		}
		if root == nil {
			e.Mu.Unlock()
			return nil, nil, 0, fmt.Errorf("stuntgres: concurrent materialized index root is missing")
		}
		oldEntries = root.Entries
		ownRows, ownDeletes = scope.ColumnProjectionRoots(d.Address())
	}
	stage = beginRefreshStageLocked(scope, caller, output)
	rows, err = materializedRefreshRowsAndUnlock(scope, ref, d)
	if err != nil {
		return stage, nil, 0, err
	}
	processed = int64(len(rows))
	if !concurrent {
		return stage, rows, processed, nil
	}
	if len(ownRows) != 0 || ownDeletes != nil {
		previous = view.ConcurrentPrevious(previous, ownRows, ownDeletes, frontier)
		oldEntries, err = index.BuildIndexEntries(evaluation, d, indices[0].SQLIndex, &previous, nil)
		if err != nil {
			return stage, nil, 0, err
		}
	}
	_, _, statsPolicy := scope.Op.EffectiveSettings().StatsConfiguration()
	if !statsPolicy.Counts {
		stats = nil
	}
	rows, err = view.MaterializedConcurrentRows(
		scope.Op.Context(), current.Catalog, d, &previous, frontier, oldEntries, indices, rows, scope.Output, stats, evaluation)
	return stage, rows, processed, err
}

// The caller is in the environment of the view's owner. The recaptured input is
// that of the stored query only.
func materializedRefreshRowsAndUnlock(scope *core.StatementScope, ref ids.ObjectRef, d *catalog.Relation) ([][]sqltype.Value, error) {
	e := scope.Engine()
	op := scope.Op
	input := scope.Input
	defer func() { scope.Input = input }()
	auth, err := e.AuthorizationLocked(op)
	if err == nil {
		// Preserve operation settings, but never borrow caller catalog authority
		// for the population owner's restricted reference path.
		candidate := input
		candidate.Regclass, candidate.Regtype, candidate.Regrole = nil, nil, nil
		candidate.Operator, candidate.Regproc, candidate.ACLItem = nil, nil, nil
		candidate.FTS = nil
		candidate.RegTS = nil
		candidate.TypeDiagnosticName = nil
		core.CaptureEnumOperationSafety(op, &candidate)
		err = stored.CaptureRetainedInput(auth.Catalog, stored.ViewOf(d),
			func() error { return core.CaptureElementInput(auth, op, &candidate) },
			func() error {
				if candidate.RegTS != nil {
					return nil
				}
				var err error
				candidate.RegTS, err = core.CaptureRegTSInput(auth)
				return err
			},
			func(typ *sqltype.Descriptor) error { return e.CaptureTypeDiagnosticInput(auth, op, &candidate, typ) })
		if err == nil {
			scope.Input = candidate
		}
	}
	if err != nil {
		e.Mu.Unlock()
		return nil, err
	}
	root, source, err := e.PrepareStoredQueryAndUnlock(scope, ref, stored.ViewOf(d), d.Owner, plan.RowMark{}, nil, nil)
	if err != nil {
		return nil, err
	}
	ctx := scope.ActivateRuntime(op.Context())
	result, _, err := exec.Finalize(ctx, root, source, nil)
	if err != nil {
		return nil, err
	}
	return result.(*exec.FinalRows).TakeTableRows(ctx)
}

func stageMaterializedRows(
	e *core.Engine,
	ctx context.Context,
	s *core.CatalogStage,
	d *catalog.Relation,
	previous *storage.Relation,
	rows [][]sqltype.Value,
	populated bool,
	tx ids.TxRef,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d != nil && len(rows) != 0 {
		for _, row := range rows {
			if err := table.MaterializeDatums(ctx, d, row); err != nil {
				return err
			}
		}
	}
	e.Mu.Lock()
	defer e.Mu.Unlock()
	if s == nil ||
		s.Owner != e ||
		s.Lifecycle != core.CatalogOpen ||
		s.Invalid != nil ||
		s.MaterializedOrZero().Replacement != nil ||
		d == nil ||
		d.RelationKind != catalog.MaterializedViewRelation ||
		d.View == nil ||
		s.Base.Get(d.Address()) != d ||
		e.StageCatalogBaseLocked(s).Get(d.Address()) != d ||
		previous == nil ||
		e.StageStorageLocked(s, d.Address()) != previous ||
		!populated && len(rows) != 0 {
		return fmt.Errorf("stuntgres: invalid materialized replacement stage")
	}
	if s.Base.Epoch() != e.Catalog.State.Epoch() {
		return ids.ErrCatalogReplaced
	}
	if d.Revision() == ids.DefinitionRevision(^uint64(0)) || previous.Generation == ^uint64(0) {
		return fmt.Errorf("stuntgres: materialized replacement generation exhausted")
	}
	if err := view.CheckMaterializedRows(d, rows); err != nil {
		return err
	}
	if len(rows) != 0 {
		if err := e.AssignTransactionXIDLocked(tx); err != nil {
			return err
		}
	}
	versions, err := e.Storage.AllocateRowVersionsLocked(rows, nil)
	if err != nil {
		return err
	}
	for i := range versions {
		versions[i].InsertFullXID = e.Visibility.FullXIDLocked(tx)
	}
	next := *d
	next.ObjectRevision++
	next.Populated = populated
	if err := s.ReplaceDescriptor(&next, false, false); err != nil {
		return err
	}
	materializedStage(s).Replacement = &view.MaterializedReplacement{
		Original:    d,
		Descriptor:  &next,
		Predecessor: previous,
		Storage:     &storage.Relation{Versions: versions, Generation: previous.Generation + 1},
		Generation:  previous.Generation,
		Length:      len(previous.Versions),
		Ends:        previous.Ends,
	}
	materializedStage(s).Replacement.IndexCount = view.MaterializedIndexCount(s.Base, d.Address())
	if s.IndexesOrZero().Sets == nil {
		s.Indexes().Sets = make(map[ids.ObjectAddress]int)
	}
	s.Indexes().Sets[d.Address()] = s.MaterializedOrZero().Replacement.IndexCount
	s.Initial.Tx = tx
	return nil
}

// materializedStage returns the materialized slot, allocating it on first use.
func materializedStage(s *core.CatalogStage) *view.MaterializedStage {
	if s.Slots.Materialized == nil {
		s.Slots.Materialized = new(view.MaterializedStage)
	}
	return s.Slots.Materialized
}
