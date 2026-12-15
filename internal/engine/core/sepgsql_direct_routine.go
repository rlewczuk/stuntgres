package core

import (
	"fmt"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/sqltype"
)

// EnterDirectRoutine is for an actual fmgr callback, never ordinary SQL
// expression execution. The callback owner supplies its original selected ref.
func (h *statementHost) EnterDirectRoutine(original *catalog.Procedure, ref ids.ObjectRef) (sqltype.RoutineBodyToken, error) {
	s := h.scope()
	if err := s.Active(); err != nil {
		return sqltype.RoutineBodyToken{}, err
	}
	return s.enterSepgsqlBody(func(read catalog.Read) (*catalog.Procedure, error) {
		return currentDirectRoutine(read, original, ref)
	}, nil)
}

func currentDirectRoutine(read catalog.Read, original *catalog.Procedure, ref ids.ObjectRef) (*catalog.Procedure, error) {
	if original == nil || ref.Address != original.Address() || ref.Domain() != read.Domain() || ref.Epoch != read.Epoch() {
		return nil, ids.ErrCatalogReplaced
	}
	current, ok := read.Procedure(ref.Address)
	if !ok || !routine.SameRoutineDeclaration(current, original) {
		return nil, fmt.Errorf("stuntgres: stale direct routine callback")
	}
	return current, nil
}
