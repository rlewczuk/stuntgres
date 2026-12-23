package core

import (
	"errors"
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/sqlstate"
)

type tupleIdentity struct {
	ref     ids.ObjectRef
	version ids.VersionID
}

// Ordinary grants need no side allocation. Only a repaired physical header
// needs a remembered key, so later events cannot attribute an old grant to a
// newly repaired header. This is statement admission evidence, not lock state.
func (s *StatementScope) admittedTuple(ref ids.ObjectRef, row storage.RowVersion) lock.Resource {
	if resource, ok := s.tupleAdmissions[tupleIdentity{ref, row.Version}]; ok {
		return resource
	}
	return lock.Resource{ObjectRef: ref, Row: row.Row}
}

func (s *StatementScope) rememberTuple(ref ids.ObjectRef, row storage.RowVersion, resource lock.Resource) {
	if resource == (lock.Resource{ObjectRef: ref, Row: row.Row}) {
		return
	}
	if s.tupleAdmissions == nil {
		s.tupleAdmissions = make(map[tupleIdentity]lock.Resource)
	}
	s.tupleAdmissions[tupleIdentity{ref, row.Version}] = resource
}

// Caller holds Engine.Mu. Exact private history and canonical physical slots
// share the current immutable header root; no same-RowID retarget is allowed.
func (s *StatementScope) tupleResourceLocked(ref ids.ObjectRef, row storage.RowVersion, expected *storage.Relation) (lock.Resource, error) {
	e := s.Engine()
	if ref.Domain() != e.Catalog.Domain || ref.Epoch != e.Catalog.State.Epoch() || ref.Epoch != s.TxRef.Epoch() {
		return lock.Resource{}, ids.ErrCatalogReplaced
	}
	store := e.PrivateStorageLocked(s.PendingCatalog(), ref.Address)
	if store == nil || expected != nil && store != expected {
		return lock.Resource{}, ids.ErrCatalogReplaced
	}
	if row.Row == 0 || row.Version == 0 {
		return lock.Resource{}, errors.New("stuntgres: invalid exact tuple admission")
	}
	return exec.TupleResource(ref, row, store.Headers)
}

// A nil root means the descriptor is authoritative, including a private
// override that drops the relation or replaces it with a non-relation.
type tupleWaitCatalog struct {
	root       *catalog.State
	descriptor catalog.Descriptor
}

// Caller holds Engine.Mu and has validated the exact tuple resource.
func (s *StatementScope) tupleWaitCatalogLocked(address ids.ObjectAddress) tupleWaitCatalog {
	if pending := s.PendingCatalog(); pending != nil {
		if descriptor, ok := pending.Descriptors[address]; ok {
			return tupleWaitCatalog{descriptor: descriptor}
		}
	}
	return tupleWaitCatalog{root: s.Engine().Catalog.State}
}

func tupleWaitError(err error, wait dml.TupleWait, captured tupleWaitCatalog, address ids.ObjectAddress, version ids.VersionID) error {
	if wait.Operation == 0 {
		return err
	}
	var diagnostic *sqlstate.Error
	if !errors.As(err, &diagnostic) || diagnostic.Severity != "ERROR" {
		return err
	}
	switch diagnostic.Code {
	case "55P03", "57014", "40P01":
	default:
		return err
	}
	var format string
	switch wait.Operation {
	case dml.TupleLock:
		format = `while locking tuple (%d,%d) in relation "%s"`
	case dml.TupleUpdate:
		format = `while updating tuple (%d,%d) in relation "%s"`
	case dml.TupleDelete:
		format = `while deleting tuple (%d,%d) in relation "%s"`
	case dml.TupleLockUpdated:
		format = `while locking updated version (%d,%d) of tuple in relation "%s"`
	case dml.TupleRecheckUpdated:
		format = `while rechecking updated tuple (%d,%d) in relation "%s"`
	default:
		return err
	}
	var relation *catalog.Relation
	if captured.root != nil {
		relation, _ = captured.root.Relation(address)
	} else {
		relation, _ = captured.descriptor.(*catalog.Relation)
	}
	if relation == nil || relation.Name() == "" {
		return err
	}
	if wait.DiagnosticVersion != 0 {
		version = wait.DiagnosticVersion
	}
	block, offset, tidErr := storage.LogicalTID(version)
	if tidErr != nil {
		return err
	}
	enriched := *diagnostic
	enriched.Context = fmt.Sprintf(format, block, offset, relation.Name())
	if diagnostic.Context != "" {
		enriched.Context += "\n" + diagnostic.Context
	}
	return sqlstate.WithDiagnostic(err, &enriched)
}

