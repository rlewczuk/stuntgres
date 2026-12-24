package dml

import (
	"context"
	"math/rand/v2"
	"slices"
	"testing"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/storage"
)

// privateRowsModel changes a private row vector the way the engine does:
// appends extend the array in place, replacements merge into a copy, and a
// rollback returns to an earlier header, whose tail later appends overwrite.
type privateRowsModel struct {
	random  *rand.Rand
	rows    []storage.RowVersion
	marks   [][]storage.RowVersion
	targets []storage.RowVersion // every version there ever was
	next    uint64
}

func (m *privateRowsModel) version(row ids.RowID) storage.RowVersion {
	m.next++
	next := storage.RowVersion{Row: row, Version: ids.VersionID(m.next)}
	m.targets = append(m.targets, next)
	return next
}

func (m *privateRowsModel) successor(old storage.RowVersion) storage.RowVersion {
	next := m.version(old.Row)
	next.Base, next.PrivateHistory = old.Base, storage.RetainHeapPredecessor(old)
	return next
}

func (m *privateRowsModel) step() {
	switch op := m.random.IntN(14); {
	case op < 4:
		m.rows = append(m.rows, m.version(ids.RowID(m.next+1)))
	case op < 6:
		// The successor of a committed row, unless one is there already.
		row := ids.RowID(1000 + m.random.IntN(6))
		committed := storage.RowVersion{Row: row, Version: ids.VersionID(row)}
		if slices.ContainsFunc(m.rows, func(r storage.RowVersion) bool { return r.Replaces(committed) }) {
			return
		}
		m.targets = append(m.targets, committed)
		next := m.successor(committed)
		next.Base = committed.Version
		if m.random.IntN(3) == 0 {
			next.PrivateHistory = nil // only the committed predecessor is known
		}
		m.rows = append(m.rows, next)
	case op < 9 && len(m.rows) != 0:
		at := m.random.IntN(len(m.rows))
		m.rows = slices.Clone(m.rows)
		m.rows[at] = m.successor(m.rows[at])
	case op < 11:
		m.marks = append(m.marks, m.rows)
	case op < 13 && len(m.marks) != 0:
		at := m.random.IntN(len(m.marks))
		m.rows, m.marks = m.marks[at], m.marks[:at+1]
	case m.random.IntN(8) == 0:
		m.rows, m.marks = nil, nil
	}
}

