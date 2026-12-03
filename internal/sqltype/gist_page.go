package sqltype

import (
	"context"
	"fmt"
	"math/bits"
	"strings"

	"stuntgres/internal/sqlstate"
)

// GistStoredColumn separates the opclass's physical storage from the output
// type. gtsvector is private output-only storage, not a public input type.
type GistStoredColumn struct {
	typ    *Descriptor
	facts  PostgreSQLAttributeFacts
	vector bool
}

func GistIncludeColumn(u Usage) (GistStoredColumn, error) {
	if u.Type == nil || !u.Type.Concrete() {
		return GistStoredColumn{}, fmt.Errorf("stuntgres: invalid GiST stored descriptor")
	}
	return GistStoredColumn{typ: u.Type, facts: u.Type.AttributeFacts()}, nil
}

func BindGistStoredColumn(input Usage, c IndexClass, lookup func(ID) (*Descriptor, bool)) (GistStoredColumn, error) {
	if !c.IsGiST() || !c.Accepts(input.Type) {
		return GistStoredColumn{}, fmt.Errorf("stuntgres: invalid GiST stored class")
	}
	storage := ID(c.StorageOID())
	switch storage {
	case 0:
		return GistIncludeColumn(input)
	case GTSVector:
		if input.Type.BaseType().ID() != TSVector {
			return GistStoredColumn{}, fmt.Errorf("stuntgres: invalid gtsvector storage")
		}
		return GistStoredColumn{vector: true}, nil
	case AnyRange:
		base := input.Type.BaseType()
		if !base.IsMultirange() {
			return GistStoredColumn{}, fmt.Errorf("stuntgres: invalid GiST polymorphic range storage")
		}
		physical, ok := lookup(storage)
		if !ok || physical == nil {
			return GistStoredColumn{}, fmt.Errorf("stuntgres: missing GiST stored type")
		}
		// The outer index tuple uses anyrange's alignment. Range output
		// still resolves the actual descriptor from the embedded OID.
		return GistStoredColumn{typ: base.multirangeRange, facts: physical.AttributeFacts()}, nil
	default:
		d, ok := lookup(storage)
		if !ok || !d.Concrete() {
			return GistStoredColumn{}, fmt.Errorf("stuntgres: missing GiST stored type")
		}
		return GistIncludeColumn(d.Usage())
	}
}

// GistStoredDescriptor has no mutable aliases after ownership transfer.
type GistStoredDescriptor struct {
	columns        []GistStoredColumn
	keyCount       int
	keys, includes string
}

// OwnedGistStoredDescriptor consumes columns. Callers relinquish its backing
// storage, just as with OwnedCompositeValue and OwnedArrayValue.
func OwnedGistStoredDescriptor(columns []GistStoredColumn, keyCount int, keys, includes string) (GistStoredDescriptor, error) {
	if keyCount < 1 || keyCount > len(columns) {
		return GistStoredDescriptor{}, fmt.Errorf("stuntgres: invalid GiST key count")
	}
	return GistStoredDescriptor{columns: columns, keyCount: keyCount, keys: keys, includes: includes}, nil
}

type GistPage struct {
	raw     string
	new     bool
	special int
	flags   uint16
}

func ReadGistPage(raw string) (GistPage, error) {
	fail := func(message, detail string) error {
		return &sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "22023", Message: message, Detail: detail}
	}
	if len(raw) != 8192 {
		return GistPage{}, fail("invalid page size", fmt.Sprintf("Expected 8192 bytes, got %d.", len(raw)))
	}
	p := GistPage{raw: raw, new: native16(raw[14:]) == 0}
	if p.new {
		return p, nil
	}
	p.special = int(native16(raw[16:]))
	size := uint16((native16(raw[18:]) & 0xff00) - uint16(p.special))
	if size != 16 {
		return GistPage{}, fail("input page is not a valid GiST page", fmt.Sprintf("Expected special size 16, got %d.", size))
	}
	if p.special > len(raw)-16 {
		return GistPage{}, nativeLayoutError()
	}
	id := native16(raw[p.special+14:])
	if id != 0xff81 {
		return GistPage{}, fail("input page is not a valid GiST page", fmt.Sprintf("Expected 0000ff81, got %08x.", id))
	}
	p.flags = native16(raw[p.special+12:])
	return p, nil
}
func (p GistPage) IsNew() bool     { return p.new }
func (p GistPage) IsDeleted() bool { return p.flags&2 != 0 }
func (p GistPage) IsLeaf() bool    { return p.flags&1 != 0 }
func (p GistPage) Opaque() (uint64, uint64, uint32, []string) {
	if p.new {
		return 0, 0, 0, nil
	}
	lsn := uint64(native32(p.raw))<<32 | uint64(native32(p.raw[4:]))
	nsn := uint64(native32(p.raw[p.special:]))<<32 | uint64(native32(p.raw[p.special+4:]))
	count := bits.OnesCount16(p.flags & 31)
	if p.flags & ^uint16(31) != 0 {
		count++
	}
	flags := make([]string, 0, count)
	remaining := p.flags
	for i, name := range [...]string{"leaf", "deleted", "tuples_deleted", "follow_right", "has_garbage"} {
		mask := uint16(1 << i)
		if remaining&mask != 0 {
			flags = append(flags, name)
			remaining &= ^mask
		}
	}
	if remaining != 0 {
		flags = append(flags, fmt.Sprintf("%x", remaining))
	}
	return lsn, nsn, native32(p.raw[p.special+8:]), flags
}

type GistPageItem struct {
	Offset, Length int32
	Block          uint32
	Position       uint16
	Dead           bool
	Raw            string
	allocation     string
}

