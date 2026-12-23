package core

import (
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/parser"
)

// latestRowCall is the operation-independent input of the shared latest-row
// admission loop. expectedStorage and currentEpochRef are DELETE-only.
type latestRowCall struct {
	ref                   ids.ObjectRef
	row                   ids.RowID
	physical              ids.VersionID
	waitVersion           ids.VersionID
	grantMode             lock.Mode
	waitOp                dml.TupleOperation
	waitDiagnosticVersion ids.VersionID
	expectedStorage       *storage.Relation
	currentEpochRef       bool
}

func newLatestRowCall(r dml.RowLookup, expectedStorage *storage.Relation, currentEpochRef bool) latestRowCall {
	return latestRowCall{
		ref:                   r.Ref,
		row:                   r.Row,
		physical:              r.Physical,
		waitVersion:           r.WaitVersion,
		grantMode:             r.GrantMode,
		waitOp:                r.WaitOp,
		waitDiagnosticVersion: r.WaitDiagnosticVersion,
		expectedStorage:       expectedStorage,
		currentEpochRef:       currentEpochRef,
	}
}

// latestRowResult is a resolved latest row plus conflict update's parent and
// schema name, which only LatestConflictUpdateRow converts.
type latestRowResult struct {
	latest dml.LatestRow
	parent *catalog.Relation
	schema string
}

// LatestUpdateRow resolves the original exact UPDATE candidate, then admits
// any differently keyed genuine successor unlocked and repeats the canonical
// read after waiting.
func (h *statementHost) LatestUpdateRow(r dml.UpdateRowRequest) (dml.LatestRow, error) {
	result, err := h.latestRowAdmit(newLatestRowCall(r.RowLookup, nil, false), func(s *StatementScope) (latestRowResult, error) {
		return s.latestUpdateRowLocked(r)
	})
	return result.latest, err
}

// LatestDeleteRow resolves the original exact DELETE candidate, then admits
// any differently keyed genuine successor unlocked and repeats the canonical
// read after waiting.
func (h *statementHost) LatestDeleteRow(r dml.DeleteRowRequest) (dml.LatestRow, error) {
	result, err := h.latestRowAdmit(newLatestRowCall(r.RowLookup, r.Storage, true), func(s *StatementScope) (latestRowResult, error) {
		return s.latestDeleteRowLocked(r)
	})
	return result.latest, err
}

// LatestMergeRow resolves the original exact MERGE target, then admits any
// differently keyed genuine successor unlocked and repeats the canonical read
// after waiting.
func (h *statementHost) LatestMergeRow(r dml.MergeRowRequest) (dml.LatestRow, error) {
	result, err := h.latestRowAdmit(newLatestRowCall(r.RowLookup, nil, false), func(s *StatementScope) (latestRowResult, error) {
		return s.latestMergeRowLocked(r)
	})
	return result.latest, err
}

// LatestConflictUpdateRow resolves the original exact ON CONFLICT target, then
// admits any differently keyed genuine successor unlocked and repeats the
// canonical read after waiting.
func (h *statementHost) LatestConflictUpdateRow(r dml.ConflictUpdateRowRequest) (dml.ConflictLatestRow, error) {
	result, err := h.latestRowAdmit(newLatestRowCall(r.RowLookup, nil, false), func(s *StatementScope) (latestRowResult, error) {
		return s.latestConflictUpdateRowLocked(r)
	})
	if err != nil {
		return dml.ConflictLatestRow{}, err
	}
	return dml.ConflictLatestRow{LatestRow: result.latest, Parent: result.parent, Schema: result.schema}, nil
}

// latestRowAdmit runs one admission/readmission loop around a locked resolver
// and the caller's row lookup metadata.
func (h *statementHost) latestRowAdmit(call latestRowCall, resolve func(*StatementScope) (latestRowResult, error)) (latestRowResult, error) {
	s := h.scope()
	e := s.Engine()
	var additional lock.Resource
	for {
		e.Mu.Lock()
		latest, err := resolve(s)
		if err != nil || !latest.latest.Live {
			e.Mu.Unlock()
			return latest, err
		}
		ref := call.ref
		if call.currentEpochRef {
			// DELETE's captured heap, not the source reference's epoch, owns
			// latest-row authority. After that gate, locks use the current
			// incarnation; tupleResourceLocked still validates domain/TxRef.
			ref.Epoch = e.Catalog.State.Epoch()
		}
		resource, err := s.tupleResourceLocked(ref, latest.latest.Version, call.expectedStorage)
		identity := storage.RowVersion{Row: call.row, Version: call.physical}
		if err == nil && (resource == s.admittedTuple(ref, identity) || resource == additional) {
			s.rememberTuple(ref, latest.latest.Version, resource)
			e.Mu.Unlock()
			return latest, nil
		}
		e.Mu.Unlock()
		if err != nil {
			return latestRowResult{}, err
		}
		mode := call.grantMode
		if mode == 0 {
			mode = lock.ForNoKeyUpdate
		}
		wait := dml.TupleWait{Operation: call.waitOp}
		if wait.Operation != 0 {
			version := call.waitVersion
			if version == 0 {
				version = call.physical
			}
			if latest.latest.Version.Version == version {
				wait.DiagnosticVersion = call.waitDiagnosticVersion
			} else {
				wait.Operation = dml.TupleRecheckUpdated
			}
		}
		if err := s.acquireUpdateRowMode(ref, latest.latest.Version, call.expectedStorage, mode, wait); err != nil {
			return latestRowResult{}, err
		}
		additional = s.admittedTuple(ref, latest.latest.Version)
	}
}

