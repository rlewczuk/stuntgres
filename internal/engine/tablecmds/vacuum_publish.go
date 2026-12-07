package tablecmds

import (
	"fmt"
	"math"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/sqlstate"
	"time"
)

func captureVacuumLocked(s *core.StatementScope, target vacuumHeapTarget) (table.VacuumCapture, bool, error) {
	e := s.Engine()
	var c table.VacuumCapture
	if err := vacuumDatabasePreflightLocked(s); err != nil {
		return c, false, err
	}
	auth, err := e.AuthorizationLocked(s.Op)
	if err != nil {
		return c, false, err
	}
	d, ok := auth.Catalog.Relation(target.ref.Address)
	if !ok ||
		target.ref.Epoch != auth.Catalog.Epoch() ||
		d.Name() != target.relation.Name() ||
		d.Namespace() != target.relation.Namespace() ||
		!index.SameRelationRowShape(d, target.relation) ||
		e.Storage.Relations[d.Address()] != target.store {
		return c, false, ids.ErrCatalogReplaced
	}
	allowed, err := table.VacuumAllowed(s.Op.Context(), auth.View, auth, d)
	if err != nil {
		return c, false, err
	}
	if !allowed {
		return c, false, nil
	}
	cutoff, err := e.Visibility.VacuumCutoffLocked()
	if err != nil {
		return c, false, err
	}
	c = table.VacuumCapture{
		Rows:       target.store.Versions,
		Ends:       target.store.Ends,
		Retained:   target.store.Retained,
		Discarded:  target.store.Discarded,
		Headers:    target.store.Headers,
		Visibility: target.store.Visibility,
		Generation: target.store.Generation,
		Frontier:   e.Visibility.CommitSeq(),
		Cutoff:     cutoff,
		Retire:     e.Visibility.VacuumRetirementAllowedLocked(s.TxRef),
		Catalog:    e.Catalog.State,
		Relation:   d,
	}
	c.Auxiliary = target.store.Auxiliary
	return c, true, nil
}

