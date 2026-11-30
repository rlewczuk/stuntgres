package sqltype

import "strings"

// Native detoast preserves the original page pointer for ordinary four-byte
// uncompressed datums. Some output routines consume header-directed native
// fields outside VARSIZE, while text/numeric output still uses declared length.
// Short/compressed detoast instead creates a declared-sized allocation.
type nativeDatumView struct {
	payload, allocation, packed, full string
	declared                          int
}

func (v nativeDatumView) complete() bool { return v.declared <= len(v.allocation) }
func (v nativeDatumView) lastByte() (byte, error) {
	if !v.complete() {
		return 0, nativeLayoutError()
	}
	if v.declared > 0 {
		return v.allocation[v.declared-1], nil
	}
	if len(v.full) >= 4 {
		return v.full[3], nil
	}
	return 0, nil
}
func (v nativeDatumView) compositeAllocation() string {
	if v.full != "" {
		return v.full
	}
	// A detoasted short/compressed HeapTupleHeader needs its reconstructed native
	// four-byte header, including for source-safe t_hoff values into that header.
	var out strings.Builder
	out.Grow(4 + len(v.allocation))
	word := uint32(4+len(v.payload)) << 2
	for i := range 4 {
		out.WriteByte(byte(word >> uint(8*i)))
	}
	out.WriteString(v.allocation)
	return out.String()
}
func nativeReadSpan(raw string, at int, length int16) (nativeDatumView, int, error) {
	if at < 0 || at >= len(raw) {
		return nativeDatumView{}, at, nativeLayoutError()
	}
	end := at + int(length)
	span := nativeDatumView{}
	if length == -1 {
		if raw[at]&3 == 0 {
			if at > len(raw)-4 {
				return span, at, nativeLayoutError()
			}
			size := int(native32(raw[at:]) >> 2)
			if size < 4 {
				return span, at, nativeLayoutError()
			}
			end = at + size
			span.declared = size - 4
			span.allocation = raw[at+4:]
			span.packed = span.allocation
			span.full = raw[at:]
			n := span.declared
			if n > len(span.allocation) {
				n = len(span.allocation)
			}
			span.payload = span.allocation[:n]
		} else {
			payload, next, err := nativeVarlena(raw, at)
			if err != nil {
				return span, at, err
			}
			end = next
			span = nativeDatumView{payload: payload, allocation: payload, packed: payload, declared: len(payload)}
			if raw[at]&1 != 0 {
				span.packed = raw[at+1:]
			}
		}
	} else {
		if end < at || end > len(raw) {
			return span, at, nativeLayoutError()
		}
		payload := raw[at:end]
		span = nativeDatumView{payload: payload, allocation: payload, packed: payload, declared: len(payload)}
	}
	return span, end, nil
}
