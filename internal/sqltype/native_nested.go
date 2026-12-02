package sqltype

import (
	"context"
	"fmt"
	"strings"

	"stuntgres/internal/sqlstate"
)

// Payload offsets exclude the ordinary four-byte varlena header. bias=4 keeps
// alignment relative to the detoasted native object, not the payload slice.
func nativeArray(ctx context.Context, d *Descriptor, view nativeDatumView, state nativeDatumState) (Value, error) {
	p := view.allocation
	if len(p) < 12 {
		return Value{}, nativeLayoutError()
	}
	rank := int(int32(native32(p)))
	dataOffset := int(int32(native32(p[4:])))
	if rank < 0 || rank > 6 || len(p) < 12+rank*8 {
		return Value{}, nativeLayoutError()
	}
	element, err := nativeLookupType(state, d.element, ID(native32(p[8:])), true)
	if err != nil {
		return Value{}, err
	}
	dims := make([]ArrayDimension, rank)
	count := 1
	for i := range rank {
		n := int(int32(native32(p[12+i*8:])))
		lower := int32(native32(p[16+i*8:]))
		if n < 0 || n > 0 && count > len(p)*8/n {
			return Value{}, nativeLayoutError()
		}
		count *= n
		dims[i] = ArrayDimension{Lower: lower, Length: int32(n)}
	}
	if rank == 0 {
		count = 0
	}
	bitmapAt := 12 + rank*8
	at := ((bitmapAt + 4 + 7) & -8) - 4
	if dataOffset != 0 {
		if dataOffset < 4 || dataOffset-4 < bitmapAt+(count+7)/8 || dataOffset-4 > len(p) {
			return Value{}, nativeLayoutError()
		}
		at = dataOffset - 4
	}
	values := make([]Value, count)
	for i := range values {
		if err := ctx.Err(); err != nil {
			return Value{}, err
		}
		if dataOffset != 0 && p[bitmapAt+i/8]&(1<<uint(i%8)) == 0 {
			values[i] = Value{typ: element, null: true}
			continue
		}
		v, next, err := nativeDatumContext(ctx, p, at, element.Usage(), 4, state)
		if err != nil {
			return Value{}, err
		}
		values[i] = v
		at = next
	}
	return Value{typ: d, array: &arrayPayload{dimensions: dims, elements: values, nativeElement: element}}, nil
}
func nativeComposite(ctx context.Context, d *Descriptor, view nativeDatumView, state nativeDatumState) (Value, error) {
	p := view.compositeAllocation()
	if len(p) < 23 {
		return Value{}, nativeLayoutError()
	}
	id := ID(native32(p[8:]))
	if id == 2249 {
		return Value{}, sqlstate.New("42809", "record type has not been registered")
	}
	actual, err := nativeLookupType(state, d, id, false)
	if err != nil {
		return Value{}, err
	}
	d = actual
	if !d.IsComposite() {
		return Value{}, sqlstate.New("42809", "type "+d.DiagnosticName()+" is not composite")
	}
	var layout NativeCompositeLayout
	if state.runtime != nil {
		layout, err = state.runtime.PageinspectComposite(ctx, d)
		if err != nil {
			return Value{}, err
		}
	} else {
		attributes := make([]NativeCompositeAttribute, d.CompositeLen())
		for i := range attributes {
			member := d.CompositeMember(i)
			if member.Attribute != int32(i+1) {
				return Value{}, nativeLayoutError()
			}
			attributes[i] = NativeCompositeAttribute{Usage: member.Usage, Facts: member.Usage.Type.AttributeFacts(), Output: i}
		}
		layout = OwnedNativeCompositeLayout(attributes)
	}
	natts := int(native16(p[18:]) & 0x7ff)
	mask := native16(p[20:])
	at := int(p[22])
	count := layout.Len()
	if natts < count {
		count = natts
	}
	if at > len(p) || mask&1 != 0 && 23+(count+7)/8 > len(p) {
		return Value{}, nativeLayoutError()
	}
	fields := make([]Value, d.CompositeLen())
	for i := range fields {
		fields[i] = Null(d.CompositeMember(i).Usage.Type)
	}
	for i := range count {
		if err := ctx.Err(); err != nil {
			return Value{}, err
		}
		attribute := layout.Attribute(i)
		if mask&1 != 0 && p[23+i/8]&(1<<uint(i%8)) == 0 {
			continue
		}
		if attribute.Output < 0 {
			at, err = nativeSkipDatum(p, at, 0, attribute.Facts)
			if err != nil {
				return Value{}, err
			}
			continue
		}
		if attribute.Output >= len(fields) {
			return Value{}, nativeLayoutError()
		}
		v, next, err := nativeDatumContext(ctx, p, at, attribute.Usage, 0, state)
		if err != nil {
			return Value{}, err
		}
		fields[attribute.Output] = v
		at = next
	}
	return Value{typ: d, composite: &compositePayload{fields: fields, shape: d}}, nil
}
func nativeRange(ctx context.Context, d *Descriptor, view nativeDatumView, state nativeDatumState) (Value, error) {
	p := view.allocation
	if len(p) < 4 {
		return Value{}, nativeLayoutError()
	}
	actual, err := nativeLookupType(state, d, ID(native32(p)), false)
	if err != nil {
		return Value{}, err
	}
	d = actual
	if !d.IsRange() {
		return Value{}, sqlstate.New("XX000", fmt.Sprintf("type %d is not a range type", d.ID()))
	}
	flags, err := view.lastByte()
	if err != nil {
		return Value{}, err
	}
	x, err := nativeRangeBounds(ctx, d, p, 4, 4, flags, state)
	return Value{typ: d, rangeDatum: x}, err
}
func nativeRangeBounds(ctx context.Context, d *Descriptor, p string, at, bias int, flags byte, state nativeDatumState) (rangeDatum, error) {
	if flags&rangeEmpty != 0 {
		return rangeDatum{flags: rangeEmpty}, nil
	}
	if flags&0x60 != 0 {
		return rangeDatum{}, nativeLayoutError()
	}
	x := rangeDatum{flags: flags & 0x1f}
	var pair *rangeEndpointPair
	if d.customRange != nil {
		pair = &rangeEndpointPair{}
	}
	for i := range 2 {
		if err := ctx.Err(); err != nil {
			return rangeDatum{}, err
		}
		unbounded := rangeLowerUnbounded
		if i == 1 {
			unbounded = rangeUpperUnbounded
		}
		if flags&unbounded != 0 {
			continue
		}
		endpoint, next, err := nativeDatumContext(ctx, p, at, d.rangeSubtype.Usage(), bias, state)
		if err != nil {
			return rangeDatum{}, err
		}
		at = next
		b := rangeBound{magnitude: endpoint.integer}
		if d.rangeSubtype.ID() == Numeric {
			b = rangeBound{coefficient: endpoint.text, magnitude: endpoint.exponent, scale: endpoint.scale, negative: endpoint.negative, special: endpoint.special}
		}
		if pair != nil {
			if i == 0 {
				pair.lower = endpoint
				b = rangeBound{value: &pair.lower}
			} else {
				pair.upper = endpoint
				b = rangeBound{value: &pair.upper}
			}
		}
		if i == 0 {
			x.lower = b
		} else {
			x.upper = b
		}
	}
	return x, nil
}
func logicalDatumOutput(ctx context.Context, v Value, env OutputEnvironment) (string, error) {
	return v.typ.OutputWithEnvironment(ctx, v, env)
}

