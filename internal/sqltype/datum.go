package sqltype

import (
	"context"
	"math"
	"slices"
)

// SameDatum compares concrete constant representations, not SQL equality or
// grouping's NOT DISTINCT equivalence. Expression-tree identity must retain
// NUMERIC display scale, BPCHAR bytes and floating signed-zero/NaN bits.
// Usage (including typmod/collation) belongs to the bound expression caller.
func SameDatum(a, b Value) bool {
	if a.typ != nil && a.typ == b.typ && a.typ.ID() == PgDDLCommand && a.typ.Usage().QueryNullUsage() {
		if !a.ValidResult(a.typ.Usage()) || !b.ValidResult(b.typ.Usage()) {
			return false
		}
		if a.null || b.null {
			return a.null == b.null
		}
		return a.ddlCommandPayload().command == b.ddlCommandPayload().command
	}
	if a.typ == nil || a.typ != b.typ || !a.typ.Concrete() && !a.typ.Usage().CatalogNullUsage() {
		return false
	}
	if a.null || b.null {
		return a.null == b.null
	}
	if a.typ.Usage().CatalogNullUsage() {
		if !a.validStatisticResult() || !b.validStatisticResult() {
			return false
		}
		same, err := a.SamePayload(context.Background(), b)
		return err == nil && same
	}
	if IsStatisticsType(a.typ.BaseType().id) {
		return a.validStatistics() && b.validStatistics() && sameStatistics(a.statisticsPayload(), b.statisticsPayload())
	}
	if c := a.typ.BaseType().installedCodec(); c != nil && c.sameDatum != nil {
		return c.sameDatum(a, b)
	}
	if a.typ.BaseType().IsEnum() {
		d := a.typ.BaseType()
		_, present := d.enum.ranks[a.integer]
		return present && a.integer == b.integer
	}
	if a.typ.BaseType().IsComposite() {
		if !a.validCompositePayload() || !b.validCompositePayload() {
			return false
		}
		if a.compositePayload() == b.compositePayload() {
			return true
		}
		for i, field := range a.compositePayload().fields {
			if !SameDatum(field, b.compositePayload().fields[i]) {
				return false
			}
		}
		return true
	}
	if a.typ.BaseType().IsArray() {
		if a.arrayPayload() == nil || b.arrayPayload() == nil {
			return false
		}
		if len(a.arrayPayload().dimensions) != len(b.arrayPayload().dimensions) || len(a.arrayPayload().elements) != len(b.arrayPayload().elements) {
			return false
		}
		for i, dim := range a.arrayPayload().dimensions {
			if dim != b.arrayPayload().dimensions[i] {
				return false
			}
		}
		for i, element := range a.arrayPayload().elements {
			if !SameDatum(element, b.arrayPayload().elements[i]) {
				return false
			}
		}
		return true
	}
	if a.typ.BaseType().IsRange() {
		return a.validRange() && b.validRange() && sameRangeDatum(a.rangeDatum, b.rangeDatum)
	}
	if a.typ.BaseType().IsMultirange() {
		valid := func(v Value) bool {
			if v.typ.BaseType().RangeType().customRange != nil {
				return v.validMultirangeShape()
			}
			return v.validMultirange()
		}
		if !valid(a) || !valid(b) || len(a.multirangePayload().members) != len(b.multirangePayload().members) {
			return false
		}
		if a.multirangePayload() == b.multirangePayload() {
			return true
		}
		for i, member := range a.multirangePayload().members {
			if !sameRangeDatum(member, b.multirangePayload().members[i]) {
				return false
			}
		}
		return true
	}
	switch a.typ.BaseType().id {
	case Point:
		return math.Float64bits(a.floating) == math.Float64bits(b.floating) && a.integer == b.integer
	case Box, Line, Lseg:
		return a.geometryPayload() != nil && b.geometryPayload() != nil && a.sameGeometry(b)
	case Path:
		return samePath(a, b)
	case Polygon:
		return a.samePolygon(b)
	case Circle:
		return math.Float64bits(a.circlePayload().x) == math.Float64bits(b.circlePayload().x) &&
			math.Float64bits(a.circlePayload().y) == math.Float64bits(b.circlePayload().y) &&
			math.Float64bits(a.circlePayload().radius) == math.Float64bits(b.circlePayload().radius)
	case TSVector, TSQuery:
		if !a.validFTS() || !b.validFTS() {
			return false
		}
		same, err := a.sameFTS(context.Background(), b)
		return err == nil && same
	case ACLItem:
		return a.aclitem.valid() && b.aclitem.valid() && a.aclitem == b.aclitem
	case Macaddr:
		return a.integer >= 0 && uint64(a.integer)>>48 == 0 &&
			b.integer >= 0 && uint64(b.integer)>>48 == 0 && a.integer == b.integer
	case Macaddr8:
		return a.integer == b.integer
	case Inet, Cidr:
		return a.network.valid(a.typ.BaseType().id == Cidr) && b.network.valid(b.typ.BaseType().id == Cidr) && a.network == b.network
	case PgSnapshot, TxidSnapshot:
		if a.snapshotPayload() == nil || b.snapshotPayload() == nil {
			return false
		}
		if a.snapshotPayload() == b.snapshotPayload() {
			return true
		}
		if a.snapshotPayload().xmin != b.snapshotPayload().xmin || a.snapshotPayload().xmax != b.snapshotPayload().xmax || len(a.snapshotPayload().members) != len(b.snapshotPayload().members) {
			return false
		}
		for i, id := range a.snapshotPayload().members {
			if id != b.snapshotPayload().members[i] {
				return false
			}
		}
		return true
	case XML:
		return a.validXML() && b.validXML() && a.xmlPayload() == b.xmlPayload()
	case JSONPath:
		return a.jsonpathPayload() != nil && b.jsonpathPayload() != nil && a.text == b.text
	case JSONB:
		if a.jsonbPayload() == nil || b.jsonbPayload() == nil {
			return false
		}
		n, err := compareJSONB(context.Background(), &a.jsonbPayload().root, &b.jsonbPayload().root, true)
		return err == nil && n == 0
	case PgNodeTree:
		return a.treePayload() == b.treePayload()
	case Interval:
		return a.months == b.months && a.days == b.days && a.integer == b.integer
	case Oid, Xid, Cid:
		return a.oid == b.oid
	case Bool:
		return a.boolean == b.boolean
	case Int2, Int4, Int8, Tid, Xid8, PgLSN, Money, Date, Time, Timestamp, Timestamptz:
		return a.integer == b.integer
	case Timetz:
		return a.integer == b.integer && a.west == b.west
	case Float4:
		return a.float4Bits() == b.float4Bits()
	case Float8:
		return math.Float64bits(a.floating) == math.Float64bits(b.floating)
	case Numeric:
		return a.text == b.text && a.exponent == b.exponent && a.scale == b.scale &&
			a.negative == b.negative && a.special == b.special
	case Regtype, Regproc, Regprocedure, Regrole, Regoper, Regoperator, Regcollation, Regnamespace, Regconfig, Regdictionary:
		return a.integer == 1 && b.integer == 1 && a.oid == b.oid
	case Regclass:
		if a.integer == 1 || b.integer == 1 {
			return a.integer == 1 && b.integer == 1 && a.oid == b.oid
		}
		return a.text == b.text
	case Refcursor, Bit, VarBit, Text, VarChar, BPChar, Name, Bytea, Char, JSON, CString:
		return a.text == b.text
	case UUID:
		return a.uuid == b.uuid
	default:
		return false
	}
}

