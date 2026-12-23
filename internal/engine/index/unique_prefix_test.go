package index

import (
	"slices"
	"testing"

	"stuntgres/internal/sqltype"
)

// Keys of accepted rows follow the batch through every way it can change.
func TestUniquePrefixFollowsBatch(t *testing.T) {
	var integer *sqltype.Descriptor
	for _, d := range sqltype.Builtins() {
		if d.ID() == sqltype.Int4 {
			integer = d
		}
	}
	row := func(n int64) []sqltype.Value {
		value, err := sqltype.Integer(integer, n)
		if err != nil {
			t.Fatal(err)
		}
		return []sqltype.Value{value}
	}
	// find returns the rows of batch with key n, and how many keys the probe
	// had to compute.
	find := func(batch WriteBatch, n uint64) (rows []int, computed int) {
		slots, err := batch.uniqueKeys().sync(nil, nil, batch.Values, func(i int) (UniqueSlotKey, error) {
			computed++
			key, err := batch.Values[i][0].Integer()
			return UniqueSlotKey{Kind: KeyedSlot, Hash: uint64(key)}, err
		})
		if err != nil {
			t.Fatal(err)
		}
		return slices.Sorted(slots.Candidates(n)), computed
	}
	// check returns how many keys the probe computed: part of the contract
	// only where nothing or one row was added.
	check := func(step string, batch WriteBatch, n uint64, rows ...int) int {
		t.Helper()
		got, computed := find(batch, n)
		if !slices.Equal(got, rows) {
			t.Fatalf("%s: rows %v, want %v", step, got, rows)
		}
		return computed
	}
	costs := func(step string, computed, want int) {
		t.Helper()
		if computed != want {
			t.Fatalf("%s: computed %d keys, want %d", step, computed, want)
		}
	}
	var batch WriteBatch
	for i := range int64(4) {
		batch.Append(WriteCandidate{Values: row(i)})
	}
	check("first probe", batch, 2, 2)
	costs("unchanged", check("unchanged", batch, 2, 2), 0)
	batch.Append(WriteCandidate{Values: row(2)})
	costs("append", check("append", batch, 2, 2, 4), 1)
	batch.Set(3, WriteCandidate{Values: row(2)})
	check("set", batch, 2, 2, 3, 4)
	check("shorter prefix", batch.Prefix(3), 2, 2)
	check("whole batch again", batch, 2, 2, 3, 4)
	// A copy that diverged in its own array shares the keys.
	copied := batch.Prefix(3)
	copied.Values = slices.Clone(copied.Values)
	copied.Append(WriteCandidate{Values: row(9)})
	check("diverged copy", copied, 9, 3)
	check("original after the copy", batch, 2, 2, 3, 4)
	batch.Append(WriteCandidate{Values: row(7)})
	costs("append after the copy", check("append after the copy", batch, 7, 5), 1)
	check("later slice", batch.Slice(1, 6), 7, 4)
	batch.Values = slices.Delete(batch.Values, 0, 1)
	batch.DiscardUniqueKeys()
	check("spliced", batch, 7, 4)
}
