package core

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/sqltype"
)

func (h *statementHost) EnterIndexSupportCallback(callback catalog.IndexRoutineCallback) (sqltype.RoutineBodyToken, error) {
	s := h.scope()
	if err := s.Active(); err != nil {
		return sqltype.RoutineBodyToken{}, err
	}
	return s.enterSepgsqlBody(func(read catalog.Read) (*catalog.Procedure, error) {
		if err := callback.Validate(read); err != nil {
			return nil, err
		}
		current, _ := read.Procedure(callback.Reference.Address)
		return current, nil
	}, nil)
}