func (p GistPage) Items(ctx context.Context) ([]GistPageItem, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p.new || p.IsDeleted() {
		return nil, nil
	}
	lower := int(native16(p.raw[12:]))
	if lower > len(p.raw) {
		return nil, nativeLayoutError()
	}
	count := 0
	if lower > 24 {
		count = (lower - 24) / 4
	}
	out := make([]GistPageItem, count)
	for i := range out {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		word := native32(p.raw[24+i*4:])
		at := int(word & 0x7fff)
		if at > len(p.raw)-8 {
			return nil, nativeLayoutError()
		}
		tuple := p.raw[at:]
		size := int(native16(tuple[6:]) & 0x1fff)
		if size > len(tuple) {
			return nil, nativeLayoutError()
		}
		out[i] = GistPageItem{Offset: int32(i + 1), Length: int32(size), Block: uint32(native16(tuple))<<16 | uint32(native16(tuple[2:])), Position: native16(tuple[4:]), Dead: word>>15&3 == 3, Raw: tuple[:size], allocation: tuple}
	}
	return out, nil
}
func (p GistPage) Keys(ctx context.Context, item GistPageItem, d GistStoredDescriptor, env OutputEnvironment, runtime NativePageRuntime) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if d.keyCount < 1 {
		return "", fmt.Errorf("stuntgres: missing GiST stored descriptor")
	}
	state := nativeDatumState{runtime: runtime}
	if runtime != nil {
		state.authority = runtime.ACLAuthority()
	}
	tuple := item.allocation
	if tuple == "" {
		tuple = item.Raw
	}
	if len(tuple) < 8 {
		return "", nativeLayoutError()
	}
	hasNull := native16(tuple[6:])&0x8000 != 0
	at := 8
	if hasNull {
		at = 16
		if len(tuple) < at {
			return "", nativeLayoutError()
		}
	}
	count := d.keyCount
	if p.IsLeaf() {
		count = len(d.columns)
	}
	prefixLength := uint64(len(d.keys)) + uint64(len("()=("))
	if count > d.keyCount {
		prefixLength += uint64(len(d.includes)) + uint64(len(" INCLUDE ()"))
	}
	if prefixLength >= nativeMaxAllocSize {
		return "", nativeStringInfoSizeError(0, prefixLength)
	}
	var parts []datumTextPart
	out := datumTextWriter{ctx: ctx, env: &env, parts: &parts, bounded: true}
	out.byte('(')
	out.text(d.keys)
	out.byte(')')
	if count > d.keyCount {
		out.text(" INCLUDE (")
		out.text(d.includes)
		out.byte(')')
	}
	out.text("=(")
	for i := range count {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		null := false
		if hasNull {
			bitAt := 8 + i/8
			if bitAt >= 12 {
				return "", nativeLayoutError()
			}
			null = tuple[bitAt]&(1<<uint(i%8)) == 0
		}
		// The source calls the type output function before it appends
		// the separator. Reserve its position, but check growth afterward.
		separator := ""
		if i == d.keyCount {
			separator = ") INCLUDE ("
		} else if i > 0 {
			separator = ", "
		}
		if separator != "" {
			parts = append(parts, datumTextPart{text: separator})
		}
		start, child := out.startValue()
		col := d.columns[i]
		switch {
		case null:
			child.text("null")
		case col.vector:
			text, next, err := nativeGistVector(ctx, tuple, at)
			if err != nil {
				return "", err
			}
			at = next
			child.text(text)
		default:
			v, next, err := nativeDatumWithFacts(ctx, tuple, at, col.typ, 0, col.facts, state)
			if err != nil {
				return "", err
			}
			at = next
			if err := child.nativeValue(v); err != nil {
				return "", err
			}
		}
		if child.err != nil {
			return "", child.err
		}
		if !out.grow(uint64(len(separator)), false) {
			return "", out.err
		}
		if err := out.finishValue(start, &child.size, recordDatumQuote); err != nil {
			return "", err
		}
	}
	out.byte(')')
	if out.err != nil {
		return "", out.err
	}
	// CStringGetTextDatum adds the four-byte varlena header rather than
	// storing the C string's NUL terminator.
	if size := out.size.length + 4; size > nativeMaxAllocSize {
		return "", nativeOutputAllocationError(size)
	}
	var text strings.Builder
	text.Grow(int(out.size.length))
	if err := renderNativeText(ctx, &text, parts, 0, len(parts), nil); err != nil {
		return "", err
	}
	return text.String(), nil
}
func nativeGistVector(ctx context.Context, raw string, at int) (string, int, error) {
	if at < 0 || at >= len(raw) {
		return "", at, nativeLayoutError()
	}
	if raw[at] == 0 {
		at = (at + 3) & -4
	}
	if at > len(raw) {
		return "", at, nativeLayoutError()
	}
	span, end, err := nativeReadSpan(raw, at, -1)
	if err != nil {
		return "", at, err
	}
	p := span.allocation
	if len(p) < 4 {
		return "", at, nativeLayoutError()
	}
	flag := native32(p)
	size := span.declared - 4
	if flag&1 != 0 {
		words := size / 4
		if size < 0 {
			words = (size - 3) / 4
		}
		return fmt.Sprintf("%d unique words", words), end, nil
	}
	if flag&4 != 0 {
		return "all true bits", end, nil
	}
	if size > len(p)-4 {
		return "", at, nativeLayoutError()
	}
	n := 0
	for i := range size {
		if i&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return "", at, err
			}
		}
		n += bits.OnesCount8(p[4+i])
	}
	return fmt.Sprintf("%d true bits, %d false bits", n, size*8-n), end, nil
}
