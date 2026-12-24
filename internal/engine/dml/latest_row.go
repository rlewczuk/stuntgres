package dml

import (
	"errors"

	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"

	"stuntgres/internal/sqlstate"
)

// LatestRowSource is the locked state a latest-row read decides over: the
// relation's storage as the transaction sees it (nil once replaced), the
// transaction's own writes and deletions of that relation, the running SQL
// command, the commit sequence, and whether the snapshot is stable with its
// frontier. The caller captures it under Engine.mu after its catalog epoch
// checks; the readers take no lock and never wait.
type LatestRowSource struct {
	Store         *storage.Relation
	OwnWrites     []storage.RowVersion
	OwnDeletes    *visibility.PrivateDeletes
	StagedWrites  []storage.RowVersion
	StagedDeletes *visibility.PrivateDeletes
	CommitSeq     ids.CommitSeq
	Stable        bool
	Frontier      ids.CommitSeq
	Command       uint64
}

func (src LatestRowSource) privateVersion(row ids.RowID, version ids.VersionID, hint int) (storage.RowVersion, int, bool) {
	for _, rows := range [2][]storage.RowVersion{src.StagedWrites, src.OwnWrites} {
		if candidate, slot, found := storage.RowByVersion(rows, row, version, hint); found {
			return candidate, slot, true
		}
		for _, candidate := range rows {
			if candidate.Row != row {
				continue
			}
			for prior := candidate.PrivateHistory; prior != nil; prior = prior.Next {
				if prior.Version.Version == version {
					return prior.Version, -1, true
				}
			}
		}
	}
	return storage.RowVersion{}, -1, false
}

// supersededBy is the command that privately replaced version.
func (src LatestRowSource) supersededBy(row ids.RowID, version ids.VersionID) (uint64, bool) {
	for _, rows := range [2][]storage.RowVersion{src.StagedWrites, src.OwnWrites} {
		for _, candidate := range rows {
			if candidate.Row != row {
				continue
			}
			for prior := candidate.PrivateHistory; prior != nil; prior = prior.Next {
				if prior.Version.Version == version {
					return prior.EndCommand, true
				}
			}
		}
	}
	return 0, false
}

// endedBy is the command of this transaction that replaced or deleted row.
// Only a row with a successor can have been replaced, which spares the scan of
// the private rows for every other candidate.
func (src LatestRowSource) endedBy(row storage.RowVersion) (uint64, bool) {
	if src.Store.Headers.Header(row.Version).Successor > row.Version {
		if command, ok := src.supersededBy(row.Row, row.Version); ok {
			return command, true
		}
	}
	for _, deletes := range [2]*visibility.PrivateDeletes{src.StagedDeletes, src.OwnDeletes} {
		if deletes.Ends(row) {
			end, _ := deletes.Lookup(row.Row, row.Version)
			return end.EndCommand, true
		}
	}
	return 0, false
}

func (src LatestRowSource) requested(rows []storage.RowVersion, r RowLookup) (storage.RowVersion, int, bool) {
	if r.Physical == 0 {
		return storage.RowVersion{}, -1, false
	}
	version := r.Physical
	for {
		row, slot, found := storage.RowByVersion(rows, r.Row, version, r.Hint)
		if !found {
			row, slot, found = src.privateVersion(r.Row, version, r.Hint)
		}
		if !found {
			row, slot, found = src.Store.PhysicalVersion(version, r.Hint)
		}
		if !found || row.Row != r.Row {
			return storage.RowVersion{}, -1, false
		}
		row = src.Store.Headers.Apply(row)
		next := src.Store.Headers.Header(version).Successor
		// A forced self-link is reset by repair; only a real later UPDATE
		// can supply a successor. Never guess another same-RowID head.
		if next <= version {
			return row, slot, true
		}
		_, _, ownSuccessor := src.privateVersion(r.Row, next, -1)
		if r.Snapshot && ownSuccessor {
			// The command follows only its own replacements: the first version
			// that another command replaced is the answer.
			if command, ended := src.supersededBy(r.Row, version); ended && r.triggered(command, src.Command) {
				return row, slot, true
			}
		}
		// A successor that is not our own replaced the row only if it committed.
		// A rolled-back UPDATE leaves its dead link behind, also on a row that
		// this transaction or a committed DELETE ends later.
		if !ownSuccessor && (storage.RowLive(row, src.CommitSeq, src.Store.Ends) || !src.committed(next)) {
			return row, slot, true
		}
		version = next
	}
}

