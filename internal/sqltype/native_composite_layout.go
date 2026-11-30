package sqltype

import "strings"

// NativeCompositeAttribute includes retained tombstone storage facts. Output is
// a live composite member index, or -1 for an omitted dropped physical slot.
type NativeCompositeAttribute struct {
	Usage  Usage
	Facts  PostgreSQLAttributeFacts
	Output int
}
type NativeCompositeLayout struct{ attributes []NativeCompositeAttribute }

// OwnedNativeCompositeLayout consumes attributes; no mutable aliases may remain.
func OwnedNativeCompositeLayout(attributes []NativeCompositeAttribute) NativeCompositeLayout {
	return NativeCompositeLayout{attributes: attributes}
}
func (l NativeCompositeLayout) Len() int                                 { return len(l.attributes) }
func (l NativeCompositeLayout) Attribute(i int) NativeCompositeAttribute { return l.attributes[i] }

// Dropped tuple attributes still occupy their original physical slots. Skipping
// uses retained attlen/align only: never decode, detoast, resolve a deleted type,
// or emit a type-output warning for an omitted field.
func nativeSkipDatum(raw string, at, bias int, facts PostgreSQLAttributeFacts) (int, error) {
	at, err := nativeDatumPosition(raw, at, bias, facts)
	if err != nil {
		return at, err
	}
	size := int(facts.Length)
	switch facts.Length {
	case -1:
		if at == len(raw) {
			return at, nativeLayoutError()
		}
		if raw[at]&1 != 0 {
			size = int(raw[at] >> 1)
			if size == 0 {
				if at > len(raw)-2 {
					return at, nativeLayoutError()
				}
				switch raw[at+1] {
				case 1, 2, 3:
					size = 10
				case 18:
					size = 18
				default:
					return at, nativeLayoutError()
				}
			}
		} else {
			if at > len(raw)-4 {
				return at, nativeLayoutError()
			}
			size = int(native32(raw[at:]) >> 2)
			if size < 4 {
				return at, nativeLayoutError()
			}
		}
	case -2:
		end := strings.IndexByte(raw[at:], 0)
		if end < 0 {
			return at, nativeLayoutError()
		}
		size = end + 1
	}
	if size < 1 || size > len(raw)-at {
		return at, nativeLayoutError()
	}
	return at + size, nil
}
