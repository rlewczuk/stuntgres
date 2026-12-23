package index

import (
	"math/rand/v2"
	"slices"
	"testing"
)

// The model is a plain slice of slot keys, searched linearly.
func TestUniqueKeySlots(t *testing.T) {
	var slots UniqueKeySlots
	var model []UniqueSlotKey
	random := rand.New(rand.NewPCG(1, 2))
	key := func() UniqueSlotKey {
		switch random.IntN(8) {
		case 0:
			return UniqueSlotKey{}
		case 1:
			return UniqueSlotKey{Kind: UnkeyedSlot}
		default:
			return UniqueSlotKey{Kind: KeyedSlot, Hash: uint64(random.IntN(5))}
		}
	}
	for step := range 5000 {
		switch op := random.IntN(10); {
		case op < 6 || len(model) == 0:
			next := key()
			slots.Add(next)
			model = append(model, next)
		case op < 9:
			at, next := random.IntN(len(model)), key()
			slots.Set(at, next)
			model[at] = next
		default:
			n := random.IntN(len(model) + 1)
			slots.Truncate(n)
			model = model[:n]
		}
		if slots.Len() != len(model) {
			t.Fatalf("step %d: length %d, want %d", step, slots.Len(), len(model))
		}
		for hash := range uint64(6) {
			var want []int
			for slot, k := range model {
				if k.Kind == UnkeyedSlot || k.Kind == KeyedSlot && k.Hash == hash {
					want = append(want, slot)
				}
			}
			got := slices.Sorted(slots.Candidates(hash))
			if !slices.Equal(got, want) {
				t.Fatalf("step %d: candidates of %d are %v, want %v", step, hash, got, want)
			}
		}
	}
}