// committed reports whether an UPDATE that wrote version committed. A version
// that rolled back has no commit sequence and is discarded, or not stored: its
// transaction is still open or VACUUM has removed it. heap_force_freeze can make
// it visible: then it is a row of its own, not the replacement.
func (src LatestRowSource) committed(version ids.VersionID) bool {
	row, _, stored := src.Store.PhysicalVersion(version, -1)
	return stored && row.Born != 0
}

func (src LatestRowSource) live(row storage.RowVersion) bool {
	return visibility.LiveVersion(row, src.CommitSeq, src.Store.Ends, src.OwnDeletes) && !src.StagedDeletes.Ends(row)
}

// A moved source has no same-relation successor. A concurrent waiter must
// neither resurrect it, silently skip it as DELETE nor chase another leaf.
func (src LatestRowSource) movementConflict(row storage.RowVersion) error {
	if row.ForcedFrozen && row.ForcedEnd == 0 {
		return nil
	}
	if ends := src.Store.Ends; ends != nil {
		if end, ok := ends.Lookup(row.Row, row.Version); ok && end.End <= src.CommitSeq && end.Moved {
			return sqlstate.New("40001", "tuple to be locked was already moved to another partition due to concurrent update")
		}
	}
	return nil
}

// latestRowPolicy is the per-operation policy of the shared latest-row read.
type latestRowPolicy struct {
	own           bool // honor RowLookup.Own over the transaction's own writes
	expectedStore *storage.Relation
	requireStore  bool
	invalid       string
}

func (src LatestRowSource) latestRow(r RowLookup, p latestRowPolicy) (LatestRow, error) {
	store := src.Store
	if store == nil || p.requireStore && store != p.expectedStore {
		return LatestRow{}, ids.ErrCatalogReplaced
	}
	rows := store.Versions
	if p.own && r.Own {
		rows = src.OwnWrites
	}
	row, hint, found := src.requested(rows, r)
	if !found {
		return LatestRow{}, errors.New(p.invalid)
	}
	if err := visibility.RepeatableConflict(src.Stable, src.Frontier, row, store.Ends); err != nil {
		return LatestRow{}, err
	}
	if err := src.movementConflict(row); err != nil {
		return LatestRow{}, err
	}
	latest := LatestRow{Version: row, Hint: hint, Live: src.live(row)}
	if r.Snapshot {
		if command, ended := src.endedBy(row); ended && r.triggered(command, src.Command) {
			latest.Live, latest.Triggered = false, true
		}
	}
	return latest, nil
}

// LatestUpdateRow reads an UPDATE predecessor; it conflicts under a retained
// snapshot.
func LatestUpdateRow(src LatestRowSource, r UpdateRowRequest) (LatestRow, error) {
	return src.latestRow(r.RowLookup, latestRowPolicy{own: true, invalid: "stuntgres: invalid update predecessor"})
}

// LatestDeleteRow reads a DELETE predecessor. Row arbitration freezes
// identity, not a stale ordinal or pre-wait predicate.
func LatestDeleteRow(src LatestRowSource, r DeleteRowRequest) (LatestRow, error) {
	return src.latestRow(r.RowLookup, latestRowPolicy{own: true, expectedStore: r.Storage, requireStore: true, invalid: "stuntgres: invalid deletion predecessor"})
}

// LatestMergeRow prefers the transaction's own target version. Committed
// predecessors outside a retained snapshot conflict before action evaluation.
func LatestMergeRow(src LatestRowSource, r MergeRowRequest) (LatestRow, error) {
	return src.latestRow(r.RowLookup, latestRowPolicy{invalid: "stuntgres: invalid MERGE predecessor"})
}