func TestPrivateUniqueKeysFollowRows(t *testing.T) {
	model := &privateRowsModel{random: rand.New(rand.NewPCG(3, 4)), next: 2000}
	var keys privateUniqueRows
	// Two indexes held at once: they are told apart by address.
	descriptors := []*catalog.Relation{
		{ObjectAddress: ids.ObjectAddress{ObjectID: 1}},
		{ObjectAddress: ids.ObjectAddress{ObjectID: 2}},
	}
	parents := []*catalog.Relation{{}, {}}
	parent := 0
	for step := range 20000 {
		model.step()
		if model.random.IntN(3) != 0 {
			continue
		}
		if model.random.IntN(500) == 0 {
			parent = 1 - parent // the table's definition changed
		}
		keys.sync(model.rows)
		for _, target := range model.targets[max(0, len(model.targets)-60):] {
			want := slices.ContainsFunc(model.rows, func(r storage.RowVersion) bool { return r.Replaces(target) })
			if got := keys.replaces(target); got != want {
				t.Fatalf("step %d: version %d replaced %t, want %t", step, target.Version, got, want)
			}
			at := slices.IndexFunc(model.rows, func(r storage.RowVersion) bool { return r.Version == target.Version })
			if slot, ok := keys.slot(target); ok != (at >= 0) || ok && slot != at {
				t.Fatalf("step %d: version %d in slot %d, %t, want %d", step, target.Version, slot, ok, at)
			}
		}
		// Each index is probed now and then, and hashes differently.
		which := model.random.IntN(len(descriptors))
		hashOf := func(row storage.RowVersion) uint64 { return uint64(row.Version) % uint64(3+2*parent+which) }
		slots, err := keys.index(context.Background(), descriptors[which], parents[parent], func(row storage.RowVersion) (index.UniqueSlotKey, error) {
			return index.UniqueSlotKey{Kind: index.KeyedSlot, Hash: hashOf(row)}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		for hash := range uint64(8) {
			var want []int
			for slot, row := range model.rows {
				if hashOf(row) == hash {
					want = append(want, slot)
				}
			}
			if got := slices.Sorted(slots.Candidates(hash)); !slices.Equal(got, want) {
				t.Fatalf("step %d: index %d candidates of %d are %v, want %v", step, which, hash, got, want)
			}
		}
	}
}

// Only a row that the statement itself staged has a slot, and only as long as
// it is the version staged there.
func TestPrivateUniqueKeysStagedSlot(t *testing.T) {
	address := ids.ObjectAddress{ObjectID: 1}
	keys := NewPrivateUniqueKeys(ids.TxRef{})
	check := func(step string, private PrivateRows, row storage.RowVersion, want int) {
		t.Helper()
		slot, ok := keys.StagedSlot(address, private, row)
		if ok != (want >= 0) || ok && slot != want {
			t.Fatalf("%s: slot %d, %t, want %d", step, slot, ok, want)
		}
	}
	own := storage.RowVersion{Row: 1, Version: 1}
	first, second := storage.RowVersion{Row: 2, Version: 2}, storage.RowVersion{Row: 3, Version: 3}
	check("own row, nothing staged", PrivateRows{Own: []storage.RowVersion{own}}, own, -1)
	private := PrivateRows{Own: []storage.RowVersion{own}, Staged: []storage.RowVersion{first, second}}
	check("own row", private, own, -1)
	check("staged row", private, second, 1)
	successor := storage.RowVersion{Row: 3, Version: 4, PrivateHistory: storage.RetainHeapPredecessor(second)}
	private.Staged = []storage.RowVersion{first, successor}
	check("replaced row", private, second, -1)
	check("its successor", private, successor, 1)
	private.Staged = private.Staged[:1]
	check("row rolled back", private, successor, -1)
	check("row kept by the rollback", private, first, 0)
}

// Synchronising costs only the rows that changed.
func TestPrivateUniqueKeysComputeOnlyChangedRows(t *testing.T) {
	var keys privateUniqueRows
	descriptor, parent := &catalog.Relation{}, &catalog.Relation{}
	probe := func(step string, rows []storage.RowVersion, want int) {
		t.Helper()
		keys.sync(rows)
		computed := 0
		_, err := keys.index(context.Background(), descriptor, parent, func(row storage.RowVersion) (index.UniqueSlotKey, error) {
			computed++
			return index.UniqueSlotKey{Kind: index.KeyedSlot, Hash: uint64(row.Row)}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if computed != want {
			t.Fatalf("%s: computed %d keys, want %d", step, computed, want)
		}
	}
	rows := make([]storage.RowVersion, 3, 8)
	for i := range rows {
		rows[i] = storage.RowVersion{Row: ids.RowID(i + 1), Version: ids.VersionID(i + 1)}
	}
	probe("first probe", rows, len(rows))
	probe("unchanged", rows, 0)
	rows = append(rows, storage.RowVersion{Row: 4, Version: 4})
	probe("append in place", rows, 1)
	replaced := slices.Clone(rows)
	replaced[1] = storage.RowVersion{Row: 2, Version: 5, PrivateHistory: storage.RetainHeapPredecessor(rows[1])}
	probe("one slot replaced", replaced, 1)
	probe("unchanged after the replacement", replaced, 0)
}

// A key that cannot be computed leaves its row a candidate of every probe,
// and cancellation leaves the index usable.
func TestPrivateUniqueKeysFailures(t *testing.T) {
	var keys privateUniqueRows
	keys.sync([]storage.RowVersion{{Row: 1, Version: 1}, {Row: 2, Version: 2}, {Row: 3, Version: 3}})
	descriptor, parent := &catalog.Relation{}, &catalog.Relation{}
	ctx, cancel := context.WithCancel(context.Background())
	keyed := func(row storage.RowVersion) (index.UniqueSlotKey, error) {
		return index.UniqueSlotKey{Kind: index.KeyedSlot, Hash: uint64(row.Row)}, nil
	}
	_, err := keys.index(ctx, descriptor, parent, func(row storage.RowVersion) (index.UniqueSlotKey, error) {
		switch row.Row {
		case 2:
			return index.UniqueSlotKey{}, ids.ErrCatalogReplaced
		case 3:
			cancel()
			return index.UniqueSlotKey{}, ctx.Err()
		}
		return keyed(row)
	})
	if err != context.Canceled {
		t.Fatalf("cancelled: %v", err)
	}
	slots, err := keys.index(context.Background(), descriptor, parent, keyed)
	if err != nil {
		t.Fatal(err)
	}
	if got := slices.Sorted(slots.Candidates(1)); !slices.Equal(got, []int{0, 1}) {
		t.Fatalf("candidates %v", got)
	}
}
