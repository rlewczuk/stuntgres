package core

import (
	"fmt"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/sqlstate"
)

type ginOwnerCapture struct {
	owner                *session.TransactionOwner
	twoPhase             *session.TwoPhaseTransaction
	ref                  ids.TxRef
	revision             uint64
	writes, nextWrites   map[ids.ObjectAddress][]storage.RowVersion
	journal, nextJournal *session.Journal
	saves, nextSaves     []session.SavepointMark
	eligibleSaves        []bool
	deletes              map[ids.ObjectAddress]*visibility.PrivateDeletes
	claimed              bool
	changed              bool
}

// ginMaintenanceTarget preserves index_open's kind check before recovery and
// the AM/TEMP/owner checks. Recovery is supplied by the runtime's recovery fact;
// like pg_is_in_recovery, the embedded engine currently supplies false.
func ginMaintenanceTarget(auth AuthorizationView, target *catalog.Relation, recovery bool, token ids.SessionToken) error {
	if target.RelationKind != catalog.IndexRelation || target.SQLIndex == nil {
		return sqlstate.New("42809", fmt.Sprintf("\"%s\" is not an index", target.Name()))
	}
	if recovery {
		return &sqlstate.Error{
			Severity:            "ERROR",
			SeverityUnlocalized: "ERROR",
			Code:                "55000",
			Message:             "recovery is in progress",
			Hint:                "GIN pending list cannot be cleaned up during recovery.",
		}
	}
	parent, _ := auth.Catalog.Relation(target.SQLIndex.Parent)
	if target.SQLIndex.Method != catalog.GinMethod || target.SQLIndex.MethodIdentity() != 2742 || parent != nil && parent.Partition != nil {
		return sqlstate.New("42809", fmt.Sprintf("\"%s\" is not a GIN index", target.Name()))
	}
	if ns, ok := auth.Catalog.Namespace(target.Namespace()); ok && ns.Temporary != (ids.SessionToken{}) && ns.Temporary != token {
		return sqlstate.New("0A000", "cannot access temporary indexes of other sessions")
	}
	return auth.Check(access.Requirement{Object: auth.Ref(target.Address()), OwnerOnly: true})
}

func (h *functionHost) GinCleanPendingList(oid ids.OID) (int64, error) {
	s, e := h.scope(), h.scope().Engine()
	if err := s.Active(); err != nil {
		return 0, err
	}
	address := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: oid}
	e.Mu.Lock()
	auth, err := s.callableAuthorizationLocked(e)
	var target *catalog.Relation
	var ref ids.ObjectRef
	if err == nil {
		target, _ = auth.Catalog.Relation(address)
		ref = auth.Ref(address)
		if target == nil {
			err = sqlstate.New("XX000", fmt.Sprintf("could not open relation with OID %d", oid))
		}
	}
	e.Mu.Unlock()
	if err != nil {
		return 0, err
	}
	var contribution lock.RelationContribution
	defer e.Locks.ReleaseRelation(&contribution)
	if err := h.host().AcquireRelationContribution(ref, lock.RowExclusive, &contribution); err != nil {
		return 0, err
	}
	r := ginCleanupRun{
		h: h, s: s, e: e, address: address, target: target, ref: ref,
	}
	for {
		r.ginCleanupAttempt = ginCleanupAttempt{}
		var err error
		r.owners, err = r.h.host().LockHeapStatisticsCohort()
		if err != nil {
			return 0, err
		}
		valid, err := r.captureLocked()
		r.h.host().UnlockHeapStatisticsCohort(r.owners)
		if err != nil {
			return 0, err
		}
		if !valid {
			r.s.Op.EmitNotice(
				session.LevelDebug1,
				sqlstate.Error{Severity: "DEBUG", SeverityUnlocalized: "DEBUG", Code: "55000", Message: fmt.Sprintf("index \"%s\" is not valid", r.target.Name())},
			)
			return 0, nil
		}
		if err := r.prepareCleanup(); err != nil {
			return 0, err
		}
		locked, err := r.h.host().LockHeapStatisticsCohort()
		if err != nil {
			return 0, err
		}
		changed, err := r.fenceLocked(locked)
		r.h.host().UnlockHeapStatisticsCohort(locked)
		if err != nil {
			return 0, err
		}
		if changed {
			continue
		}
		return storage.GinPageEstimate(r.incidences), nil
	}
}

func sameGinWriteMaps(a, b map[ids.ObjectAddress][]storage.RowVersion) bool {
	if len(a) != len(b) {
		return false
	}
	for address, rows := range a {
		next, ok := b[address]
		if !ok || !storage.SameVersionRoot(rows, next) {
			return false
		}
	}
	return true
}