func (s *StatementScope) latestUpdateRowLocked(r dml.UpdateRowRequest) (latestRowResult, error) {
	if err := s.ValidateLockedRelation(); err != nil {
		return latestRowResult{}, err
	}
	if !s.latestEpochsCurrentLocked(r.Ref) {
		return latestRowResult{}, ids.ErrCatalogReplaced
	}
	latest, err := dml.LatestUpdateRow(s.latestRowSourceLocked(r.Ref.Address), r)
	if err != nil {
		return latestRowResult{}, err
	}
	return latestRowResult{latest: latest}, nil
}

func (s *StatementScope) latestDeleteRowLocked(r dml.DeleteRowRequest) (latestRowResult, error) {
	e := s.Engine()
	if err := s.ValidateLockedRelation(); err != nil {
		return latestRowResult{}, err
	}
	if r.Storage != nil && r.Storage != e.PrivateStorageLocked(s.PendingCatalog(), r.Ref.Address) {
		return latestRowResult{}, ids.ErrCatalogReplaced
	}
	latest, err := dml.LatestDeleteRow(s.latestRowSourceLocked(r.Ref.Address), r)
	if err != nil {
		return latestRowResult{}, err
	}
	return latestRowResult{latest: latest}, nil
}

func (s *StatementScope) latestMergeRowLocked(r dml.MergeRowRequest) (latestRowResult, error) {
	if err := s.ValidateLockedRelation(); err != nil {
		return latestRowResult{}, err
	}
	if !s.latestEpochsCurrentLocked(r.Ref) {
		return latestRowResult{}, ids.ErrCatalogReplaced
	}
	latest, err := dml.LatestMergeRow(s.latestRowSourceLocked(r.Ref.Address), r)
	if err != nil {
		return latestRowResult{}, err
	}
	return latestRowResult{latest: latest}, nil
}

// latestRowSourceLocked captures the latest-row inputs of address for the
// dml readers. Caller holds Engine.mu.
func (s *StatementScope) latestRowSourceLocked(address ids.ObjectAddress) dml.LatestRowSource {
	e := s.Engine()
	return dml.LatestRowSource{
		Command:       s.triggers.effectCommand,
		Store:         e.PrivateStorageLocked(s.PendingCatalog(), address),
		OwnWrites:     s.OwnWrites[address],
		OwnDeletes:    s.OwnDeletes[address],
		StagedWrites:  s.Stage.Rows[address],
		StagedDeletes: s.Stage.Deletes[address],
		CommitSeq:     e.Visibility.CommitSeq(),
		Stable:        s.Owner.Isolation.Stable(),
		Frontier:      s.Owner.Frontier,
	}
}

// latestEpochsCurrentLocked reports whether both the request's and the
// transaction's catalog epochs are current, as UPDATE and MERGE need.
func (s *StatementScope) latestEpochsCurrentLocked(ref ids.ObjectRef) bool {
	e := s.Engine()
	return ref.Epoch == e.Catalog.State.Epoch() && s.TxRef.Epoch() == e.Catalog.State.Epoch()
}

// Committed and private hits retain exact physical identity; current-command
// replacements precede prior writes through the common successor reader.
func (s *StatementScope) latestConflictUpdateRowLocked(r dml.ConflictUpdateRowRequest) (latestRowResult, error) {
	e := s.Engine()
	if err := s.ValidateLockedRelation(); err != nil {
		return latestRowResult{}, err
	}
	ref := r.Ref
	if ref.Epoch != e.Catalog.State.Epoch() {
		return latestRowResult{}, ids.ErrCatalogReplaced
	}
	privateCatalog := e.PrivateCatalogLocked(s.PendingCatalog())
	parent, ok := privateCatalog.Relation(ref.Address)
	store := e.PrivateStorageLocked(s.PendingCatalog(), ref.Address)
	if !ok || store == nil || !index.SameRelationRowShape(r.Parent, parent) {
		return latestRowResult{}, ids.ErrCatalogReplaced
	}
	auth, err := s.writeAuthorizationLocked(e)
	if err != nil {
		return latestRowResult{}, err
	}
	auth.Catalog = privateCatalog
	auth.Recapture(auth.Catalog)
	binding, err := s.InsertConflict.TargetBinding(privateCatalog)
	if err != nil {
		return latestRowResult{}, err
	}
	if err := analyze.CheckBinding(auth, binding, &parser.Insert{}); err != nil {
		return latestRowResult{}, err
	}
	namespace, ok := privateCatalog.Namespace(parent.Namespace())
	if !ok {
		return latestRowResult{}, ids.ErrCatalogReplaced
	}
	latest, err := dml.LatestUpdateRow(
		dml.LatestRowSource{
			Store:         store,
			OwnWrites:     s.OwnWrites[ref.Address],
			StagedWrites:  s.Stage.Rows[ref.Address],
			OwnDeletes:    s.OwnDeletes[ref.Address],
			StagedDeletes: s.Stage.Deletes[ref.Address],
			CommitSeq:     e.Visibility.CommitSeq(),
			Stable:        s.Owner.Isolation.Stable(),
			Frontier:      s.Owner.Frontier,
		},
		dml.UpdateRowRequest{RowLookup: r.RowLookup},
	)
	if err != nil {
		return latestRowResult{}, err
	}
	return latestRowResult{latest: latest, parent: parent, schema: namespace.Name()}, nil
}
