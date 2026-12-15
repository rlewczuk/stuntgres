package sqltype

import "context"

// DeferredResolver evaluates one projected field over the input row that its
// projection admitted. It never retains ctx.
type DeferredResolver interface {
	ResolveDeferred(ctx context.Context, row []Value, field int) (Value, error)
}

// DeferredRow is the immutable input shared by every deferred field of one
// projected row. Row must outlive the statement's last read of those fields.
type DeferredRow struct {
	Resolver DeferredResolver
	Row      []Value
	// A payload pointer that no untyped value uses keeps Value's size.
	carrier jsonpathPayload
}

// Deferred returns an untyped execution-private cell for an unevaluated field.
// It is not a SQL datum: a reader must resolve it before any other use, and it
// never enters storage, a grouping, a codec or a finalized result.
func Deferred(row *DeferredRow, field int) Value {
	row.carrier.deferred = row
	return Value{integer: int64(field), payload: &row.carrier}
}

func (v *Value) IsDeferred() bool { return v.typ == nil && v.jsonpathPayload() != nil }

// DeferredRow returns the cell's row and field; row is nil for a SQL datum.
func (v *Value) DeferredRow() (row *DeferredRow, field int) {
	if !v.IsDeferred() {
		return nil, 0
	}
	return v.jsonpathPayload().deferred, int(v.integer)
}

// ResolveDeferred evaluates the cell; a SQL datum is returned unchanged.
func (v *Value) ResolveDeferred(ctx context.Context) (Value, error) {
	row, field := v.DeferredRow()
	if row == nil {
		return *v, nil
	}
	return row.Resolver.ResolveDeferred(ctx, row.Row, field)
}
