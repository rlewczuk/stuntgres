package tablecmds

import (
	"fmt"
	"maps"
	"math"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/sqlstate"
)

// vacuumFullStart is what the unlocked VACUUM FULL body needs from its first window.
type vacuumFullStart struct {
	target  vacuumHeapTarget
	capture table.VacuumCapture
	entry   *core.ClusterProgress
	run     bool
	analyze bool
	warning table.VacuumWarning
}

// beginVacuumFullLocked resolves the target, runs the work-phase gates and binds
// the first capture and cluster progress row. Engine.Mu is held on entry and on return.
func beginVacuumFullLocked(s *core.StatementScope, selected table.VacuumTarget, o table.VacuumOptions) (vacuumFullStart, error) {
	e := s.Engine()
	var start vacuumFullStart
	auth, d, err := resolveVacuumTargetLocked(s, selected)
	if err != nil {
		return start, err
	}
	if d == nil {
		if selected.Name != "" {
			start.warning = table.VacuumMissingWarning(selected.Name)
		}
		return start, nil
	}
	work, warning, err := table.VacuumWork(s.Op.Context(), auth.View, auth, auth.Session.SessionToken, d, o.ProcessMain)
	analyze := err == nil &&
		warning == (table.VacuumWarning{}) &&
		(table.VacuumHeap(d) || d.Partition != nil) &&
		!table.VacuumForeignTemp(auth.Catalog, auth.Session.SessionToken, d) &&
		(d.RelationKind != catalog.MaterializedViewRelation || d.Populated)
	if err != nil || !work || d.RelationKind == catalog.MaterializedViewRelation && !d.Populated {
		start.warning = warning
		start.analyze = analyze
		return start, err
	}
	store := e.Storage.Relations[d.Address()]
	if store == nil {
		return start, ids.ErrCatalogReplaced
	}
	if s.Op.Session.SessionToken.ID() > math.MaxInt32 {
		return start, fmt.Errorf("stuntgres: vacuum session identity exceeds integer range")
	}
	target := vacuumHeapTarget{selected.Ref, d, store}
	capture, allowed, err := captureVacuumLocked(s, target)
	if err != nil || !allowed {
		return start, err
	}
	if err := capture.CaptureIndexesLocked(&e.Catalog.Owner, e.Storage.IndexRoots, true, s); err != nil {
		return start, err
	}
	entry := s.BeginClusterProgressLocked(d.Address(), "VACUUM FULL")
	start.target = target
	start.capture = capture
	start.entry = entry
	start.run = true
	return start, nil
}

// vacuumFullPredecessor is the predecessor snapshot VACUUM FULL's final window
// revalidates before installation.
type vacuumFullPredecessor struct {
	metadata            *storage.RelationMetadata
	maintenance         storage.Maintenance
	origin              ids.OID
	truncateBoundary    ids.CommitSeq
	materializedLineage *storage.MaterializedLineage
	truncateLineage     *storage.TruncateLineage
}

// vacuumFullCandidate carries the detached rewrite result to the final window.
type vacuumFullCandidate struct {
	store    *storage.Relation
	roots    map[ids.ObjectAddress]*storage.IndexRoot
	metadata *storage.RelationMetadata
	catalog  *catalog.State
}

// publishVacuumFullLocked revalidates and installs the rewritten incarnation,
// or asks the caller to retry after a recapture. Engine.Mu is held on entry and on return.
func publishVacuumFullLocked(s *core.StatementScope, target vacuumHeapTarget, capture *table.VacuumCapture, pred vacuumFullPredecessor, next vacuumFullCandidate, entry *core.ClusterProgress) (vacuumPassOutcome, error) {
	e := s.Engine()
	current, allowed, err := captureVacuumLocked(s, target)
	if err != nil {
		return vacuumPassPublished, err
	}
	if !allowed {
		return vacuumPassDenied, nil
	}
	if err := current.CaptureIndexesLocked(&e.Catalog.Owner, e.Storage.IndexRoots, false, nil); err != nil {
		return vacuumPassPublished, err
	}
	if !capture.SameLocked(current, &e.Storage, true) ||
		e.Storage.RelationMetadata[target.relation.Address()] != pred.metadata ||
		target.store.Maintenance != pred.maintenance ||
		target.store.RetainedOrigin != pred.origin ||
		target.store.TruncateBoundary != pred.truncateBoundary ||
		target.store.MaterializedLineage != pred.materializedLineage ||
		target.store.TruncateLineage != pred.truncateLineage {
		if err := current.CaptureIndexesLocked(&e.Catalog.Owner, e.Storage.IndexRoots, true, s); err != nil {
			return vacuumPassPublished, err
		}
		*capture = current
		return vacuumPassRetry, nil
	}
	var expandedRoots map[ids.ObjectAddress]*storage.IndexRoot
	if current.Attached != current.IndexCount {
		expandedRoots = maps.Clone(e.Storage.IndexRoots)
		if expandedRoots == nil {
			expandedRoots = make(map[ids.ObjectAddress]*storage.IndexRoot, len(next.roots))
		}
		for address, root := range next.roots {
			expandedRoots[address] = root
		}
	}
	if err := s.Op.Context().Err(); err != nil {
		return vacuumPassPublished, err
	}
	if err := s.ValidateAccessMethodFactoriesLocked(); err != nil {
		return vacuumPassPublished, err
	}
	entry.SetPhase("swapping relation files")
	e.Storage.InstallRelationLocked(target.relation.Address(), next.store)
	e.NoteRowRecordsLocked(target.relation.Address(), s.LockTicket.Outcome())
	if expandedRoots != nil {
		e.Storage.ReplaceIndexRootsLocked(expandedRoots)
	} else {
		for address, root := range next.roots {
			e.Storage.InstallIndexRootLocked(address, root)
		}
	}
	if next.metadata != nil {
		e.Storage.RelationMetadata[target.relation.Address()] = next.metadata
	}
	e.Catalog.PublishLocked(next.catalog)
	entry.SetPhase("performing final cleanup")
	return vacuumPassPublished, nil
}

