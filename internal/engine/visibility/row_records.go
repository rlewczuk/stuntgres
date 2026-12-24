package visibility

// RowRecordBoundaryLocked is the snapshot boundary of a heap change that is
// being published now. Every snapshot that can still read the heap before the
// change has an Xmin up to it. The next XID is included: a publication that
// assigned no writer XID leaves the Xmin of older snapshots there. Caller holds
// Engine.mu.
func (reg *Registry) RowRecordBoundaryLocked() uint64 {
	if reg.visibilityXID == ^uint64(0) {
		return reg.visibilityXID
	}
	return reg.visibilityXID + 1
}

// OldestSnapshotXminLocked is the lowest Xmin of all advertised snapshots,
// including safe builders and exports, and the maximum when there is none.
// Caller holds Engine.mu.
func (reg *Registry) OldestSnapshotXminLocked() uint64 {
	oldest := ^uint64(0)
	for _, entry := range reg.Entries {
		if entry.Snapshot || entry.SafeBuilder {
			oldest = min(oldest, entry.Xmin)
		}
		if entry.ExportXmin != 0 {
			oldest = min(oldest, entry.ExportXmin)
		}
	}
	return oldest
}
