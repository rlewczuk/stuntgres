package fts

import "context"

// DatumSize follows REL_18_6 ts_type.h via WritePostgresDatum, including the
// four-byte varlena header.
func (v *Vector) DatumSize(ctx context.Context) (int, error) {
	n, err := v.WritePostgresDatum(ctx, nil)
	if err != nil {
		return 0, err
	}
	return 4 + n, nil
}

// DatumSize follows REL_18_6 ts_type.h via WritePostgresDatum, including the
// four-byte varlena header.
func (q *Query) DatumSize(ctx context.Context) (int, error) {
	n, err := q.WritePostgresDatum(ctx, nil)
	if err != nil {
		return 0, err
	}
	return 4 + n, nil
}
