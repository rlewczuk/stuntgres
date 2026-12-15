package sqltype

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode/utf8"
)

type nodeTreeConstant struct {
	usage  Usage
	value  Value
	length int
	byval  bool
	image  []byte
	// unowned numbers the reg* leaves, in their catalog owner's leaf order,
	// that were plain numbers when the Const was analyzed.
	unowned []int
}

// NewNodeTreeConst freezes the analyzed typed datum, not its send/output or
// grouping encoding. Image construction occurs once at the producing seam;
// measurement subsequently scans only owned immutable bytes.
func NewNodeTreeConst(ctx context.Context, usage Usage, value Value) (*NodeTreePayload, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if usage.Type == nil || value.typ != usage.Type || (!value.ValidResult(usage) && usage.Type.id != Unknown) {
		return nil, fmt.Errorf("invalid PostgreSQL Const descriptor")
	}
	facts := usage.Type.AttributeFacts()
	c := &nodeTreeConstant{usage: usage, value: value, length: int(facts.Length), byval: facts.ByValue}
	if !value.null {
		if c.byval {
			bits, err := nodeTreeDatumBits(value)
			if err != nil {
				return nil, err
			}
			c.image = make([]byte, 8)
			for i := range c.image {
				c.image[i] = byte(bits)
				bits >>= 8
			}
		} else {
			measure := releaseDatumWriter{nativeDatumWriter: nativeDatumWriter{ctx: ctx}}
			if err := measure.fullDatum(value); err != nil {
				return nil, err
			}
			c.image = make([]byte, measure.at)
			fill := releaseDatumWriter{nativeDatumWriter: nativeDatumWriter{ctx: ctx, data: c.image}}
			if err := fill.fullDatum(value); err != nil {
				return nil, err
			}
			if fill.at != measure.at {
				return nil, fmt.Errorf("PostgreSQL Const image changed")
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &NodeTreePayload{form: nodeTreeConst, constant: c}, nil
}

// WithUnownedAliases records the reg* leaves that named no object at capture.
// The physical image is unchanged: the record is identity provenance only.
func (p *NodeTreePayload) WithUnownedAliases(leaves ...int) (*NodeTreePayload, error) {
	if p == nil || p.form != nodeTreeConst || p.constant == nil || p.constant.value.null && len(leaves) != 0 || !slices.IsSorted(leaves) {
		return nil, errNodeTreeShape
	}
	if len(leaves) == 0 && len(p.constant.unowned) == 0 {
		return p, nil
	}
	constant := *p.constant
	constant.unowned = slices.Clone(leaves)
	return &NodeTreePayload{form: nodeTreeConst, constant: &constant}, nil
}

// UnownedAlias reports whether a reg* leaf is a number rather than an object
// identity. Leaf numbering belongs to the catalog owner that captured it.
func (p *NodeTreePayload) UnownedAlias(leaf int) bool {
	if p == nil || p.form != nodeTreeConst || p.constant == nil {
		return false
	}
	_, found := slices.BinarySearch(p.constant.unowned, leaf)
	return found
}

// NewNodeTreeUnknownConst retains a parser-resolved UNKNOWN literal as the
// released cstring-backed Const. UNKNOWN is not an executable datum type.
func NewNodeTreeUnknownConst(ctx context.Context, d *Descriptor, text string, isNull bool) (*NodeTreePayload, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if d == nil || d.id != Unknown || !d.IsBuiltin() || !utf8.ValidString(text) || strings.IndexByte(text, 0) >= 0 || isNull && text != "" {
		return nil, fmt.Errorf("invalid PostgreSQL UNKNOWN Const")
	}
	return NewNodeTreeConst(ctx, d.Usage(), Value{typ: d, text: text, null: isNull})
}

// NodeTreeUnknownText borrows the semantic cstring in an exported Const
// recipe. It deliberately does not make UNKNOWN a regular output type.
func NodeTreeUnknownText(value Value) (string, bool) {
	if value.typ == nil || value.typ.id != Unknown || value.null {
		return "", false
	}
	return value.text, true
}

// ConstDatum borrows the checked semantic value, not a physical image or an
// evaluatable expression. It only accepts an actual Const root.
func (p *NodeTreePayload) ConstDatum() (Usage, Value, bool) {
	if p == nil || p.form != nodeTreeConst || p.constant == nil {
		return Usage{}, Value{}, false
	}
	return p.constant.usage, p.constant.value, true
}

func nodeTreeDatumBits(v Value) (uint64, error) {
	d := v.typ.BaseType()
	if d.IsEnum() {
		id, ok := v.EnumMemberID()
		if !ok {
			return 0, fmt.Errorf("invalid PostgreSQL enum Const")
		}
		return uint64(id), nil
	}
	if d.IsEan13() || d.IsIsbn() || d.IsIsbn13() || d.IsIsmn() || d.IsIsmn13() || d.IsIssn() || d.IsIssn13() || d.IsUpc() {
		return uint64(v.integer), nil
	}
	switch d.id {
	case Bool:
		if v.boolean {
			return 1, nil
		}
		return 0, nil
	case Char:
		if len(v.text) == 0 {
			return 0, nil
		}
		if len(v.text) != 1 {
			return 0, fmt.Errorf("invalid PostgreSQL char Const")
		}
		return uint64(int64(int8(v.text[0]))), nil
	case Int2:
		return uint64(int64(int16(v.integer))), nil
	case Int4:
		return uint64(int64(int32(v.integer))), nil
	case Oid, Xid, Cid, Regclass, Regtype, Regproc, Regprocedure, Regrole, Regoper, Regoperator, Regcollation, Regnamespace, Regconfig, Regdictionary:
		return uint64(v.oid), nil
	case Int8, Xid8, PgLSN, Money, Time, Timestamp, Timestamptz:
		return uint64(v.integer), nil
	case Float4:
		return uint64(int64(int32(v.float4Bits()))), nil
	case Float8:
		return releaseFloat8Bits(v.floating), nil
	case Date:
		n := v.integer
		if n == datePositiveInfinity {
			n = math.MaxInt32
		}
		if n == dateNegativeInfinity {
			n = math.MinInt32
		}
		return uint64(int64(int32(n))), nil
	default:
		return 0, fmt.Errorf("invalid PostgreSQL by-value Const type %s", d.DiagnosticName())
	}
}

func (w *releaseDatumWriter) cubeValue(v Value) error {
	if !v.validCube() {
		return fmt.Errorf("invalid PostgreSQL cube Const")
	}
	header := uint64(v.cubePayload().dimension)
	if v.cubePayload().point {
		header |= 0x80000000
	}
	if err := w.word(4, header); err != nil {
		return err
	}
	for _, coordinate := range v.cubePayload().coordinates {
		if err := w.word(8, releaseFloat8Bits(coordinate)); err != nil {
			return err
		}
	}
	return nil
}

// releaseFloat8Bits spells every NaN as the release's input NaN, keeping its sign.
func releaseFloat8Bits(n float64) uint64 {
	if math.IsNaN(n) {
		bits := uint64(0x7ff8000000000000)
		if math.Signbit(n) {
			bits |= 1 << 63
		}
		return bits
	}
	return math.Float64bits(n)
}

// releaseDatumWriter borrows the existing physical word/alignment/numeric
// kernels, but has its own released constructor packing. In particular MCV's
// established array/JSONB/grouping-tree conventions are never changed here.
type releaseDatumWriter struct{ nativeDatumWriter }

func (w *releaseDatumWriter) fullDatum(v Value) error {
	if v.typ.AttributeFacts().Length != -1 {
		return w.datum(v)
	}
	start, err := w.reserve(4)
	if err != nil {
		return err
	}
	if err := w.datum(v); err != nil {
		return err
	}
	w.patch32(start, uint32(w.at-start)<<2)
	return nil
}
func (w *releaseDatumWriter) datum(v Value) error {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	if v.typ == nil || v.null {
		return fmt.Errorf("invalid PostgreSQL Const datum")
	}
	d := v.typ.BaseType()
	if d.IsCube() {
		return w.cubeValue(v)
	}
	if d.IsCatalogVector() {
		return w.catalogVector(v)
	}
	if d.IsQueryInt() {
		return w.queryIntDatum(v)
	}
	if d.IsLquery() {
		return w.lqueryDatum(v)
	}
	if d.IsLtxtquery() {
		return w.ltxtqueryDatum(v)
	}
	if d.IsArray() {
		return w.array(v)
	}
	if d.IsComposite() {
		return w.composite(v)
	}
	if d.IsRange() {
		return w.rangeValue(v)
	}
	if d.IsMultirange() {
		return w.multirangeValue(v)
	}
	if d.IsCitext() {
		return w.text(v.text)
	}
	if d.IsLtree() {
		return w.ltree(v)
	}
	if d.AttributeFacts().ByValue {
		bits, err := nodeTreeDatumBits(v)
		if err != nil {
			return err
		}
		return w.word(int(d.AttributeFacts().Length), bits)
	}
	if d.IsSeg() {
		if !v.segPayload().valid() {
			return fmt.Errorf("invalid PostgreSQL seg Const")
		}
		if err := w.word(4, uint64(v.segPayload().LowerBits)); err != nil {
			return err
		}
		if err := w.word(4, uint64(v.segPayload().UpperBits)); err != nil {
			return err
		}
		if err := w.word(1, uint64(v.segPayload().LowerDigits)); err != nil {
			return err
		}
		if err := w.word(1, uint64(v.segPayload().UpperDigits)); err != nil {
			return err
		}
		if err := w.word(1, uint64(v.segPayload().LowerMarker)); err != nil {
			return err
		}
		return w.word(1, uint64(v.segPayload().UpperMarker))
	}
	switch d.id {
	case Float8:
		return w.word(8, releaseFloat8Bits(v.floating))
	case TSVector, TSQuery:
		return w.ftsDatum(v)
	case Point, Line, Lseg, Box, Circle, Path, Polygon:
		return w.geometryDatum(v)
	case JSONPath:
		return w.jsonpath(v)
	case Unknown:
		if err := w.text(v.text); err != nil {
			return err
		}
		return w.word(1, 0)
	case JSON, Refcursor:
		return w.text(v.text)
	case XML:
		if !v.validXML() {
			return fmt.Errorf("invalid PostgreSQL XML Const")
		}
		return w.text(v.xmlPayload().result.Original())
	case Bit, VarBit:
		if err := w.word(4, uint64(len(v.text))); err != nil {
			return err
		}
		for start := 0; start < len(v.text); start += 8 {
			var b byte
			for i := start; i < min(start+8, len(v.text)); i++ {
				if v.text[i] != '0' && v.text[i] != '1' {
					return fmt.Errorf("invalid PostgreSQL bit Const")
				}
				b |= (v.text[i] - '0') << uint(7-(i-start))
			}
			if err := w.word(1, uint64(b)); err != nil {
				return err
			}
		}
		return nil
	case ACLItem:
		if err := w.word(4, uint64(v.aclitem.grantee)); err != nil {
			return err
		}
		if err := w.word(4, uint64(v.aclitem.grantor)); err != nil {
			return err
		}
		return w.word(8, uint64(v.aclitem.privileges)|uint64(v.aclitem.options)<<32)
	case Macaddr8:
		for i := 7; i >= 0; i-- {
			if err := w.word(1, uint64(v.integer)>>uint(8*i)); err != nil {
				return err
			}
		}
		return nil
	case PgSnapshot, TxidSnapshot:
		if v.snapshotPayload() == nil {
			return fmt.Errorf("invalid PostgreSQL snapshot Const")
		}
		if err := w.word(4, uint64(len(v.snapshotPayload().members))); err != nil {
			return err
		}
		if err := w.word(8, v.snapshotPayload().xmin); err != nil {
			return err
		}
		if err := w.word(8, v.snapshotPayload().xmax); err != nil {
			return err
		}
		for _, n := range v.snapshotPayload().members {
			if err := w.word(8, n); err != nil {
				return err
			}
		}
		return nil
	case PgNodeTree:
		return fmt.Errorf("invalid PostgreSQL pg_node_tree Const")
	case JSONB:
		return w.jsonbDatumMode(v, true)
	default:
		return w.nativeDatumWriter.datum(v)
	}
}
