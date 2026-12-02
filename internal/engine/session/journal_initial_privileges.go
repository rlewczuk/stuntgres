package session

import "stuntgres/internal/engine/catalog"

// RecordCandidateInitialPrivileges preserves predecessor observations across
// statements, including observed absence and a transaction's own tombstones.
func (c *Journal) RecordCandidateInitialPrivileges(base *catalog.State, candidate *catalog.Candidate) {
	for address, record := range candidate.InitialReads() {
		c.InitialPrivileges.observe(address, record)
	}
	for address, record := range candidate.InitialPrivileges() {
		c.InitialPrivileges.record(address, record, base.InitialPrivilege(address))
		c.InvalidatePrivateRead()
	}
}
