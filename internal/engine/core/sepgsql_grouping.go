package core

import (
	"fmt"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/sqltype"
)

func (h *statementHost) EnterGroupingCallback(callback catalog.GroupingRoutineCallback) (sqltype.RoutineBodyToken, error) {
	s := h.scope()
	if err := s.Active(); err != nil {
		return sqltype.RoutineBodyToken{}, err
	}
	return s.enterSepgsqlBody(func(read catalog.Read) (*catalog.Procedure, error) {
		if err := callback.Validate(read); err != nil {
			return nil, err
		}
		current, ok := read.Procedure(callback.Reference.Address)
		if !ok || !routine.SameRoutineDeclaration(current, callback.Procedure) {
			return nil, fmt.Errorf("stuntgres: stale selected grouping procedure")
		}
		return current, nil
	}, nil)
}
