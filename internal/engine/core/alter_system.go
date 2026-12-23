package core

import "stuntgres/internal/sqlstate"

func (s *StatementScope) executeAlterSystem() (Result, error) {
	if err := s.PreventInTransactionBlock("ALTER SYSTEM"); err != nil {
		return Result{}, err
	}
	return Result{}, sqlstate.New("0A000", "ALTER SYSTEM is not allowed in this environment")
}
