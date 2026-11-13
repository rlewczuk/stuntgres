package core

import "stuntgres/internal/engine/exec"

// Normal explicit/simple disposal transfers only the completed measurement to
// Finish. Publication or late terminal errors can still reject this command;
// neither a transport response nor an early result Close is success authority.
func (s *StatementScope) closeStatementStatsPortal(p *protocolPortal) error {
	frame := p.stmtStats.frame
	auto := p.autoExp.frame
	p.deferAutoExplain = true
	p.deferStatementStats = true
	err := p.close(s.Op.Context())
	p.deferStatementStats = false
	p.deferAutoExplain = false
	if auto != nil && !auto.finished {
		s.autoExp.completions = append(s.autoExp.completions, auto)
	}
	s.captureStatementStatsTerminal(frame)
	if frame != nil && !frame.finished {
		s.stmtStats.completions = append(s.stmtStats.completions, frame)
	}
	return err
}

func (s *StatementScope) closeStatementStatsCursor(c *sqlCursor) error {
	frame := c.stmtStats.frame
	auto := c.autoExp.frame
	c.deferAutoExplain = true
	c.deferStatementStats = true
	err := c.dispose(s.Op.Context())
	c.deferStatementStats = false
	c.deferAutoExplain = false
	if auto != nil && !auto.finished {
		s.autoExp.completions = append(s.autoExp.completions, auto)
	}
	s.captureStatementStatsTerminal(frame)
	if frame != nil && !frame.finished {
		s.stmtStats.completions = append(s.stmtStats.completions, frame)
	}
	return err
}

func (s *StatementScope) closeStatementStatsCursors(cursors []*sqlCursor) error {
	var failure error
	for _, cursor := range cursors {
		alreadyFailed := cursor.Place == exec.CursorFailed
		if err := s.closeStatementStatsCursor(cursor); failure == nil && !alreadyFailed {
			failure = err
		}
	}
	return failure
}
