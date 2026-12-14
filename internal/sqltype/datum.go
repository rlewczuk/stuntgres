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
		return a.ddlCommand.command == b.ddlCommand.command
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
		return a.validStatistics() && b.validStatistics() && sameStatistics(a.statistics, b.statistics)
	}
	switch a.typ.BaseType().installedKind() {
	case installedSeg:
		return a.installed.seg.valid() && b.installed.seg.valid() && a.installed.seg == b.installed.seg
	case installedQueryInt:
		return a.validQueryInt() && b.validQueryInt() &&
			(a.installed.queryInt == b.installed.queryInt || slices.Equal(a.installed.queryInt.nodes, b.installed.queryInt.nodes))
	case installedLquery:
		return a.validLquery() && b.validLquery() && a.installed.lquery.text == b.installed.lquery.text
	case installedLtxtquery:
		return a.validLtxtquery() && b.validLtxtquery() && a.installed.ltxtquery.text == b.installed.ltxtquery.text
	case installedLtree:
		return a.validLtree() && b.validLtree() && a.installed.ltree.text == b.installed.ltree.text
	case installedHstore:
		if !a.validHstore() || !b.validHstore() || len(a.installed.hstore.pairs) != len(b.installed.hstore.pairs) {
			return false
		}
		for i, pair := range a.installed.hstore.pairs {
			if pair != b.installed.hstore.pairs[i] {
				return false
			}
		}
		return true
	case installedCube:
		if !a.validCube() || !b.validCube() {
			return false
		}
		if a.installed.cube == b.installed.cube {
			return true
		}
		if a.installed.cube.dimension != b.installed.cube.dimension || a.installed.cube.point != b.installed.cube.point {
			return false
		}
		for i, coordinate := range a.installed.cube.coordinates {
			if math.Float64bits(coordinate) != math.Float64bits(b.installed.cube.coordinates[i]) {
				return false
			}
		}
		return true
	case installedCitext:
		return a.text == b.text
	case installedVector:
		if !a.validVector() || !b.validVector() || len(a.installed.vector.Elements) != len(b.installed.vector.Elements) {
			return false
		}
		for i, element := range a.installed.vector.Elements {
			if math.Float32bits(element) != math.Float32bits(b.installed.vector.Elements[i]) {
				return false
			}
		}
		return true
	case installedHalfvec:
		return a.validHalfvec() && b.validHalfvec() && slices.Equal(a.installed.halfvec.Elements, b.installed.halfvec.Elements)
	case installedSparsevec:
		if !a.validSparsevec() || !b.validSparsevec() ||
			a.installed.sparsevec.Dim != b.installed.sparsevec.Dim ||
			!slices.Equal(a.installed.sparsevec.Indices, b.installed.sparsevec.Indices) ||
			len(a.installed.sparsevec.Values) != len(b.installed.sparsevec.Values) {
			return false
		}
		for i, value := range a.installed.sparsevec.Values {
			if math.Float32bits(value) != math.Float32bits(b.installed.sparsevec.Values[i]) {
				return false
			}
		}
		return true
	case installedEAN13:
		return a.validEan13() && b.validEan13() && a.integer == b.integer
	case installedISBN:
		return a.validIsbn() && b.validIsbn() && a.integer == b.integer
	case installedISBN13:
		return a.validIsbn13() && b.validIsbn13() && a.integer == b.integer
	case installedISMN:
		return a.validIsmn() && b.validIsmn() && a.integer == b.integer
	case installedISMN13:
		return a.validIsmn13() && b.validIsmn13() && a.integer == b.integer
	case installedISSN:
		return a.validIssn() && b.validIssn() && a.integer == b.integer
	case installedISSN13:
		return a.validIssn13() && b.validIssn13() && a.integer == b.integer
	case installedUPC:
		return a.validUpc() && b.validUpc() && a.integer == b.integer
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
		if a.composite == b.composite {
			return true
		}
		for i, field := range a.composite.fields {
			if !SameDatum(field, b.composite.fields[i]) {
				return false
			}
		}
		return true
	}
	if a.typ.BaseType().IsArray() {
		if a.array == nil || b.array == nil {
			return false
		}
		if len(a.array.dimensions) != len(b.array.dimensions) || len(a.array.elements) != len(b.array.elements) {
			return false
		}
		for i, dim := range a.array.dimensions {
			if dim != b.array.dimensions[i] {
				return false
			}
		}
		for i, element := range a.array.elements {
			if !SameDatum(element, b.array.elements[i]) {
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
		if !valid(a) || !valid(b) || len(a.multirange.members) != len(b.multirange.members) {
			return false
		}
		if a.multirange == b.multirange {
			return true
		}
		for i, member := range a.multirange.members {
			if !sameRangeDatum(member, b.multirange.members[i]) {
				return false
			}
		}
		return true
	}
	switch a.typ.BaseType().id {
	case Point:
		return math.Float64bits(a.floating) == math.Float64bits(b.floating) && a.integer == b.integer
	case Box, Line, Lseg:
		return a.geometry != nil && b.geometry != nil && a.sameGeometry(b)
	case Path:
		return samePath(a, b)
	case Polygon:
		return a.samePolygon(b)
	case Circle:
		return math.Float64bits(a.circle.x) == math.Float64bits(b.circle.x) &&
			math.Float64bits(a.circle.y) == math.Float64bits(b.circle.y) &&
			math.Float64bits(a.circle.radius) == math.Float64bits(b.circle.radius)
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
		if a.snapshot == nil || b.snapshot == nil {
			return false
		}
		if a.snapshot == b.snapshot {
			return true
		}
		if a.snapshot.xmin != b.snapshot.xmin || a.snapshot.xmax != b.snapshot.xmax || len(a.snapshot.members) != len(b.snapshot.members) {
			return false
		}
		for i, id := range a.snapshot.members {
			if id != b.snapshot.members[i] {
				return false
			}
		}
		return true
	case XML:
		return a.validXML() && b.validXML() && a.xml == b.xml
	case JSONPath:
		return a.jsonpath != nil && b.jsonpath != nil && a.text == b.text
	case JSONB:
		if a.jsonb == nil || b.jsonb == nil {
			return false
		}
		n, err := compareJSONB(context.Background(), &a.jsonb.root, &b.jsonb.root, true)
		return err == nil && n == 0
	case PgNodeTree:
		return a.tree == b.tree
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
