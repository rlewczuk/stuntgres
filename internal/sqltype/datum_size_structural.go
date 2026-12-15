package sqltype

import "context"

// Catalog vectors (int2vector, oidvector) always carry a 1-D 24-byte header
// even when empty, followed by tightly packed fixed-width elements.
func catalogVectorDatumSize(ctx context.Context, v Value) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	d := v.typ.BaseType()
	if !v.validCatalogVectorPayload() {
		return 0, nativeLayoutError()
	}
	return 24 + len(v.arrayPayload().elements)*int(d.element.PostgreSQLTypeLength()), nil
}

// Arrays flatten/detoast elements and use nominal alignment, not tuple short
// packing. ARR_OVERHEAD_* includes dimensions, lower bounds and a NULL bitmap.
// construct_md_array aligns occupied length after every non-NULL element.
func arrayDatumSize(ctx context.Context, v Value) (int, error) {
	if v.arrayPayload() == nil {
		return 0, nativeLayoutError()
	}
	n := 16 + 8*len(v.arrayPayload().dimensions)
	nulls := false
	for _, e := range v.arrayPayload().elements {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		nulls = nulls || e.null
	}
	if nulls {
		n += (len(v.arrayPayload().elements) + 7) / 8
	}
	n = datumAlign(n, 8)
	for _, e := range v.arrayPayload().elements {
		if e.null {
			continue
		}
		s, err := flatDatumSize(ctx, e)
		if err != nil {
			return 0, err
		}
		n = datumAlign(n+s, datumAlignment(e.typ))
	}
	return n, ctx.Err()
}

// HeapTupleHeaderData ends at byte 23. Gaps in the stable attribute numbers
// represent dropped attributes and consume NULL bitmap bits, not datum bytes.
func compositeDatumSize(ctx context.Context, v Value) (int, error) {
	if v.compositePayload() == nil {
		return 0, nativeLayoutError()
	}
	d := v.compositePayload().shape
	if d == nil {
		d = v.typ
	}
	d = d.BaseType()
	if d == nil || d.composite == nil || len(v.compositePayload().fields) != len(d.composite.members) {
		return 0, nativeLayoutError()
	}
	members := d.composite.members
	natts, nulls := 0, false
	for i, member := range members {
		nulls = nulls || int(member.Attribute) != i+1 || v.compositePayload().fields[i].null
		natts = max(natts, int(member.Attribute))
	}
	n := 23
	if nulls {
		n += (natts + 7) / 8
	}
	n = datumAlign(n, 8)
	for i, member := range members {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		e := v.compositePayload().fields[i]
		if e.null {
			continue
		}
		packed, err := PackDatum(ctx, e, member.Usage.Type.AttributeFacts().Storage)
		if err != nil {
			return 0, err
		}
		s, err := DatumSize(ctx, packed)
		if err != nil {
			return 0, err
		}
		if packed.representation.form != datumShort {
			n = datumAlign(n, datumAlignment(e.typ))
		}
		n += int(s)
	}
	return n, nil
}

// range_serialize packs eligible varlena bounds to short headers via
// datum_compute_size. Its flags byte is last, with no trailing alignment.
// Multiranges omit OID/header/flags per range.
func rangeDatumSize(ctx context.Context, d *Descriptor, r rangeDatum, n int, flags bool) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if r.flags&rangeEmpty == 0 {
		facts := d.rangeSubtype.AttributeFacts()
		for i, bound := range [2]rangeBound{r.lower, r.upper} {
			unbounded := rangeLowerUnbounded
			if i == 1 {
				unbounded = rangeUpperUnbounded
			}
			if r.flags&unbounded != 0 {
				continue
			}
			var e Value
			if d.customRange != nil {
				if bound.value == nil {
					return 0, nativeLayoutError()
				}
				e = *bound.value
			} else if d.rangeSubtype.id == Numeric {
				e = bound.numericValue(d.rangeSubtype)
			} else {
				e = Value{typ: d.rangeSubtype, integer: bound.magnitude}
			}
			s, err := flatDatumSize(ctx, e)
			if err != nil {
				return 0, err
			}
			if facts.Length == -1 && facts.Storage != "p" && s <= 130 {
				n += s - 3
			} else {
				n = datumAlign(n, datumAlignment(d.rangeSubtype)) + s
			}
		}
	}
	if flags {
		n++
	}
	return n, nil
}

func multirangeDatumSize(ctx context.Context, v Value) (int, error) {
	if v.multirangePayload() == nil {
		return 0, nativeLayoutError()
	}
	d := v.typ.BaseType().multirangeRange
	count := len(v.multirangePayload().members)
	alignment := datumAlignment(d.rangeSubtype)
	n := datumAlign(12+4*max(count-1, 0)+count, alignment)
	for _, r := range v.multirangePayload().members {
		s, err := rangeDatumSize(ctx, d, r, 0, false)
		if err != nil {
			return 0, err
		}
		n += datumAlign(s, alignment)
	}
	return n, ctx.Err()
}

// Released contrib/ltree/ltree.h and contrib/intarray/_int.h layouts. Label
// alignment is part of the format, including its historical over-alignment.
func labelDatumSize(ctx context.Context, v Value) (int, error) {
	d := v.typ.BaseType()
	n := 0
	switch {
	case d.IsLtree():
		if v.ltreePayload() == nil {
			return 0, nativeLayoutError()
		}
		n = 8
		for _, label := range v.ltreePayload().labels {
			if err := ctx.Err(); err != nil {
				return 0, err
			}
			n += datumAlign(2+label.end-label.start, 8)
		}
	case d.IsLquery():
		if v.lqueryPayload() == nil {
			return 0, nativeLayoutError()
		}
		n = 16 + 16*len(v.lqueryPayload().levels)
		for _, label := range v.lqueryPayload().alternatives {
			if err := ctx.Err(); err != nil {
				return 0, err
			}
			n += 8 + datumAlign(label.end-label.start, 8)
		}
	case d.IsLtxtquery():
		if v.ltxtqueryPayload() == nil {
			return 0, nativeLayoutError()
		}
		n = 8 + 12*len(v.ltxtqueryPayload().nodes)
		for _, item := range v.ltxtqueryPayload().nodes {
			if err := ctx.Err(); err != nil {
				return 0, err
			}
			if item.op == 0 {
				n += item.end - item.start + 1
			}
		}
	case d.IsQueryInt():
		if v.queryIntPayload() == nil {
			return 0, nativeLayoutError()
		}
		n = 8 + 8*len(v.queryIntPayload().nodes)
	}
	return n, ctx.Err()
}