// Capture -> release -> manager -> readmission. A repair never cancels or
// releases the old genuine request: if the key changed, acquire its replacement
// outside all metadata mutexes and keep both actual grants on their own ticket.
func (s *StatementScope) acquireTuple(ref ids.ObjectRef, row storage.RowVersion, expected *storage.Relation, mode lock.Mode, policy lock.Policy, wait dml.TupleWait, query *exec.Leaf) error {
	e := s.Engine()
	for {
		if err := s.Active(); err != nil {
			return err
		}
		e.Mu.Lock()
		var captured tupleWaitCatalog
		if query != nil {
			pending := s.PendingCatalog()
			var err error
			captured.descriptor, err = CurrentQuerySourceLocked(e, e.PrivateCatalogLocked(pending), pending, *query)
			if err != nil {
				e.Mu.Unlock()
				return err
			}
		}
		resource, err := s.tupleResourceLocked(ref, row, expected)
		if err == nil && wait.Operation != 0 && query == nil {
			captured = s.tupleWaitCatalogLocked(ref.Address)
		}
		e.Mu.Unlock()
		if err != nil {
			return err
		}
		request, err := e.Locks.StartAcquire(s.Op.Context(), s.LockTicket, resource, mode, policy)
		if err != nil {
			return err
		}
		if request != nil {
			if s.ReplacementRead {
				e.ReplacementMu.RUnlock()
				s.ReplacementRead = false
			}
			if err = request.Wait(); err != nil {
				return tupleWaitError(err, wait, captured, ref.Address, row.Version)
			}
			if s.implicit {
				e.ReplacementMu.RLock()
				s.ReplacementRead = true
			}
		}
		e.Mu.Lock()
		current, err := s.tupleResourceLocked(ref, row, expected)
		if err == nil && current == resource {
			s.rememberTuple(ref, row, resource)
		}
		e.Mu.Unlock()
		if err != nil {
			return err
		}
		if current == resource {
			return nil
		}
	}
}

func tupleGrantMode(mode lock.MultiMode) lock.Mode {
	switch mode {
	case lock.MultiKeyShare:
		return lock.ForKeyShare
	case lock.MultiShare:
		return lock.ForShare
	case lock.MultiNoKeyLock, lock.MultiNoKeyAction:
		return lock.ForNoKeyUpdate
	default:
		return lock.ForUpdate
	}
}