// vacuumFullRelation owns the granted AX contribution. All recipe callbacks and
// heap copying run detached; one callback-free Engine.mu window swaps the entire
// incarnation, catalog locator set, index roots and maintenance facts.
func vacuumFullRelation(s *core.StatementScope, selected table.VacuumTarget, o table.VacuumOptions) (bool, error) {
	e := s.Engine()
	e.Mu.Lock()
	start, err := beginVacuumFullLocked(s, selected, o)
	e.Mu.Unlock()
	if err != nil || !start.run {
		if start.warning != (table.VacuumWarning{}) {
			vacuumNotice(s, start.warning)
		}
		return start.analyze, err
	}
	target, capture, entry := start.target, start.capture, start.entry
	defer e.EndClusterProgress(s.TxRef, entry)
	ctx := s.ActivateRuntime(s.Op.Context())
	for {
		var pred vacuumFullPredecessor
		e.Mu.Lock()
		pred = vacuumFullPredecessor{
			metadata:            e.Storage.RelationMetadata[target.relation.Address()],
			maintenance:         target.store.Maintenance,
			origin:              target.store.RetainedOrigin,
			truncateBoundary:    target.store.TruncateBoundary,
			materializedLineage: target.store.MaterializedLineage,
			truncateLineage:     target.store.TruncateLineage,
		}
		e.Mu.Unlock()
		nextCatalog, err := prepareFullRewriteCatalog(s, capture)
		if err != nil {
			return false, err
		}
		var nextMetadata *storage.RelationMetadata
		if pred.metadata != nil && pred.metadata.Imported != nil {
			next := *pred.metadata
			next.Imported = storage.WithoutImportedRelationStatistics(next.Imported, storage.RelationStatisticsAll)
			nextMetadata = &next
		}
		entry.RewriteProgress("seq scanning heap", 0, 0, 0)
		if err := ctx.Err(); err != nil {
			return false, err
		}
		access := s.WriteHost().CaptureRelationAccess(selected.Ref)
		access.Record(1, 0, 0)
		candidate, err := storage.RewriteHeapVacuum(
			ctx,
			storage.Relation{Versions: capture.Rows, Ends: capture.Ends, Retained: capture.Retained, Discarded: capture.Discarded, Headers: capture.Headers},
			capture.Frontier,
			capture.Cutoff,
			capture.Retire,
			storage.VacuumProgress{
				Fetched: func() { access.Record(0, 1, 0) },
				Completed: func(scanned int, written int64) {
					entry.RewriteProgress("seq scanning heap", int64(scanned), written, 0)
				},
			},
		)
		if err != nil {
			return false, err
		}
		nextStore, err := storage.NewRewriteRelation(candidate, capture.Generation, pred.maintenance)
		if err != nil {
			return false, err
		}
		nextStore.RetainedOrigin = pred.origin
		nextStore.TruncateBoundary = pred.truncateBoundary
		nextStore.MaterializedLineage, nextStore.TruncateLineage = pred.materializedLineage, pred.truncateLineage
		if nextStore.RetainedOrigin == 0 {
			nextStore.RetainedOrigin = capture.Relation.EffectiveStorageLocator(catalog.NewRead(&e.Catalog.Owner, capture.Catalog))
		}
		if nextStore.RetainedOrigin == 0 {
			return false, fmt.Errorf("stuntgres: FULL rewrite has no predecessor storage locator")
		}
		roots := make(map[ids.ObjectAddress]*storage.IndexRoot, capture.Attached)
		var rebuilt int64
		err = s.WithMaintenanceOwner(capture.Relation, func(evaluation *exec.Context) error {
			e.Mu.Lock()
			ownerAuth, err := s.RoutineAuthorizationLocked()
			e.Mu.Unlock()
			if err != nil {
				return err
			}
			// The captured descriptor set is immutable and is revalidated in the
			// final preflight. Current operation authority owns callback execution.
			evaluation.Catalog = catalog.NewRead(&e.Catalog.Owner, capture.Catalog)
			for address, idx := range capture.Catalog.Relations() {
				if idx.SQLIndex == nil || idx.SQLIndex.Parent != target.relation.Address() {
					continue
				}
				entry.RewriteProgress("rebuilding index", int64(len(capture.Rows)), int64(len(candidate.Versions)), rebuilt)
				if idx.SQLIndex.HasRuntimeDomainConversion() {
					evaluation.Input.TypeDiagnosticName, err = core.CaptureTypeDiagnosticName(ownerAuth)
					if err != nil {
						return err
					}
				}
				method, err := exec.InitializeIndexMethod(evaluation, idx.SQLIndex.MethodIdentity())
				if err != nil {
					return err
				}
				root, err := index.BuildRelationIndexRoot(evaluation, capture.Relation, idx, method, nextStore, nil)
				if err != nil {
					return err
				}
				namespace, ok := evaluation.Catalog.Namespace(target.relation.Namespace())
				if !ok {
					return ids.ErrCatalogReplaced
				}
				if err := (index.KeyCheck{
					Parent:   capture.Relation,
					Index:    idx,
					Schema:   namespace.Name(),
					Output:   evaluation.Output,
					View:     &ownerAuth.View,
					Env:      core.DisclosureEnv(&ownerAuth),
					Building: true,
					Input:    evaluation.FunctionInput(),
				}).Root(s.Op.Context(), root); err != nil {
					return err
				}
				roots[address] = root
				rebuilt++
				entry.RewriteProgress("rebuilding index", int64(len(capture.Rows)), int64(len(candidate.Versions)), rebuilt)
			}
			return s.Op.Context().Err()
		})
		if err != nil {
			return false, err
		}
		if err := vacuumFullCompletion(s); err != nil {
			return false, err
		}
		e.Mu.Lock()
		outcome, err := publishVacuumFullLocked(s, target, &capture, pred, vacuumFullCandidate{
			store:    nextStore,
			roots:    roots,
			metadata: nextMetadata,
			catalog:  nextCatalog,
		}, entry)
		e.Mu.Unlock()
		if err != nil {
			return false, err
		}
		switch outcome {
		case vacuumPassRetry:
			continue
		case vacuumPassDenied:
			vacuumNotice(s, table.VacuumPermissionWarning(target.relation.Name()))
			return false, nil
		}
		if o.Verbose {
			message := table.VacuumFullReport(catalog.NewRead(&e.Catalog.Owner, capture.Catalog), capture.Relation, candidate, rebuilt)
			s.Op.EmitNotice(session.LevelInfo, sqlstate.Error{Severity: "INFO", SeverityUnlocalized: "INFO", Code: "00000", Message: message})
		}
		return true, nil
	}
}

