package sqltype

import (
	"context"
	"fmt"
	"math"
	"strings"

	"stuntgres/internal/sqlstate"
)

// NativeDatum reads the released PostgreSQL 18 amd64 physical datum layout.
// Offsets are tuple-relative: varlena's nonzero first byte bypasses alignment.
// It does not apply input typmods or constraints to already stored values.
func NativeDatum(raw string, at int, usage Usage) (Value, int, error) {
	if usage.Type == nil {
		return Value{}, at, nativeLayoutError()
	}
	d := usage.Type
	facts := d.AttributeFacts()
	at, err := nativeDatumPosition(raw, at, 0, facts)
	if err != nil {
		return Value{}, at, err
	}
	// BRIN decodes the declared datum, not the rest of the containing tuple.
	end := at + int(facts.Length)
	var payload string
	if facts.Length == -1 {
		payload, end, err = nativeVarlena(raw, at)
		if err != nil {
			return Value{}, at, err
		}
	} else {
		if end < at || end > len(raw) {
			return Value{}, at, nativeLayoutError()
		}
		payload = raw[at:end]
	}
	v, err := nativeDatumPayload(d.BaseType(), payload)
	if err != nil {
		return Value{}, at, err
	}
	v.typ = d
	if facts.Length == -1 {
		form := datumLong
		if raw[at]&1 != 0 {
			form = datumShort
		} else if raw[at]&3 == 2 {
			switch native32(raw[at+4:]) >> 30 {
			case 0:
				form = datumPGLZ
			case 1:
				form = datumLZ4
			default:
				return Value{}, at, nativeLayoutError()
			}
		}
		v.representation = datumRepresentation{size: int32(end - at), form: form}
	}
	return v, end, nil
}

func nativeDatumPosition(raw string, at, bias int, facts PostgreSQLAttributeFacts) (int, error) {
	if at < 0 || at >= len(raw) {
		return at, nativeLayoutError()
	}
	alignment := 4
	switch facts.Alignment {
	case "c":
		alignment = 1
	case "s":
		alignment = 2
	case "d":
		alignment = 8
	}
	if facts.Length != -1 || raw[at] == 0 {
		at += -(at + bias) & (alignment - 1)
	}
	if at > len(raw) {
		return at, nativeLayoutError()
	}
	return at, nil
}

func nativeDatumContext(ctx context.Context, raw string, at int, usage Usage, bias int, state nativeDatumState) (Value, int, error) {
	d := usage.Type
	if d == nil {
		return Value{}, at, nativeLayoutError()
	}
	return nativeDatumWithFacts(ctx, raw, at, d, bias, d.AttributeFacts(), state)
}

