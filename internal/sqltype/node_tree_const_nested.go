package sqltype

import "fmt"

func releaseAlignment(d *Descriptor) int {
	switch d.AttributeFacts().Alignment {
	case "s":
		return 2
	case "i":
		return 4
	case "d":
		return 8
	default:
		return 1
	}
}

func (w *releaseDatumWriter) array(v Value) error {
	d := v.typ.BaseType()
	if v.arrayPayload() == nil || d.element == nil {
		return fmt.Errorf("invalid PostgreSQL array Const")
	}
	origin := w.at - 4
	dims, values := v.arrayPayload().dimensions, v.arrayPayload().elements
	nulls := false
	for _, value := range values {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		if value.typ != d.element {
			return fmt.Errorf("foreign PostgreSQL array element")
		}
		nulls = nulls || value.null
	}
	if err := w.word(4, uint64(len(dims))); err != nil {
		return err
	}
	offset, err := w.reserve(4)
	if err != nil {
		return err
	}
	if err := w.word(4, uint64(d.element.id)); err != nil {
		return err
	}
	for _, dim := range dims {
		if err := w.word(4, uint64(dim.Length)); err != nil {
			return err
		}
	}
	for _, dim := range dims {
		if err := w.word(4, uint64(dim.Lower)); err != nil {
			return err
		}
	}
	if nulls {
		bitmap, err := w.reserve((len(values) + 7) / 8)
		if err != nil {
			return err
		}
		if w.data != nil {
			for i, value := range values {
				if !value.null {
					w.data[bitmap+i/8] |= 1 << uint(i%8)
				}
			}
		}
	}
	if err := w.align(origin, 8); err != nil {
		return err
	}
	if nulls {
		w.patch32(offset, uint32(w.at-origin))
	}
	for _, value := range values {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		if value.null {
			continue
		}
		if err := w.fullDatum(value); err != nil {
			return err
		}
		// ArrayCastAndSet aligns occupied length after every non-NULL element,
		// including the last; this is not MCV's dictionary convention.
		if err := w.align(origin, releaseAlignment(d.element)); err != nil {
			return err
		}
	}
	return nil
}

// packedMember is heap/range internal varlena packing, not Const's top-level
// four-byte-header form. Packing eligibility comes from the member descriptor.
func (w *releaseDatumWriter) packedMember(origin int, v Value) error {
	facts := v.typ.AttributeFacts()
	if facts.Length == -1 && facts.Storage != "p" {
		measure := releaseDatumWriter{nativeDatumWriter: nativeDatumWriter{ctx: w.ctx}}
		if err := measure.datum(v); err != nil {
			return err
		}
		if measure.at+1 <= 127 {
			if err := w.word(1, uint64((measure.at+1)<<1|1)); err != nil {
				return err
			}
			return w.datum(v)
		}
	}
	if err := w.align(origin, releaseAlignment(v.typ)); err != nil {
		return err
	}
	return w.fullDatum(v)
}

func (w *releaseDatumWriter) composite(v Value) error {
	d := v.typ.BaseType()
	if v.compositePayload() == nil || len(v.compositePayload().fields) != len(d.composite.members) {
		return fmt.Errorf("invalid PostgreSQL composite Const")
	}
	origin := w.at - 4
	natts := int32(0)
	nulls, varwidth := false, false
	for i, member := range d.composite.members {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		natts = max(natts, member.Attribute)
		if v.compositePayload().fields[i].typ != member.Usage.Type {
			return fmt.Errorf("foreign PostgreSQL composite field")
		}
		nulls = nulls || v.compositePayload().fields[i].null
		varwidth = varwidth || !v.compositePayload().fields[i].null && member.Usage.Type.AttributeFacts().Length < 0
	}
	// Gaps are retained dropped attributes and therefore NULL bitmap members.
	nulls = nulls || int(natts) != len(d.composite.members)
	if natts > 1664 {
		return fmt.Errorf("invalid PostgreSQL composite attribute count")
	}
	if err := w.word(4, 0xffffffff); err != nil {
		return err
	} // datum_typmod
	if err := w.word(4, uint64(d.id)); err != nil {
		return err
	}
	if err := w.word(4, 0xffffffff); err != nil {
		return err
	} // invalid block
	if err := w.word(2, 0); err != nil {
		return err
	} // invalid offset
	if err := w.word(2, uint64(natts)); err != nil {
		return err
	}
	infomask := uint64(0)
	if nulls {
		infomask |= 1
	}
	if varwidth {
		infomask |= 2
	}
	if err := w.word(2, infomask); err != nil {
		return err
	}
	hoff, err := w.reserve(1)
	if err != nil {
		return err
	}
	if nulls {
		bitmap, err := w.reserve((int(natts) + 7) / 8)
		if err != nil {
			return err
		}
		if w.data != nil {
			for i, member := range d.composite.members {
				if !v.compositePayload().fields[i].null {
					n := int(member.Attribute) - 1
					w.data[bitmap+n/8] |= 1 << uint(n%8)
				}
			}
		}
	}
	if err := w.align(origin, 8); err != nil {
		return err
	}
	if w.data != nil {
		w.data[hoff] = byte(w.at - origin)
	}
	for _, field := range v.compositePayload().fields {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		if field.null {
			continue
		}
		if err := w.packedMember(origin, field); err != nil {
			return err
		}
	}
	return nil
}

