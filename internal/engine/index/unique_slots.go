package index

import "iter"

// UniqueSlotKind says which probes must look at a row slot.
type UniqueSlotKind uint8

const (
	// NonMemberSlot holds a row outside the index; no probe looks at it.
	NonMemberSlot UniqueSlotKind = iota
	// KeyedSlot holds a row whose key has the slot's hash.
	KeyedSlot
	// UnkeyedSlot holds a row whose key could not be computed, so every
	// probe has to look at it and meet the failure again.
	UnkeyedSlot
)

// UniqueSlotKey is what one row slot contributes to a unique-key index.
type UniqueSlotKey struct {
	Hash uint64
	Kind UniqueSlotKind
}

// UniqueKeySlots maps unique-key hashes to the slots of an append-mostly row
// vector. Hashes only select candidates: the bound index's comparison decides
// equality. The zero value is empty.
type UniqueKeySlots struct {
	heads   map[uint64]int32 // first slot of each hash chain, one-based
	unkeyed int32            // first unkeyed slot, one-based
	slots   []uniqueSlot
}

// uniqueSlot links the slots of one chain; links are one-based, zero ends.
type uniqueSlot struct {
	key        UniqueSlotKey
	next, prev int32
}

// Len is the number of slots.
func (s *UniqueKeySlots) Len() int { return len(s.slots) }

// Add appends the next slot.
func (s *UniqueKeySlots) Add(key UniqueSlotKey) {
	s.slots = append(s.slots, uniqueSlot{key: key})
	s.link(len(s.slots) - 1)
}

// Set replaces the key of an existing slot.
func (s *UniqueKeySlots) Set(slot int, key UniqueSlotKey) {
	if s.slots[slot].key == key {
		return
	}
	s.unlink(slot)
	s.slots[slot] = uniqueSlot{key: key}
	s.link(slot)
}

// Truncate drops the slots from n on.
func (s *UniqueKeySlots) Truncate(n int) {
	for slot := len(s.slots) - 1; slot >= n; slot-- {
		s.unlink(slot)
	}
	s.slots = s.slots[:min(n, len(s.slots))]
}

// Candidates are the slots whose row may have a key with hash, in no
// particular order. s must not change while they are visited.
func (s *UniqueKeySlots) Candidates(hash uint64) iter.Seq[int] {
	return func(yield func(int) bool) {
		for _, link := range [2]int32{s.heads[hash], s.unkeyed} {
			for ; link != 0; link = s.slots[link-1].next {
				if !yield(int(link - 1)) {
					return
				}
			}
		}
	}
}

// link puts an unlinked slot at the front of its chain.
func (s *UniqueKeySlots) link(slot int) {
	entry := &s.slots[slot]
	var head int32
	switch entry.key.Kind {
	case NonMemberSlot:
		return
	case UnkeyedSlot:
		head, s.unkeyed = s.unkeyed, int32(slot+1)
	default:
		if s.heads == nil {
			s.heads = make(map[uint64]int32)
		}
		head, s.heads[entry.key.Hash] = s.heads[entry.key.Hash], int32(slot+1)
	}
	entry.next = head
	if head != 0 {
		s.slots[head-1].prev = int32(slot + 1)
	}
}

// unlink takes a slot out of its chain.
func (s *UniqueKeySlots) unlink(slot int) {
	entry := &s.slots[slot]
	if entry.key.Kind == NonMemberSlot {
		return
	}
	if entry.next != 0 {
		s.slots[entry.next-1].prev = entry.prev
	}
	switch {
	case entry.prev != 0:
		s.slots[entry.prev-1].next = entry.next
	case entry.key.Kind == UnkeyedSlot:
		s.unkeyed = entry.next
	case entry.next == 0:
		delete(s.heads, entry.key.Hash)
	default:
		s.heads[entry.key.Hash] = entry.next
	}
	entry.next, entry.prev = 0, 0
}
