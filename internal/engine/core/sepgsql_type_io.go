package core

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// validateTypeIOCallback proves the selected original type/helper association
// against its captured read, then the same generation/current helper against the
// actual operation. A numeric type/procedure OID is never a codec capability.
func validateTypeIOCallback(view catalog.Read, callback catalog.TypeIOCallback) error {
	if callback.Type == nil ||
		callback.Helper == nil ||
		callback.Read.CatalogOwner() != view.CatalogOwner() ||
		callback.Read.Domain() != view.Domain() ||
		callback.Read.Epoch() != view.Epoch() {
		return ids.ErrCatalogReplaced
	}
	original, err := catalog.CaptureTypeIO(callback.Read, callback.Type.SQLType, callback.Direction)
	if err != nil {
		return err
	}
	if original.Type != callback.Type || original.Helper != callback.Helper {
		return fmt.Errorf("stuntgres: foreign installed type I/O callback")
	}
	current, err := catalog.CaptureTypeIO(view, callback.Type.SQLType, callback.Direction)
	if err != nil {
		return err
	}
	if current.Type != callback.Type || current.Helper != callback.Helper {
		return ids.ErrCatalogReplaced
	}
	return nil
}

// EnterTypeIOCallback is a direct fmgr callback, without a fictional SQL EXECUTE
// check. The real kernel executes only after Mu is released and its lexical
// token is left by the immediate codec owner on success or error.
func (h *statementHost) EnterTypeIOCallback(callback catalog.TypeIOCallback) (sqltype.RoutineBodyToken, error) {
	s := h.scope()
	if err := s.Active(); err != nil {
		return sqltype.RoutineBodyToken{}, err
	}
	return s.enterSepgsqlBody(func(read catalog.Read) (*catalog.Procedure, error) {
		if err := validateTypeIOCallback(read, callback); err != nil {
			return nil, err
		}
		return callback.Helper, nil
	}, nil)
}
