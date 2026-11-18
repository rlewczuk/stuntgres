package inquiry

import (
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func (rt SessionRuntime[H]) TransactionAge(xid uint32) (int32, error) {
	h := rt.Host
	h.LockEngine()
	defer h.UnlockEngine()
	if h.TransactionRef().Epoch() != h.CatalogEpochLocked() {
		return 0, ids.ErrCatalogReplaced
	}
	return h.TransactionAgeLocked(xid)
}

func (rt SessionRuntime[H]) MultiTransactionAge(xid uint32) (int32, error) {
	h := rt.Host
	return h.LockManager().MultiAge(h.Ticket(), xid)
}

func (rt SessionRuntime[H]) CurrentTransactionID(assign bool) (uint64, error) {
	h := rt.Host
	h.LockEngine()
	defer h.UnlockEngine()
	if h.TransactionRef().Epoch() != h.CatalogEpochLocked() {
		return 0, ids.ErrCatalogReplaced
	}
	if assign {
		if err := h.AssignTopTransactionXIDLocked(); err != nil {
			return 0, err
		}
	}
	return h.VisibilityLocked().FullXIDLocked(h.TransactionRef()), nil
}

func (rt SessionRuntime[H]) CurrentSnapshot() (*sqltype.Snapshot, error) {
	h := rt.Host
	h.LockEngine()
	defer h.UnlockEngine()
	snapshot, err := h.CurrentSnapshotLocked()
	if err != nil {
		return nil, err
	}
	if snapshot == nil {
		return nil, sqlstate.New("55000", "no active snapshot")
	}
	return snapshot, nil
}

func (rt SessionRuntime[H]) TransactionStatus(full uint64) (string, bool, error) {
	h := rt.Host
	h.LockEngine()
	defer h.UnlockEngine()
	if h.TransactionRef().Epoch() != h.CatalogEpochLocked() {
		return "", false, ids.ErrCatalogReplaced
	}
	return h.VisibilityLocked().TransactionStatusLocked(full)
}

func (rt SessionRuntime[H]) TransactionMembers(xid uint32, result *sqltype.Descriptor) ([]sqltype.Value, error) {
	h := rt.Host
	members, err := h.LockManager().MultiXactMembers(h.CatalogDomain(), h.Ticket(), xid)
	if err != nil {
		return nil, err
	}
	// The manager's sole snapshot clone is released before SQL packing. No
	// engine mutex or manager mutex is held while constructing owned records.
	rows := make([]sqltype.Value, len(members))
	for i, m := range members {
		x, err := sqltype.XIDValue(result.CompositeMember(0).Usage.Type, m.XID)
		if err != nil {
			return nil, err
		}
		mode := sqltype.String(result.CompositeMember(1).Usage.Type, m.Mode.Name())
		rows[i], err = sqltype.OwnedCompositeValue(result, []sqltype.Value{x, mode})
		if err != nil {
			return nil, err
		}
	}
	return rows, nil
}
func commitTimestampDisabled() error {
	return &sqlstate.Error{
		Severity:            "ERROR",
		SeverityUnlocalized: "ERROR",
		Code:                "55000",
		Message:             "could not get commit timestamp data",
		Hint:                `Make sure the configuration parameter "track_commit_timestamp" is set.`,
	}
}

func (rt SessionRuntime[H]) CommitTimestamp(xid uint32) (int64, uint32, bool, error) {
	h := rt.Host
	h.LockEngine()
	registry := h.VisibilityLocked()
	if !registry.TracksCommitTimestamps() {
		h.UnlockEngine()
		return 0, 0, false, commitTimestampDisabled()
	}
	entry := registry.LookupCommitTimestampLocked(xid)
	h.UnlockEngine()
	return entry.Stamp, entry.Origin, entry.Present, nil
}

func (rt SessionRuntime[H]) LastCommittedTransaction() (uint32, int64, uint32, bool, error) {
	h := rt.Host
	h.LockEngine()
	registry := h.VisibilityLocked()
	if !registry.TracksCommitTimestamps() {
		h.UnlockEngine()
		return 0, 0, 0, false, commitTimestampDisabled()
	}
	xid, entry := registry.LastCommittedXID(), registry.LastCommitTimestamp()
	h.UnlockEngine()
	return xid, entry.Stamp, entry.Origin, entry.Present, nil
}
