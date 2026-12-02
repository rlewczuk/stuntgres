package session

// RecordOverlay is a journal's private view of one keyed set of immutable
// catalog records (default ACLs, initial privileges, security labels).
type RecordOverlay[K comparable, V comparable] struct {
	Current   map[K]V // Private records; a nil record is a removal.
	Originals map[K]V // First committed predecessor of each changed key.
	Reads     map[K]V // Committed records read and not changed: commit preconditions.
}