// The detached completion boundary checks cancellation before publication locks.
// The final locked preflight checks again immediately before the first install.
func vacuumFullCompletion(s *core.StatementScope) error {
	return s.Op.Context().Err()
}

// rewriteReplacement is one relation of a VACUUM FULL rewrite and the new
// storage locator allocated for it.
type rewriteReplacement struct {
	descriptor *catalog.Relation
	locator    ids.OID
}

// Catalog candidates and descriptor copies are built detached. Only reservation
// of new identities uses Engine.mu; allocator gaps on rejected work are harmless.
func prepareFullRewriteCatalog(s *core.StatementScope, c table.VacuumCapture) (*catalog.State, error) {
	e := s.Engine()
	replacements := make([]rewriteReplacement, 0, c.Attached+1)
	for address, d := range c.Catalog.Relations() {
		if address == c.Relation.Address() || d.SQLIndex != nil && d.SQLIndex.Parent == c.Relation.Address() {
			replacements = append(replacements, rewriteReplacement{descriptor: d})
		}
	}
	e.Mu.Lock()
	err := allocateRewriteLocatorsLocked(s, replacements)
	e.Mu.Unlock()
	if err != nil {
		return nil, err
	}
	next := catalog.CloneState(c.Catalog)
	for _, r := range replacements {
		d := *r.descriptor
		d.StorageLocator = r.locator
		if d.Address() == c.Relation.Address() && c.Attached == 0 {
			d.History.HasIndexes = false
		}
		next.SetDescriptor(d.Address(), &d)
	}
	return next, nil
}

// allocateRewriteLocatorsLocked is the lock window of prepareFullRewriteCatalog.
// Engine.Mu is held on entry and on every return.
func allocateRewriteLocatorsLocked(s *core.StatementScope, replacements []rewriteReplacement) error {
	e := s.Engine()
	if err := vacuumDatabasePreflightLocked(s); err != nil {
		return err
	}
	for i := range replacements {
		var err error
		replacements[i].locator, err = e.Catalog.AllocateOIDLocked()
		if err != nil {
			return err
		}
	}
	return nil
}