func (w *releaseDatumWriter) rangeBounds(v Value, origin int) error {
	bounds, err := v.RangeBounds()
	if err != nil {
		return err
	}
	if bounds.Empty {
		return nil
	}
	if !bounds.LowerUnbounded {
		if err := w.packedMember(origin, bounds.Lower); err != nil {
			return err
		}
	}
	if !bounds.UpperUnbounded {
		if err := w.packedMember(origin, bounds.Upper); err != nil {
			return err
		}
	}
	return nil
}
func (w *releaseDatumWriter) rangeValue(v Value) error {
	origin := w.at - 4
	if err := w.word(4, uint64(v.typ.BaseType().id)); err != nil {
		return err
	}
	if err := w.rangeBounds(v, origin); err != nil {
		return err
	}
	return w.word(1, uint64(v.rangeDatum.flags))
}
func (w *releaseDatumWriter) multirangeValue(v Value) error {
	if v.multirangePayload() == nil {
		return fmt.Errorf("invalid PostgreSQL multirange Const")
	}
	d := v.typ.BaseType()
	origin := w.at - 4
	n := len(v.multirangePayload().members)
	if err := w.word(4, uint64(d.id)); err != nil {
		return err
	}
	if err := w.word(4, uint64(n)); err != nil {
		return err
	}
	items, err := w.reserve(max(n-1, 0) * 4)
	if err != nil {
		return err
	}
	for _, member := range v.multirangePayload().members {
		if err := w.word(1, uint64(member.flags)); err != nil {
			return err
		}
	}
	alignment := releaseAlignment(d.multirangeRange.rangeSubtype)
	if err := w.align(origin, alignment); err != nil {
		return err
	}
	begin, previous := w.at, 0
	for i := range n {
		if i > 0 {
			offset := w.at - begin
			item := uint32(offset - previous)
			if i%4 == 0 {
				item = uint32(offset) | 0x80000000
			}
			w.patch32(items+(i-1)*4, item)
			previous = offset
		}
		// Bound offsets are relative to each original range's eight-byte
		// header. The destination block starts at subtype alignment.
		start := w.at
		if err := w.rangeBounds(v.MultirangeMember(i), start-8); err != nil {
			return err
		}
		if err := w.align(start, alignment); err != nil {
			return err
		}
	}
	return nil
}
func (w *releaseDatumWriter) ltree(v Value) error {
	if v.ltreePayload() == nil {
		return fmt.Errorf("invalid PostgreSQL ltree Const")
	}
	origin := w.at - 4
	if err := w.word(2, uint64(len(v.ltreePayload().labels))); err != nil {
		return err
	}
	if err := w.align(origin, 8); err != nil {
		return err
	}
	for _, span := range v.ltreePayload().labels {
		if err := w.word(2, uint64(span.end-span.start)); err != nil {
			return err
		}
		if err := w.text(v.ltreePayload().text[span.start:span.end]); err != nil {
			return err
		}
		if err := w.align(origin, 8); err != nil {
			return err
		}
	}
	return nil
}
