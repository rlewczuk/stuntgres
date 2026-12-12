package index

import "stuntgres/internal/engine/storage"

// BrinIncarnation is the maintenance authority of a private produced storage
// incarnation. Engine.mu owns the pointer and generation. Savepoint clones share
// this cell, not heap rows, so undo cannot undo completed physical maintenance.
// The immutable baseline slot vector is fixed by RootCandidate's storage fence.
type BrinIncarnation struct {
	Root       *storage.IndexRoot
	Generation uint64
}

func (c RootCandidate) EffectiveRoot() *storage.IndexRoot {
	if c.Maintenance != nil {
		return c.Maintenance.Root
	}
	return c.Root
}

// OwnBrinIncarnation is called only when retaining an actual produced build.
func (c *RootCandidate) OwnBrinIncarnation() {
	if c.Root != nil && c.Root.Brin != nil && c.Maintenance == nil {
		c.Maintenance = &BrinIncarnation{Root: c.Root}
	}
}
