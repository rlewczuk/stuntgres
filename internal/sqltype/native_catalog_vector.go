package sqltype

import (
	"context"

	"stuntgres/internal/sqlstate"
)

// Vector output validates its array-compatible shape and embedded element
// identity, then uses fixed dim1/values fields rather than array_out.
func nativeCatalogVector(ctx context.Context, d *Descriptor, p string) (Value, error) {
	if len(p) < 20 {
		return Value{}, nativeLayoutError()
	}
	if native32(p) != 1 || native32(p[4:]) != 0 || ID(native32(p[8:])) != d.element.ID() {
		return Value{}, sqlstate.New("42804", "array is not a valid "+d.Name())
	}
	count := int(int32(native32(p[12:])))
	width := 2
	if d.ID() == OidVector {
		width = 4
	}
	if count < 0 || count > (len(p)-20)/width {
		return Value{}, nativeLayoutError()
	}
	values := make([]Value, count)
	for i := range values {
		if err := ctx.Err(); err != nil {
			return Value{}, err
		}
		if width == 2 {
			values[i] = Value{typ: d.element, integer: int64(int16(native16(p[20+i*2:])))}
		} else {
			values[i] = Value{typ: d.element, oid: native32(p[20+i*4:])}
		}
	}
	return OwnedCatalogVectorValue(d, values)
}
