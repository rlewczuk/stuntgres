package sqltype

import (
	"context"
	"fmt"
)

// HashTextInt4 implements PostgreSQL's strict hashtext(text) kernel for
// admitted deterministic collations, which hash the original text bytes.
func HashTextInt4(ctx context.Context, result *Descriptor, value Value, collation CollationRef, indeterminate bool) (Value, error) {
	if err := ctx.Err(); err != nil {
		return Value{}, err
	}
	if result == nil || result.id != Int4 || value.typ == nil || value.typ.id != Text {
		return Value{}, fmt.Errorf("invalid hashtext types")
	}
	if value.null {
		return Null(result), nil
	}
	if indeterminate {
		return Value{}, indeterminateHashCollation()
	}
	if !collation.Valid() {
		return Value{}, fmt.Errorf("invalid hashing collation")
	}
	// With seed zero the low word is the unextended PostgreSQL hash_bytes.
	hash, err := partitionHashBytes(ctx, value.text, 0)
	if err != nil {
		return Value{}, err
	}
	return Integer(result, int64(int32(hash)))
}
