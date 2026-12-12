package util

import (
	"slices"
	"testing"
)

func TestPersistentMapChangedFrom(t *testing.T) {
	type entry struct{ key, value int }
	check := func(t *testing.T, h hashFunc[int], current, base PersistentMap[int, int]) []entry {
		t.Helper()
		var want, got []entry
		for k, v := range current.All() {
			if old, ok := forcedGet(base, h, k); !ok || v != old {
				want = append(want, entry{k, v})
			}
		}
		for k, v := range current.ChangedFrom(base, func(a, b int) bool { return a == b }) {
			got = append(got, entry{k, v})
		}
		if !slices.Equal(got, want) {
			t.Fatalf("changed entries in current order: got %v, want %v", got, want)
		}
		return want
	}

	t.Run("ordered_shape_changes", func(t *testing.T) {
		h := forcedHashes["low-bits"]
		var base PersistentMap[int, int]
		for _, k := range []int{0, 1, 2, 32, 3} {
			base = forcedSet(base, h, k, k+10)
		}
		// Fragment 0 collapses from a child to an inline entry; fragment 1
		// expands in the opposite direction. Fragment 5 has no old branch.
		current := forcedDelete(base, h, 32)
		current = forcedSet(current, h, 33, 43)
		current = forcedSet(current, h, 5, 15)
		current = forcedSet(current, h, 37, 47)
		current = forcedSet(current, h, 0, 60)
		current = forcedSet(current, h, 2, 62)
		want := check(t, h, current, base)
		check(t, h, base, current)
		check(t, h, forcedDelete(base, h, 32), base)
		check(t, h, current, PersistentMap[int, int]{})
		check(t, h, PersistentMap[int, int]{}, base)

		stopped := false
		for k, v := range current.ChangedFrom(base, func(a, b int) bool {
			if stopped {
				t.Fatal("comparison continued after the consumer stopped")
			}
			return a == b
		}) {
			if first := (entry{k, v}); first != want[0] {
				t.Fatalf("first entry: got %v, want %v", first, want[0])
			}
			stopped = true
			break
		}
		if !stopped {
			t.Fatal("changed first entry was omitted")
		}
	})

	t.Run("collision_and_equivalent_rebuild", func(t *testing.T) {
		h := forcedHashes["constant"]
		var base, rebuilt PersistentMap[int, int]
		for _, k := range []int{3, 5, 2, 6} {
			base = forcedSet(base, h, k, k)
		}
		for _, k := range []int{2, 6, 5, 3} {
			rebuilt = forcedSet(rebuilt, h, k, k)
		}
		check(t, h, rebuilt, base)
		current := forcedDelete(rebuilt, h, 3)
		current = forcedSet(current, h, 6, 60)
		current = forcedSet(current, h, 9, 90)
		current = forcedSet(current, h, 5, 50)
		check(t, h, current, base)
	})

	t.Run("bounded_work", func(t *testing.T) {
		h := forcedHashes["low-bits"]
		// A replacement can visit at most one bitmap node per shift, each
		// holding at most one inline key per fragment. These distinct hashes
		// cannot collide. The large inventory is well above this bound.
		const bound = (pmapCollisionShift / pmapLevelBits) * (pmapLevelMask + 1)
		for _, size := range []int{64, 4096} {
			var base PersistentMap[int, int]
			for k := range size {
				base = forcedSet(base, h, k, k)
			}
			for range base.ChangedFrom(base, func(a, b int) bool {
				t.Fatal("identical root compared a value")
				return a == b
			}) {
				t.Fatal("identical root yielded a changed entry")
			}
			const key = 17
			current := forcedSet(base, h, key, -1)
			comparisons := 0
			var got []entry
			for k, v := range current.ChangedFrom(base, func(a, b int) bool {
				comparisons++
				return a == b
			}) {
				got = append(got, entry{k, v})
			}
			if want := []entry{{key, -1}}; !slices.Equal(got, want) {
				t.Fatalf("size %d: changed entries %v, want %v", size, got, want)
			}
			if comparisons > bound {
				t.Fatalf("size %d: compared %d values, bound %d", size, comparisons, bound)
			}
		}
	})
}