// Returns with Owner.Mu then Engine.Mu held. The final exact key comparison
// and the caller's publication are one acceptance critical section. A changed
// key is readmitted outside both mutexes, without discarding any old grant.
func (s *StatementScope) tupleStageAndLock(ref ids.ObjectRef, expected *storage.Relation, rows []storage.RowVersion, modes []lock.MultiMode, action lock.MultiMode, operation dml.TupleOperation) error {
	e := s.Engine()
	for {
		for i, row := range rows {
			mode := action
			if mode == 0 && i < len(modes) {
				mode = modes[i]
			}
			grant := tupleGrantMode(mode)
			if grant == lock.ForNoKeyUpdate {
				grant |= lock.ForUpdate
			}
			if !e.Locks.Holds(s.LockTicket, s.admittedTuple(ref, row), grant) {
				return errors.New("stuntgres: tuple stage requires its admitted row grant")
			}
		}
		s.Owner.Mu.Lock()
		e.Mu.Lock()
		changed := -1
		for i, row := range rows {
			resource, err := s.tupleResourceLocked(ref, row, expected)
			if err != nil {
				e.Mu.Unlock()
				s.Owner.Mu.Unlock()
				return err
			}
			if resource != s.admittedTuple(ref, row) {
				changed = i
				break
			}
		}
		if changed < 0 {
			return nil
		}
		e.Mu.Unlock()
		s.Owner.Mu.Unlock()
		mode := action
		if mode == 0 && changed < len(modes) {
			mode = modes[changed]
		}
		if err := s.acquireUpdateRowMode(ref, rows[changed], expected, tupleGrantMode(mode), dml.TupleWait{Operation: operation}); err != nil {
			return err
		}
	}
}

// Caller holds Owner.Mu and Engine.Mu after exact-key admission. A proposal
// computed for another physical tuple is never accepted against its successor.
// Stable crosschecks and movement failures retain their canonical SQL errors.
func (s *StatementScope) checkTupleProposalLocked(ref ids.ObjectRef, expected storage.RowVersion, hint int) error {
	latest, err := dml.LatestUpdateRow(
		s.latestRowSourceLocked(ref.Address),
		dml.UpdateRowRequest{RowLookup: dml.RowLookup{Ref: ref, Row: expected.Row, Physical: expected.Version, Own: expected.Born == 0 && !expected.ForcedFrozen, Hint: hint}},
	)
	if err != nil {
		return err
	}
	if !latest.Live || latest.Version.Version != expected.Version {
		return dml.ErrTupleRecheck
	}
	return nil
}

// Original candidate authority and the producer-checked physical tuple are
// distinct. A late successor requires EPQ, not unchecked canonical retargeting.
func (s *StatementScope) deletionStageAndLock(candidate visibility.DeleteCandidate, expected storage.RowVersion) (storage.RowVersion, int, error) {
	e := s.Engine()
	if candidate.Storage == nil {
		return storage.RowVersion{}, -1, ids.ErrCatalogReplaced
	}
	if expected.Row != candidate.Row || expected.Version == 0 {
		return storage.RowVersion{}, -1, errors.New("stuntgres: invalid checked deletion identity")
	}
	if err := s.tupleStageAndLock(candidate.Ref, candidate.Storage, []storage.RowVersion{expected}, nil, lock.MultiUpdateAction, dml.TupleDelete); err != nil {
		return storage.RowVersion{}, -1, err
	}
	unlock := func() { e.Mu.Unlock(); s.Owner.Mu.Unlock() }
	if root := s.Stage.Deletes[candidate.Ref.Address]; root != nil {
		if prior, ok := root.Lookup(expected.Row, expected.Version); ok && prior.RepairStamp == candidate.Storage.Headers.Header(expected.Version).RepairStamp {
			unlock()
			// The row's own BEFORE trigger deleted it through a nested command.
			if prior.EndCommand != s.triggers.effectCommand {
				return storage.RowVersion{}, -1, dml.TriggeredDeleteError(dml.TupleDelete, true)
			}
			return storage.RowVersion{}, -1, errors.New("stuntgres: duplicate staged deletion")
		}
	}
	// Only ask whether expected is still the latest version: MERGE follows
	// nested commands to it, and DELETE rereads and judges on a recheck.
	request := dml.NewDeleteRowRequest(candidate)
	request.Snapshot = false
	latest, err := dml.LatestDeleteRow(s.latestRowSourceLocked(candidate.Ref.Address), request)
	if err == nil && (!latest.Live || latest.Version.Version != expected.Version) {
		err = dml.ErrTupleRecheck
	}
	if err != nil {
		unlock()
		return storage.RowVersion{}, -1, err
	}
	return latest.Version, latest.Hint, nil
}
