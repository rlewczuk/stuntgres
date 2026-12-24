package lock

import (
	"iter"
	"maps"
	"slices"

	"stuntgres/internal/engine/ids"
)

// rowKey names one row version within its relation. A repaired lineage has its
// repair anchor in row and a nonzero stamp (TupleResource).
type rowKey struct {
	row     ids.RowID
	version ids.VersionID
	stamp   uint64
}

func (tuple *MultiTuple) rowKey() rowKey {
	return rowKey{tuple.Row, tuple.Version, uint64(tuple.High)<<32 | uint64(tuple.Low)}
}

func (key rowKey) tuple(ref ids.ObjectRef) MultiTuple {
	resource := Resource{ObjectRef: ref, Row: key.row}
	if key.stamp != 0 {
		resource.Kind = repairedTupleResource
		resource.High, resource.Low = uint32(key.stamp>>32), uint32(key.stamp)
	}
	return MultiTuple{resource, key.version}
}

// rowTable holds the row records of one relation: raw xmax and MultiXact
// members of row versions that were locked or updated. Only multiRow, setMultiRow
// and the functions of this file touch it.
type rowTable struct {
	rows map[rowKey]multiRow
	peak int // most entries since rows was allocated; Go maps keep their buckets
}

// multiRow is the record of tuple, zero when it has none. Caller holds mu.
func (m *Manager) multiRow(tuple MultiTuple) multiRow {
	if table := m.rows[tuple.ObjectRef]; table != nil {
		return table.rows[tuple.rowKey()]
	}
	return multiRow{}
}

// setMultiRow replaces the record of tuple for the transaction of t; a record
// without members removes it. Caller holds mu.
func (m *Manager) setMultiRow(t *Ticket, tuple MultiTuple, row multiRow) {
	table := m.rows[tuple.ObjectRef]
	if len(row.members) == 0 {
		if table != nil {
			delete(table.rows, tuple.rowKey())
			m.shrinkRowTable(tuple.ObjectRef, table)
		}
		return
	}
	if table == nil {
		if m.rows == nil {
			m.rows = make(map[ids.ObjectRef]*rowTable)
		}
		table = &rowTable{rows: make(map[rowKey]multiRow)}
		m.rows[tuple.ObjectRef] = table
		if t.firstRecords == nil {
			t.firstRecords = make(map[ids.ObjectRef]struct{})
		}
		t.firstRecords[tuple.ObjectRef] = struct{}{}
	}
	table.rows[tuple.rowKey()] = row
	table.peak = max(table.peak, len(table.rows))
}

// FirstRecords is the set of relations of which t made the first row record since
// they had none. So every relation with row records is in the set of one ticket,
// whoever adds more. Only for a ticket that has ended; the set does not change any
// more.
func (t *Ticket) FirstRecords() map[ids.ObjectRef]struct{} { return t.firstRecords }

// shrinkRowTable gives back the memory of removed records: an empty table goes,
// and a map that has shrunk to a quarter is rebuilt. The rebuild copies all
// remaining records, at most a quarter of the peak, in one hold of mu; it is rare
// and keeping the buckets would keep the memory of the peak. Caller holds mu.
func (m *Manager) shrinkRowTable(ref ids.ObjectRef, table *rowTable) {
	if len(table.rows) == 0 {
		delete(m.rows, ref)
		return
	}
	if table.peak < 64 || len(table.rows) > table.peak/4 {
		return
	}
	rows := make(map[rowKey]multiRow, len(table.rows))
	for key, row := range table.rows {
		rows[key] = row
	}
	table.rows, table.peak = rows, len(rows)
}

// rowRecordBatch is the most records handled in one critical section.
const rowRecordBatch = 4096

// RowRecord names a listed record of one relation.
type RowRecord struct{ key rowKey }

// Version is the row version that the record belongs to.
func (r RowRecord) Version() ids.VersionID { return r.key.version }

// running yields the open transactions that can still ask for the record. Every
// member counts, whatever its contributions: the raw xmax stays while the
// transaction runs, also after ROLLBACK TO SAVEPOINT. And so does the creator of
// the version: until it ends the version can be private, in no heap, although
// the lockers it inherited have ended.
func (row *multiRow) running() iter.Seq[*Outcome] {
	return func(yield func(*Outcome) bool) {
		if row.creator != nil && !row.creator.OwnershipEnded() && !yield(row.creator) {
			return
		}
		for i := range row.members {
			if owner := row.members[i].owner; owner != nil && !owner.OwnershipEnded() && !yield(owner) {
				return
			}
		}
	}
}

func (row *multiRow) ended() bool {
	for range row.running() {
		return false
	}
	return true
}

// rowRecords yields the records of ref. Caller holds mu, which is released and
// retaken between batches: a record that is added meanwhile may be missed.
func (m *Manager) rowRecords(ref ids.ObjectRef) iter.Seq2[rowKey, multiRow] {
	return func(yield func(rowKey, multiRow) bool) {
		table := m.rows[ref]
		if table == nil {
			return
		}
		seen := 0
		for key, row := range table.rows {
			if !yield(key, row) {
				return
			}
			if seen++; seen%rowRecordBatch == 0 {
				m.mu.Unlock()
				m.mu.Lock()
			}
		}
	}
}

// EndedRowRecords lists the records of ref's row versions that only ended
// transactions have touched. They may be forgotten once their version is in no
// heap that anyone can still read, which only the caller can tell. The caller
// must read the heaps after this call: an ended transaction has published or
// discarded its versions before its ticket ended.
func (m *Manager) EndedRowRecords(ref ids.ObjectRef) []RowRecord {
	m.mu.Lock()
	defer m.mu.Unlock()
	var records []RowRecord
	for key, row := range m.rowRecords(ref) {
		if row.ended() {
			records = append(records, RowRecord{key})
		}
	}
	return records
}

// RowRecordOwners returns the running transactions that keep records of ref.
func (m *Manager) RowRecordOwners(ref ids.ObjectRef) []*Outcome {
	m.mu.Lock()
	defer m.mu.Unlock()
	owners := make(map[*Outcome]struct{})
	for _, row := range m.rowRecords(ref) {
		for owner := range row.running() {
			owners[owner] = struct{}{}
		}
	}
	return slices.Collect(maps.Keys(owners))
}

// ForgetRowRecords removes listed records of ref, except those that a running
// transaction has used since, and reports whether ref has any record left. No
// waiter depends on a record: queues and grants are in Manager.entries.
func (m *Manager) ForgetRowRecords(ref ids.ObjectRef, records []RowRecord) (left bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for seen, record := range records {
		if seen != 0 && seen%rowRecordBatch == 0 {
			m.mu.Unlock()
			m.mu.Lock()
		}
		// The table can go or be rebuilt whenever mu was free.
		if table := m.rows[ref]; table != nil {
			if row, ok := table.rows[record.key]; ok && row.ended() {
				delete(table.rows, record.key)
			}
		}
	}
	if table := m.rows[ref]; table != nil && len(records) != 0 {
		m.shrinkRowTable(ref, table)
	}
	return m.rows[ref] != nil
}
