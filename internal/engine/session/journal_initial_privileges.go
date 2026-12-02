package session

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
)

// RecordCandidateInitialPrivileges preserves predecessor observations across
// statements, including observed absence and a transaction's own tombstones.
func (c *Journal) RecordCandidateInitialPrivileges(base *catalog.State, candidate *catalog.Candidate) {
	for address, record := range candidate.InitialReads() {
		if _, private := c.InitialPrivileges.Current[address]; private {
			continue
		}
		if c.InitialPrivileges.Reads == nil {
			c.InitialPrivileges.Reads = make(map[ids.ObjectAddress]*catalog.InitialPrivilegeRecord)
		}
		if _, exists := c.InitialPrivileges.Reads[address]; !exists {
			c.InitialPrivileges.Reads[address] = record
		}
	}
	for address, record := range candidate.InitialPrivileges() {
		if c.InitialPrivileges.Originals == nil {
			c.InitialPrivileges.Originals = make(map[ids.ObjectAddress]*catalog.InitialPrivilegeRecord)
			c.InitialPrivileges.Current = make(map[ids.ObjectAddress]*catalog.InitialPrivilegeRecord)
		}
		if _, exists := c.InitialPrivileges.Originals[address]; !exists {
			c.InitialPrivileges.Originals[address] = base.InitialPrivilege(address)
		}
		c.InitialPrivileges.Current[address] = record
		c.InvalidatePrivateRead()
	}
}