func nativeDatumWithFacts(ctx context.Context, raw string, at int, d *Descriptor, bias int, facts PostgreSQLAttributeFacts, state nativeDatumState) (Value, int, error) {
	if err := ctx.Err(); err != nil {
		return Value{}, at, err
	}
	if d == nil {
		return Value{}, at, nativeLayoutError()
	}
	at, err := nativeDatumPosition(raw, at, bias, facts)
	if err != nil {
		return Value{}, at, err
	}
	base := d.BaseType()
	if base.IsCatalogVector() {
		// Vector output reads the original pointer, not a detoasted copy.
		// Physical tuple advance still follows the stored varlena header.
		if at > len(raw)-4 {
			return Value{}, at, nativeLayoutError()
		}
		size := int(native32(raw[at:]) >> 2)
		if raw[at]&1 != 0 {
			size = int(raw[at] >> 1)
			if size == 0 {
				next, err := nativeSkipDatum(raw, at, bias, facts)
				if err != nil {
					return Value{}, at, err
				}
				size = next - at
			}
		}
		v, err := nativeCatalogVector(ctx, base, raw[at+4:])
		if v.typ == base {
			v.typ = d
		}
		return v, at + size, err
	}
	span, end, err := nativeReadSpan(raw, at, facts.Length)
	if err != nil {
		return Value{}, at, err
	}
	if base.IsArray() || base.IsComposite() || base.IsRange() || base.IsMultirange() {
		// A native record can point back into its header. Track ancestors,
		// not a depth ceiling or a global set of visited offsets.
		frame := nativeDatumFrame{raw: raw, at: at, bias: bias, typ: base}
		for _, ancestor := range state.ancestors {
			if err := ctx.Err(); err != nil {
				return Value{}, at, err
			}
			if ancestor == frame {
				return Value{}, at, nativeLayoutError()
			}
		}
		state.ancestors = append(state.ancestors, frame)
	}
	var v Value
	switch {
	case base.IsArray():
		v, err = nativeArray(ctx, base, span, state)
	case base.IsComposite():
		v, err = nativeComposite(ctx, base, span, state)
	case base.IsRange():
		v, err = nativeRange(ctx, base, span, state)
	case base.IsMultirange():
		v, err = nativeMultirange(ctx, base, span, state)
	case base.IsEnum():
		if len(span.payload) != 4 {
			return Value{}, at, nativeLayoutError()
		}
		id := native32(span.payload)
		actual := base
		if state.runtime != nil {
			actual, err = state.runtime.PageinspectEnum(ctx, id)
			if err != nil {
				return Value{}, at, err
			}
		}
		if actual.IsEnum() {
			if _, ok := actual.enum.ranks[int64(id)]; ok {
				v = Value{typ: actual, integer: int64(id)}
				break
			}
		}
		return Value{}, at, sqlstate.New("22P03", fmt.Sprintf("invalid internal value for enum: %d", id))
	case !base.IsBuiltin():
		v, err = nativeInstalled(ctx, base, span, state)
	case base.ID() == ACLItem:
		p := span.payload
		if len(p) != 16 || state.authority == nil {
			return Value{}, at, nativeLayoutError()
		}
		v = Value{typ: base, aclitem: aclitemDatum{
			authority: state.authority, grantee: native32(p), grantor: native32(p[4:]),
			privileges: native32(p[8:]), options: native32(p[12:]),
		}}
	case base.ID() == JSONB || base.ID() == JSONPath || base.ID() == TSVector || base.ID() == TSQuery ||
		base.ID() == PgSnapshot || base.ID() == Circle || base.ID() == Path || base.ID() == Polygon:
		v, err = nativeStructured(ctx, base, span.allocation)
	case base.ID() == Bit || base.ID() == VarBit:
		v, err = nativeDatumPayload(base, span.allocation)
	case base.ID() == Inet || base.ID() == Cidr:
		v, err = nativeDatumPayload(base, span.packed)
	default:
		if !span.complete() {
			return Value{}, at, nativeLayoutError()
		}
		v, err = nativeDatumPayload(base, span.payload)
	}
	if err != nil {
		return Value{}, at, err
	}
	if v.typ == base {
		v.typ = d
	}
	return v, end, nil
}

func nativeLayoutError() error { return fmt.Errorf("stuntgres: unsafe PostgreSQL native datum layout") }
func native16(s string) uint16 { return uint16(s[0]) | uint16(s[1])<<8 }
func native32(s string) uint32 { return uint32(native16(s)) | uint32(native16(s[2:]))<<16 }
func native64(s string) uint64 { return uint64(native32(s)) | uint64(native32(s[4:]))<<32 }

