package sqltype

import (
	"context"
	"math"
	"strings"
)

// Native SEG output follows released restore(): signed-char precision is
// clamped to FLT_DIG and unknown markers are ignored. Pinned 18.6 spells
// floating specials NaN/Infinity, independently of the moving source aid.
// Input/logical SegValue validation is deliberately not relaxed.
func nativeSegOutput(ctx context.Context, s SegDatum) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var out strings.Builder
	marker := func(m byte) {
		if m == '<' || m == '>' || m == '~' {
			out.WriteByte(m)
		}
	}
	value := func(word uint32, precision byte) {
		f := float64(math.Float32frombits(word))
		switch {
		case math.IsNaN(f):
			out.WriteString("NaN")
		case math.IsInf(f, 1):
			out.WriteString("Infinity")
		case math.IsInf(f, -1):
			out.WriteString("-Infinity")
		default:
			if int8(precision) <= 0 || precision > 6 {
				precision = 6
			}
			var scratch [64]byte
			out.Write(segRestore(scratch[:0], word, precision))
		}
	}
	marker(s.LowerMarker)
	if math.Float32frombits(s.LowerBits) == math.Float32frombits(s.UpperBits) && s.LowerMarker == s.UpperMarker {
		value(s.LowerBits, s.LowerDigits)
	} else {
		if s.LowerMarker != '-' {
			value(s.LowerBits, s.LowerDigits)
			out.WriteByte(' ')
		}
		out.WriteString("..")
		if s.UpperMarker != '-' {
			out.WriteByte(' ')
			marker(s.UpperMarker)
			value(s.UpperBits, s.UpperDigits)
		}
	}
	return out.String(), nil
}
func nativeISNOutput(d *Descriptor, v Value) (string, error) {
	if d.IsEan13() || d.IsIsbn13() || d.IsIsmn13() || d.IsIssn13() {
		return isnLongOutput(v.integer), nil
	}
	number := v.integer >> 1
	prefix := number / 10000000000
	switch {
	case number/1000000000 == 9790:
		return ismnStoredOutput(v)
	case prefix == 978 || prefix == 979:
		return isbnStoredOutput(v)
	case prefix == 977:
		return issnStoredOutput(v)
	case number < 1000000000000:
		return upcStoredOutput(v)
	default:
		return isnLongOutput(v.integer), nil
	}
}
