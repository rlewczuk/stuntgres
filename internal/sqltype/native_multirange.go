package sqltype

import (
	"context"
	"fmt"
	"strings"

	"stuntgres/internal/sqlstate"
)

// Multirange INCLUDE uses its own native container, unlike a multirange GiST
// key (which stores one associated range). Items mark absolute or delta member
// starts; flags are separate from native aligned bound spans.
func nativeMultirange(ctx context.Context, d *Descriptor, view nativeDatumView, state nativeDatumState) (Value, error) {
	p := view.allocation
	if len(p) < 8 {
		return Value{}, nativeLayoutError()
	}
	actual, err := nativeLookupType(state, d, ID(native32(p)), false)
	if err != nil {
		return Value{}, err
	}
	d = actual
	if !d.IsMultirange() {
		return Value{}, sqlstate.New("XX000", fmt.Sprintf("type %d is not a multirange type", d.ID()))
	}
	n := int(native32(p[4:]))
	members := []rangeDatum(nil)
	if n == 0 {
		return Value{typ: d, payload: &multirangePayload{members: members}}, nil
	}
	if n > (len(p)-4)/5 {
		return Value{}, nativeLayoutError()
	}
	flagsAt := 8 + 4*(n-1)
	align := 4
	switch d.multirangeRange.rangeSubtype.AttributeFacts().Alignment {
	case "c":
		align = 1
	case "s":
		align = 2
	case "d":
		align = 8
	}
	base := ((flagsAt + n + 4 + align - 1) & -align) - 4
	if base > len(p) {
		return Value{}, nativeLayoutError()
	}
	members = make([]rangeDatum, n)
	offset := 0
	for i := range members {
		if err := ctx.Err(); err != nil {
			return Value{}, err
		}
		if i > 0 {
			item := native32(p[8+(i-1)*4:])
			value := int(item & 0x7fffffff)
			if item&0x80000000 != 0 {
				offset = value
			} else {
				if value > len(p)-base-offset {
					return Value{}, nativeLayoutError()
				}
				offset += value
			}
		}
		if offset > len(p)-base {
			return Value{}, nativeLayoutError()
		}
		members[i], err = nativeRangeBounds(ctx, d.multirangeRange, p, base+offset, 4, p[flagsAt+i], state)
		if err != nil {
			return Value{}, err
		}
	}
	return Value{typ: d, payload: &multirangePayload{members: members}}, nil
}
func (w *datumTextWriter) nativeMultirange(d *Descriptor, v Value) error {
	r := d.multirangeRange
	if r.customRange == nil {
		// Built-in bounds cannot contain containers. Keep their direct
		// append path rather than allocate a separate string per member.
		text, err := nativeBuiltinMultirangeOutput(w.ctx, r, v.multirangePayload().members, *w.env)
		if err != nil {
			return err
		}
		w.text(text)
		return w.err
	}
	w.bounded = true
	w.byte('{')
	for i, member := range v.multirangePayload().members {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		if i > 0 {
			w.byte(',')
		}
		if w.err != nil {
			return w.err
		}
		if member.flags&rangeEmpty != 0 {
			w.text("empty")
			continue
		}
		start, child := w.startValue()
		if err := child.nativeRange(r, member); err != nil {
			return err
		}
		if err := w.finishValue(start, &child.size, datumQuote{}); err != nil {
			return err
		}
	}
	w.byte('}')
	return w.err
}

func nativeBuiltinMultirangeOutput(ctx context.Context, r *Descriptor, members []rangeDatum, env OutputEnvironment) (string, error) {
	var out strings.Builder
	out.WriteByte('{')
	for i, member := range members {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if i > 0 {
			out.WriteByte(',')
		}
		if member.flags&rangeEmpty != 0 {
			out.WriteString("empty")
			continue
		}
		r.writeRangeDatum(&out, member, env)
	}
	out.WriteByte('}')
	return out.String(), nil
}