// vacuumRelation reports whether this occurrence may proceed to ANALYZE.
func vacuumRelation(s *core.StatementScope, selected table.VacuumTarget, o table.VacuumOptions) (bool, error) {
	e := s.Engine()
	started := time.Now()
	e.Mu.Lock()
	if err := vacuumDatabasePreflightLocked(s); err != nil {
		e.Mu.Unlock()
		return false, err
	}
	auth, err := e.AuthorizationLocked(s.Op)
	if err != nil {
		e.Mu.Unlock()
		return false, err
	}
	if selected.Ref.Domain() != core.DomainOf(e) || selected.Ref.Epoch != auth.Catalog.Epoch() {
		e.Mu.Unlock()
		return false, ids.ErrCatalogReplaced
	}
	d, exists := auth.Catalog.Relation(selected.Ref.Address)
	if !exists {
		e.Mu.Unlock()
		if selected.Name != "" {
			vacuumNotice(s, table.VacuumMissingWarning(selected.Name))
		}
		return false, nil
	}
	// These are work-phase gates, after the actual SUE grant and fresh ACL.
	work, warning, err := table.VacuumWork(s.Op.Context(), auth.View, auth, auth.Session.SessionToken, d, o.ProcessMain)
	if err != nil || !work {
		e.Mu.Unlock()
		if warning != (table.VacuumWarning{}) {
			vacuumNotice(s, warning)
		}
		// Only peer TEMP is a silent rejection; a partition parent or
		// disabled main processing still admits the ANALYZE phase.
		return err == nil && warning == (table.VacuumWarning{}) &&
			!table.VacuumForeignTemp(auth.Catalog, auth.Session.SessionToken, d), err
	}
	store := e.Storage.Relations[d.Address()]
	if store == nil {
		e.Mu.Unlock()
		return false, ids.ErrCatalogReplaced
	}
	cutoff, err := e.Visibility.VacuumCutoffLocked()
	if err != nil {
		e.Mu.Unlock()
		return false, err
	}
	// Bind current storage/shape only now. Detached work still uses the same
	// strict epoch, store, shape, root, index, rights and final-publication fences.
	target := vacuumHeapTarget{selected.Ref, d, store}
	first := table.VacuumCapture{
		Rows:       store.Versions,
		Ends:       store.Ends,
		Retained:   store.Retained,
		Discarded:  store.Discarded,
		Headers:    store.Headers,
		Visibility: store.Visibility,
		KeepDead:   o.SkipIndexCleanup,
		Generation: store.Generation,
		Frontier:   e.Visibility.CommitSeq(),
		Cutoff:     cutoff,
		Retire:     e.Visibility.VacuumRetirementAllowedLocked(s.TxRef),
		Catalog:    e.Catalog.State,
		Relation:   d,
	}
	first.Auxiliary = store.Auxiliary
	if err := first.CaptureIndexesLocked(&e.Catalog.Owner, e.Storage.IndexRoots, true, s); err != nil {
		e.Mu.Unlock()
		return false, err
	}
	if s.Op.Session.SessionToken.ID() > math.MaxInt32 {
		e.Mu.Unlock()
		return false, fmt.Errorf("stuntgres: vacuum session identity exceeds integer range")
	}
	if e.Progress.VacuumByTx == nil {
		e.Progress.VacuumByTx = make(map[ids.TxRef]core.VacuumProgress)
	}
	e.Progress.VacuumByTx[s.TxRef] = core.VacuumProgress{
		Fact: pgcatalog.VacuumProgressFact{
			PID:          int64(s.Op.Session.SessionToken.ID()),
			Database:     table.VacuumDatabaseOID(auth.Catalog),
			DatabaseName: s.Op.Session.DatabaseName,
			Relation:     target.ref.Address.ObjectID,
			Phase:        "initializing",
		},
		Owner: auth.State.Authenticated,
	}
	e.Mu.Unlock()
	ctx := s.ActivateRuntime(s.Op.Context())
	defer endVacuumProgress(e, s.TxRef)
	capture := first
	var cycles int64
	for {
		baseCycles := cycles
		pass, err := table.PrepareVacuumPass(ctx, capture, target.store, func(progress table.VacuumProgress) {
			cycles = baseCycles + progress.IndexCycles
			e.Mu.Lock()
			vacuumProgressLocked(s, progress, len(first.Rows), cycles)
			e.Mu.Unlock()
		})
		if err != nil {
			return false, err
		}
		completed, err := vacuumCompletion(s)
		if err != nil {
			return false, err
		}
		e.Mu.Lock()
		current, allowed, err := captureVacuumLocked(s, target)
		if err != nil || !allowed {
			e.Mu.Unlock()
			if err == nil {
				vacuumNotice(s, table.VacuumPermissionWarning(target.relation.Name()))
			}
			return false, err
		}
		if err := current.CaptureIndexesLocked(&e.Catalog.Owner, e.Storage.IndexRoots, false, nil); err != nil {
			e.Mu.Unlock()
			return false, err
		}
		current.KeepDead = o.SkipIndexCleanup
		if !capture.SameLocked(current, &e.Storage, pass.Catalog != nil) {
			if err := current.CaptureIndexesLocked(&e.Catalog.Owner, e.Storage.IndexRoots, true, s); err != nil {
				e.Mu.Unlock()
				return false, err
			}
			capture = current
			e.Mu.Unlock()
			continue
		}
		// All detached work and every failure boundary precede the first install.
		if err := s.Op.Context().Err(); err != nil {
			e.Mu.Unlock()
			return false, err
		}
		if err := s.ValidateAccessMethodFactoriesLocked(); err != nil {
			e.Mu.Unlock()
			return false, err
		}
		if previous := e.Storage.RelationMetadata[target.relation.Address()]; previous != nil && previous.Imported != nil {
			next := *previous
			next.Imported = storage.WithoutImportedRelationStatistics(next.Imported, storage.RelationStatisticsAll)
			e.Storage.RelationMetadata[target.relation.Address()] = &next
		}
		target.store.Versions, target.store.Ends, target.store.Retained, target.store.Generation = pass.Candidate.Versions, pass.Candidate.Ends, pass.Candidate.Retained, pass.Generation
		target.store.Discarded, target.store.Headers = pass.Candidate.Discarded, pass.Candidate.Headers
		for address, root := range pass.Roots {
			e.Storage.InstallIndexRootLocked(address, root)
		}
		if pass.Catalog != nil {
			e.Catalog.PublishLocked(pass.Catalog)
		}
		target.store.Maintenance.RecordVacuum(pass.Candidate, completed)
		// Even an already-frozen/no-header-change successful pass rebuilds VM.
		// This non-journaled publication is after every fallible/final fence.
		target.store.Visibility = nil
		target.store.Auxiliary = pass.Auxiliary
		s.RecordStatsMaintenance(target.ref, false, started, completed, target.store.Maintenance.Live, target.store.Maintenance.Dead, false)
		e.Mu.Unlock()
		if o.Verbose {
			message := table.VacuumReport(catalog.NewRead(&e.Catalog.Owner, capture.Catalog), capture.Relation, pass.Candidate)
			s.Op.EmitNotice(session.LevelInfo, sqlstate.Error{Severity: "INFO", SeverityUnlocalized: "INFO", Code: "00000", Message: message})
		}
		return true, nil
	}
}

// Completion timestamp and cancellation are prepared outside publication locks.
func vacuumCompletion(s *core.StatementScope) (time.Time, error) {
	completed := time.Now().UTC().Truncate(time.Microsecond)
	return completed, s.Op.Context().Err()
}