func nativeDatumPayload(d *Descriptor, p string) (Value, error) {
	v := Value{typ: d}
	switch d.id {
	case Char:
		if p[0] != 0 {
			v.text = p
		}
	case Bool:
		v.boolean = p[0] != 0
	case Regclass, Regtype, Regproc, Regprocedure, Regrole, Regoper, Regoperator, Regcollation, Regnamespace, Regconfig, Regdictionary:
		v.integer = 1
		v.oid = native32(p)
	case Name:
		v.text = p
		if n := strings.IndexByte(p, 0); n >= 0 {
			v.text = p[:n]
		}
	case Text, VarChar, BPChar, Bytea, Refcursor, JSON:
		v.text = p
	case PgNodeTree:
		v.text = p
		v.treeKey = true
	case Int2:
		v.integer = int64(int16(native16(p)))
	case Int4:
		v.integer = int64(int32(native32(p)))
	case Oid, Xid, Cid:
		v.oid = native32(p)
	case Int8, Time, Timestamp, Timestamptz, Money, PgLSN, Xid8:
		v.integer = int64(native64(p))
	case Date:
		n := int32(native32(p))
		v.integer = int64(n)
		if n == math.MaxInt32 {
			v.integer = datePositiveInfinity
		}
		if n == math.MinInt32 {
			v.integer = dateNegativeInfinity
		}
	case Timetz:
		v.integer = int64(native64(p))
		v.west = int32(native32(p[8:]))
	case Interval:
		v.integer = int64(native64(p))
		v.days = int32(native32(p[8:]))
		v.months = int32(native32(p[12:]))
	case Float4:
		v.float4Raw = native32(p)
		v.float4RawValid = true
		v.floating = float64(math.Float32frombits(v.float4Raw))
	case Float8:
		v.floating = math.Float64frombits(native64(p))
	case Tid:
		v.integer = int64(uint64(uint32(native16(p))<<16|uint32(native16(p[2:])))<<16 | uint64(native16(p[4:])))
	case UUID:
		copy(v.uuid[:], p)
	case Point:
		return pointValue(d, math.Float64frombits(native64(p)), math.Float64frombits(native64(p[8:]))), nil
	case Box, Lseg, Line:
		n := 4
		if d.id == Line {
			n = 3
		}
		g := &geometryPayload{}
		for i := range n {
			g.coordinates[i] = math.Float64frombits(native64(p[i*8:]))
		}
		v.geometry = g
	case Macaddr, Macaddr8:
		for i := range len(p) {
			v.integer = int64(uint64(v.integer)<<8 | uint64(p[i]))
		}
	case Bit, VarBit:
		if len(p) < 4 {
			return Value{}, nativeLayoutError()
		}
		n := int(int32(native32(p)))
		if n < 0 || (n+7)/8 > len(p)-4 {
			return Value{}, nativeLayoutError()
		}
		var b strings.Builder
		b.Grow(n)
		for i := range n {
			b.WriteByte('0' + (p[4+i/8] >> uint(7-i%8) & 1))
		}
		v.text = b.String()
	case Inet, Cidr:
		if len(p) < 2 {
			return Value{}, nativeLayoutError()
		}
		size, family := 4, uint8(4)
		if p[0] == 3 {
			size, family = 16, 6
		} else if p[0] != 2 {
			return Value{}, nativeLayoutError()
		}
		if len(p) < 2+size {
			return Value{}, nativeLayoutError()
		}
		v.network.family = family
		v.network.prefix = p[1]
		copy(v.network.address[:], p[2:2+size])
	case Numeric:
		return nativeNumeric(d, p)
	default:
		return Value{}, fmt.Errorf("stuntgres: missing native datum reader for %s", d.Name())
	}
	return v, nil
}

// NumericShort and NumericLong follow numeric.c, not numeric_recv's wire header.
func nativeNumeric(d *Descriptor, p string) (Value, error) {
	if len(p) < 2 {
		return Value{}, nativeLayoutError()
	}
	h := native16(p)
	v := Value{typ: d}
	offset, weight := 2, int64(0)
	switch h & 0xc000 {
	case 0xc000:
		switch h & 0xf000 {
		case 0xc000:
			v.special = numericNaN
		case 0xd000:
			v.special = numericInfinity
		case 0xf000:
			v.special = numericNegativeInfinity
		default:
			return Value{}, nativeLayoutError()
		}
		return v, nil
	case 0x8000:
		v.negative = h&0x2000 != 0
		v.scale = int64((h & 0x1f80) >> 7)
		weight = int64(h & 0x3f)
		if h&0x40 != 0 {
			weight -= 64
		}
	default:
		if len(p) < 4 {
			return Value{}, nativeLayoutError()
		}
		offset = 4
		weight = int64(int16(native16(p[2:])))
		v.scale = int64(h & 0x3fff)
		v.negative = h&0x4000 != 0
	}
	if (len(p)-offset)%2 != 0 {
		return Value{}, nativeLayoutError()
	}
	count := (len(p) - offset) / 2
	var b strings.Builder
	b.Grow(count * 4)
	for i := range count {
		n := native16(p[offset+i*2:])
		if n >= 10000 {
			return Value{}, nativeLayoutError()
		}
		var g [4]byte
		for j := 3; j >= 0; j-- {
			g[j] = '0' + byte(n%10)
			n /= 10
		}
		b.Write(g[:])
	}
	v.text = b.String()
	v.exponent = (weight - int64(count) + 1) * 4
	return normalizeNumeric(v), nil
}
