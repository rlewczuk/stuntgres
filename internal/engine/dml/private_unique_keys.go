package dml

import (
	"context"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

// PrivateUniqueKeys indexes the unique keys of one transaction's private rows,
// own and staged, per relation and unique index. Nothing notifies it: every
// probe synchronises it with the row vectors it is given, so savepoint,
// exception block and statement rollback, TRUNCATE, rewrites and index DDL
// need no invalidation. Only the statement executing in the transaction uses it.
type PrivateUniqueKeys struct {
	tx        ids.TxRef
	relations map[ids.ObjectAddress]*privateUniqueRelation
}

// NewPrivateUniqueKeys is the empty index of tx.
func NewPrivateUniqueKeys(tx ids.TxRef) *PrivateUniqueKeys { return &PrivateUniqueKeys{tx: tx} }

// Tx is the transaction whose rows k indexes.
func (k *PrivateUniqueKeys) Tx() ids.TxRef { return k.tx }

// privateUniqueRelation indexes one relation. In a routine, own rows are also
// staged; the staged lineage hides the own copy.
type privateUniqueRelation struct{ staged, own privateUniqueRows }

// synchronise makes the relation at a follow private.
func (k *PrivateUniqueKeys) synchronise(a ids.ObjectAddress, private PrivateRows) *privateUniqueRelation {
	relation := k.relations[a]
	if relation == nil {
		if k.relations == nil {
			k.relations = make(map[ids.ObjectAddress]*privateUniqueRelation)
		}
		relation = new(privateUniqueRelation)
		k.relations[a] = relation
	}
	relation.staged.sync(private.Staged)
	relation.own.sync(private.Own)
	return relation
}

// conflict is the live private row that has key on bound's index, staged rows
// first, with its captured header applied. private is what was synchronised.
func (r *privateUniqueRelation) conflict(
	h Host,
	bound *index.UniqueBoundKey,
	evaluation *exec.Context,
	key []sqltype.Value,
	excluded []storage.RowVersion,
	purpose index.ProbePurpose,
	headers *storage.HeapHeaderRoot,
	private PrivateRows,
) (storage.RowVersion, bool, error) {
	hash, err := index.UniqueKeyHash(evaluation.Context, bound.Ordering, bound.Grouping, key)
	if err != nil {
		return storage.RowVersion{}, false, err
	}
	compute := func(row storage.RowVersion) (index.UniqueSlotKey, error) {
		member, existing, err := ExistingUniqueOutput(h, bound, row, evaluation, purpose)
		if err != nil || !member {
			return index.UniqueSlotKey{}, err
		}
		return index.NewUniqueSlotKey(evaluation.Context, bound, existing)
	}
	for _, rows := range [2]*privateUniqueRows{&r.staged, &r.own} {
		slots, err := rows.index(evaluation.Context, bound.Index, bound.Parent, compute)
		if err != nil {
			return storage.RowVersion{}, false, err
		}
		for slot := range slots.Candidates(hash) {
			row := headers.Apply(rows.rows[slot])
			if rows == &r.own && r.staged.replaces(row) ||
				index.UniqueRowExcluded(row.Row, row.Version, excluded) ||
				index.UniqueRowDeleted(row, private.OwnDeletes, private.StagedDeletes) {
				continue
			}
			equal, err := matchesExistingUnique(h, bound, row, evaluation, key, purpose)
			if err != nil || equal {
				return row, equal, err
			}
		}
	}
	return storage.RowVersion{}, false, nil
}

type writeVersionIdentity struct {
	Version     ids.VersionID
	RepairStamp uint64
}

func writeIdentity(row storage.RowVersion) writeVersionIdentity {
	return writeVersionIdentity{row.Version, row.RepairStamp}
}

// privateSlot is the version a slot held when it was last synchronised.
type privateSlot struct {
	row     ids.RowID
	version writeVersionIdentity
}

func slotOf(row storage.RowVersion) privateSlot { return privateSlot{row.Row, writeIdentity(row)} }

// privateUniqueRows indexes one private row vector.
type privateUniqueRows struct {
	// rows is the vector synchronised last. Holding it keeps its array's
	// address from being reused.
	rows  []storage.RowVersion
	slots []privateSlot
	// lineage maps each version a row is or replaced to its slot. Entries of
	// rows that are gone stay, so a lookup is confirmed against the row.
	lineage map[writeVersionIdentity]int
	indexes []*privateUniqueIndex
}

// privateUniqueIndex is the keys of one unique index. Keys depend only on the
// row and these two descriptors.
type privateUniqueIndex struct {
	index, parent *catalog.Relation
	slots         index.UniqueKeySlots
	stale         []int // slots whose row changed since their key was computed
}

// sync follows rows. Appending to the same array is the common case and costs
// only the new rows; otherwise every slot is compared by version identity,
// which costs no more than the vector copy that caused it.
func (s *privateUniqueRows) sync(rows []storage.RowVersion) {
	n, previous := len(rows), len(s.slots)
	common := min(n, previous)
	if common != 0 && (&rows[0] != &s.rows[0] || slotOf(rows[common-1]) != s.slots[common-1]) {
		for i := range common {
			if slot := slotOf(rows[i]); slot != s.slots[i] {
				s.slots[i] = slot
				s.record(rows[i], i)
				for _, keys := range s.indexes {
					if i < keys.slots.Len() {
						keys.slots.Set(i, index.UniqueSlotKey{})
						keys.stale = append(keys.stale, i)
					}
				}
			}
		}
	}
	if n < previous {
		s.slots = s.slots[:n]
		for _, keys := range s.indexes {
			keys.slots.Truncate(n)
		}
	}
	for i := previous; i < n; i++ {
		s.slots = append(s.slots, slotOf(rows[i]))
		s.record(rows[i], i)
	}
	s.rows = rows
}

// record maps row's version and its predecessors to slot. The walk stops at a
// predecessor already mapped there: the rest of its history is too, so a row
// updated many times does not cost its history each time.
func (s *privateUniqueRows) record(row storage.RowVersion, slot int) {
	if s.lineage == nil {
		s.lineage = make(map[writeVersionIdentity]int)
	}
	s.lineage[writeIdentity(row)] = slot
	based := row.Base == 0
	for prior := row.PrivateHistory; prior != nil; prior = prior.Next {
		identity := writeIdentity(prior.Version)
		if at, ok := s.lineage[identity]; ok && at == slot {
			return
		}
		s.lineage[identity] = slot
		based = based || identity.Version == row.Base
	}
	if !based {
		s.lineage[writeVersionIdentity{Version: row.Base}] = slot
	}
}

// replaces reports whether a row is target or its successor.
func (s *privateUniqueRows) replaces(target storage.RowVersion) bool {
	slot, ok := s.lineage[writeIdentity(target)]
	return ok && slot < len(s.rows) && s.rows[slot].Replaces(target)
}

// StagedSlot is the slot of row among private's staged rows of the relation at
// a. It is false for a row that is not staged or that was replaced there.
func (k *PrivateUniqueKeys) StagedSlot(a ids.ObjectAddress, private PrivateRows, row storage.RowVersion) (int, bool) {
	if len(private.Staged) == 0 {
		return 0, false
	}
	return k.synchronise(a, private).staged.slot(row)
}

// slot is the slot that holds row itself, not a successor.
func (s *privateUniqueRows) slot(row storage.RowVersion) (int, bool) {
	identity := writeIdentity(row)
	slot, ok := s.lineage[identity]
	return slot, ok && slot < len(s.rows) && writeIdentity(s.rows[slot]) == identity
}

// index is the keys of descriptor over the synchronised rows, computing with
// key those not known yet. A row whose key fails stays a candidate of every
// probe, which meets the failure again if the row is live. Cancellation is
// returned at once.
func (s *privateUniqueRows) index(
	ctx context.Context,
	descriptor, parent *catalog.Relation,
	key func(storage.RowVersion) (index.UniqueSlotKey, error),
) (*index.UniqueKeySlots, error) {
	at := slices.IndexFunc(s.indexes, func(keys *privateUniqueIndex) bool { return keys.index.Address() == descriptor.Address() })
	if at < 0 {
		at, s.indexes = len(s.indexes), append(s.indexes, nil)
	}
	keys := s.indexes[at]
	if keys == nil || keys.index != descriptor || keys.parent != parent {
		keys = &privateUniqueIndex{index: descriptor, parent: parent}
		s.indexes[at] = keys
	}
	compute := func(slot int) (index.UniqueSlotKey, error) {
		next, err := key(s.rows[slot])
		if err != nil {
			if cancelled := ctx.Err(); cancelled != nil {
				return index.UniqueSlotKey{}, cancelled
			}
			return index.UniqueSlotKey{Kind: index.UnkeyedSlot}, nil
		}
		return next, nil
	}
	for n := len(keys.stale); n != 0; n-- {
		if slot := keys.stale[n-1]; slot < keys.slots.Len() {
			next, err := compute(slot)
			if err != nil {
				return nil, err
			}
			keys.slots.Set(slot, next)
		}
		keys.stale = keys.stale[:n-1]
	}
	for slot := keys.slots.Len(); slot < len(s.rows); slot++ {
		next, err := compute(slot)
		if err != nil {
			return nil, err
		}
		keys.slots.Add(next)
	}
	return &keys.slots, nil
}
