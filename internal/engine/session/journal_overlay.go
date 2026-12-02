package session

import "maps"

// RecordOverlay is a journal's private view of one keyed set of immutable
// catalog records (default ACLs, initial privileges, security labels).
type RecordOverlay[K comparable, V comparable] struct {
	Current   map[K]V // Private records; a nil record is a removal.
	Originals map[K]V // First committed predecessor of each changed key.
	Reads     map[K]V // Committed records read and not changed: commit preconditions.
}

// record makes record the private record of key, first remembering committed,
// the committed record of key, as its original.
func (o *RecordOverlay[K, V]) record(key K, record, committed V) {
	if o.Current == nil {
		o.Current = make(map[K]V)
	}
	if o.Originals == nil {
		o.Originals = make(map[K]V)
	}
	if _, exists := o.Originals[key]; !exists {
		o.Originals[key] = committed
	}
	o.Current[key] = record
}

// observe remembers record as the committed record read for key, unless the
// overlay changed key or already read it.
func (o *RecordOverlay[K, V]) observe(key K, record V) {
	if _, private := o.Current[key]; private {
		return
	}
	if o.Reads == nil {
		o.Reads = make(map[K]V)
	}
	if _, exists := o.Reads[key]; !exists {
		o.Reads[key] = record
	}
}

// clone copies the three maps; the records are immutable and shared.
func (o RecordOverlay[K, V]) clone() RecordOverlay[K, V] {
	return RecordOverlay[K, V]{Current: maps.Clone(o.Current), Originals: maps.Clone(o.Originals), Reads: maps.Clone(o.Reads)}
}

// Unchanged reports whether committed still returns every original and every
// read record of the overlay.
func (o *RecordOverlay[K, V]) Unchanged(committed func(K) V) bool {
	for key, record := range o.Originals {
		if committed(key) != record {
			return false
		}
	}
	for key, record := range o.Reads {
		if committed(key) != record {
			return false
		}
	}
	return true
}