// Native stored values are output-only: they do not pass logical range input
// canonicality gates, including when nested in arrays/composites/domains.
func (w *datumTextWriter) nativeValue(v Value) error {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	d := v.typ.BaseType()
	switch {
	case d.IsRange():
		return w.nativeRange(d, v.rangeDatum)
	case d.IsMultirange():
		return w.nativeMultirange(d, v)
	case d.IsArray() && !d.IsCatalogVector():
		return w.array(v, v.array.nativeElement)
	case d.IsComposite():
		w.bounded = true
		return w.composite(v)
	}
	text, err := nativeScalarOutput(w.ctx, d, v, *w.env)
	if err != nil {
		return err
	}
	if end := strings.IndexByte(text, 0); end >= 0 {
		text = text[:end]
	}
	w.text(text)
	w.size.nullWord = len(text) == 4 && strings.EqualFold(text, "NULL")
	return w.err
}

func (w *datumTextWriter) nativeRange(d *Descriptor, r rangeDatum) error {
	switch {
	case r.flags == rangeEmpty:
		w.text("empty")
	case d.customRange == nil:
		var text strings.Builder
		d.writeRangeDatum(&text, r, *w.env)
		w.text(text.String())
	default:
		w.bounded = true
		return w.customRange(r)
	}
	return w.err
}

func nativeScalarOutput(ctx context.Context, d *Descriptor, v Value, env OutputEnvironment) (string, error) {
	switch {
	case d.IsCatalogVector():
		return d.catalogVectorOutput(ctx, v)
	case d.IsCube():
		return cubeStoredOutput(ctx, v, env)
	case d.IsSeg():
		return nativeSegOutput(ctx, v.installed.seg)
	case d.IsLtree():
		return v.installed.ltree.text, nil
	case d.IsLquery():
		return v.installed.lquery.text, nil
	case d.IsLtxtquery():
		return v.installed.ltxtquery.text, nil
	case d.IsEan13() || d.IsIsbn() || d.IsIsbn13() || d.IsIsmn() || d.IsIsmn13() || d.IsIssn() || d.IsIssn13() || d.IsUpc():
		return nativeISNOutput(d, v)
	case d.ID() == ACLItem:
		return aclitemStoredOutput(v.aclitem, env)
	case d.ID() == Polygon && len(v.polygon.points) == 0:
		return "()", nil
	case d.ID() == Path && len(v.path.points) == 0:
		if v.path.closed {
			return "()", nil
		}
		return "[]", nil
	default:
		return logicalDatumOutput(ctx, v, env)
	}
}