func sameSeg(a, b Value) bool {
	return a.segPayload().valid() && b.segPayload().valid() && a.segPayload() == b.segPayload()
}
func sameQueryInt(a, b Value) bool {
	return a.validQueryInt() && b.validQueryInt() &&
		(a.queryIntPayload() == b.queryIntPayload() || slices.Equal(a.queryIntPayload().nodes, b.queryIntPayload().nodes))
}
func sameLquery(a, b Value) bool {
	return a.validLquery() && b.validLquery() && a.lqueryPayload().text == b.lqueryPayload().text
}
func sameLtxtquery(a, b Value) bool {
	return a.validLtxtquery() && b.validLtxtquery() && a.ltxtqueryPayload().text == b.ltxtqueryPayload().text
}
func sameLtree(a, b Value) bool {
	return a.validLtree() && b.validLtree() && a.ltreePayload().text == b.ltreePayload().text
}
func sameHstore(a, b Value) bool {
	if !a.validHstore() || !b.validHstore() || len(a.hstorePayload().pairs) != len(b.hstorePayload().pairs) {
		return false
	}
	for i, pair := range a.hstorePayload().pairs {
		if pair != b.hstorePayload().pairs[i] {
			return false
		}
	}
	return true
}
func sameCube(a, b Value) bool {
	if !a.validCube() || !b.validCube() {
		return false
	}
	if a.cubePayload() == b.cubePayload() {
		return true
	}
	if a.cubePayload().dimension != b.cubePayload().dimension || a.cubePayload().point != b.cubePayload().point {
		return false
	}
	for i, coordinate := range a.cubePayload().coordinates {
		if math.Float64bits(coordinate) != math.Float64bits(b.cubePayload().coordinates[i]) {
			return false
		}
	}
	return true
}
func sameCitext(a, b Value) bool {
	return a.text == b.text
}
func sameVector(a, b Value) bool {
	if !a.validVector() || !b.validVector() || len(a.vectorPayload().Elements) != len(b.vectorPayload().Elements) {
		return false
	}
	for i, element := range a.vectorPayload().Elements {
		if math.Float32bits(element) != math.Float32bits(b.vectorPayload().Elements[i]) {
			return false
		}
	}
	return true
}
func sameHalfvec(a, b Value) bool {
	return a.validHalfvec() && b.validHalfvec() && slices.Equal(a.halfvecPayload().Elements, b.halfvecPayload().Elements)
}
func sameSparsevec(a, b Value) bool {
	if !a.validSparsevec() || !b.validSparsevec() ||
		a.sparsevecPayload().Dim != b.sparsevecPayload().Dim ||
		!slices.Equal(a.sparsevecPayload().Indices, b.sparsevecPayload().Indices) ||
		len(a.sparsevecPayload().Values) != len(b.sparsevecPayload().Values) {
		return false
	}
	for i, value := range a.sparsevecPayload().Values {
		if math.Float32bits(value) != math.Float32bits(b.sparsevecPayload().Values[i]) {
			return false
		}
	}
	return true
}
func sameEan13(a, b Value) bool {
	return a.validEan13() && b.validEan13() && a.integer == b.integer
}
func sameIsbn(a, b Value) bool {
	return a.validIsbn() && b.validIsbn() && a.integer == b.integer
}
func sameIsbn13(a, b Value) bool {
	return a.validIsbn13() && b.validIsbn13() && a.integer == b.integer
}
func sameIsmn(a, b Value) bool {
	return a.validIsmn() && b.validIsmn() && a.integer == b.integer
}
func sameIsmn13(a, b Value) bool {
	return a.validIsmn13() && b.validIsmn13() && a.integer == b.integer
}
func sameIssn(a, b Value) bool {
	return a.validIssn() && b.validIssn() && a.integer == b.integer
}
func sameIssn13(a, b Value) bool {
	return a.validIssn13() && b.validIssn13() && a.integer == b.integer
}
func sameUpc(a, b Value) bool {
	return a.validUpc() && b.validUpc() && a.integer == b.integer
}

func sameRangeDatum(a, b rangeDatum) bool {
	if a.flags != b.flags {
		return false
	}
	bound := func(a, b rangeBound) bool {
		if a.value == nil || b.value == nil {
			return a == b
		}
		return SameDatum(*a.value, *b.value)
	}
	return bound(a.lower, b.lower) && bound(a.upper, b.upper)
}
