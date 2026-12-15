package core

import (
	"fmt"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

func (h *statementHost) EnterEncodingConversionCallback(callback catalog.EncodingConversionCallback) (sqltype.RoutineBodyToken, error) {
	s := h.scope()
	if err := s.Active(); err != nil {
		return sqltype.RoutineBodyToken{}, err
	}
	return s.enterSepgsqlBody(func(read catalog.Read) (*catalog.Procedure, error) {
		return currentConversionHelper(read, callback)
	}, nil)
}

func currentConversionHelper(read catalog.Read, callback catalog.EncodingConversionCallback) (*catalog.Procedure, error) {
	if callback.Helper == nil ||
		callback.Conversion == nil ||
		callback.Ref.Domain() != read.Domain() ||
		callback.Ref.Epoch != read.Epoch() ||
		callback.Ref.Address != callback.Helper.Address() {
		return nil, ids.ErrCatalogReplaced
	}
	current, ok := read.Conversion(callback.Conversion.Address())
	if !ok ||
		current != callback.Conversion ||
		current.Handler != callback.Helper.Address() ||
		current.Source != callback.Conversion.Source ||
		current.Destination != callback.Conversion.Destination {
		return nil, ids.ErrCatalogReplaced
	}
	helper, ok := read.Procedure(current.Handler)
	if !ok ||
		helper != callback.Helper ||
		helper.Conversion != callback.Helper.Conversion ||
		helper.Signature != catalog.ConversionSignature ||
		helper.Result != 23 {
		return nil, fmt.Errorf("stuntgres: stale encoding conversion callback")
	}
	return helper, nil
}
