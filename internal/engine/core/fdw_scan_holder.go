package core

import "stuntgres/internal/engine/exec"

func (s *StatementScope) ownForeignSource(source *exec.ForeignQuerySource) {
	owner := &s.foreignTables().holder
	if s.foreignTablesOrZero().cursor != nil {
		owner = &s.foreignTables().cursor.foreignHolder
	}
	if *owner == nil {
		*owner = &exec.ForeignScanHolder{}
	}
	(*owner).Add(source)
}

// The caller retains admission but holds no engine/transaction/session mutex.
// A primary operation failure is never replaced by cleanup failure.
func (s *StatementScope) finishForeignHolder(owner *exec.ForeignScanHolder, primary error) error {
	if owner == nil {
		return primary
	}
	if s.ReplacementRead {
		s.Engine().ReplacementMu.RUnlock()
		s.ReplacementRead = false
	}
	cleanup := owner.Finish(s.Op.Context())
	if primary != nil {
		return primary
	}
	return cleanup
}
