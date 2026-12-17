package sqltype

import (
	"context"
	"fmt"
	"strconv"

	"stuntgres/internal/sqlstate"
)

// Zero Value is invalid, not NULL. Scalars stay inline; only structural tree
// values own a pointer to an immutable payload. Value remains comparable.
type Value struct {
	// Pointer-bearing prefix (ordered first so GC ptrdata ends after rangeDatum):
	typ        *Descriptor
	text       string
	payload    any
	aclitem    aclitemDatum
	rangeDatum rangeDatum
	// Pointer-free scalar suffix (never scanned by GC):
	integer         int64
	floating        float64
	exponent, scale int64
	oid             uint32
	west            int32
	float4Raw       uint32 // Authoritative binary-created REAL word; floating is presentation/arithmetic.
	months, days    int32
	uuid            [16]byte
	network         networkDatum
	representation  datumRepresentation
	null            bool
	float4RawValid  bool
	boolean         bool
	negative        bool
	special         uint8
	treeKey         bool // text is an immutable prepared structural equality/output key.
}

func (v Value) Type() *Descriptor { return v.typ }
func (v Value) IsNull() bool      { return v.null }

// Retag remints descriptor ownership without changing a concrete scalar datum.
// It preserves logical identity and physical base constraints, not just payload shape.
func (v Value) Retag(d *Descriptor) (Value, error) {
	if v.typ != nil && v.typ.ID() == PgDDLCommand && v.ValidResult(v.typ.Usage()) && d != nil && d.ID() == PgDDLCommand && d.Usage().QueryNullUsage() {
		v.typ = d
		return v, nil
	}
	if v.typ != nil && v.typ.Usage().CatalogNullUsage() {
		return v.retagStatistic(d)
	}
	if v.typ == nil || !v.typ.Concrete() || !d.Concrete() || v.typ.id != d.id || v.typ.IsDomain() != d.IsDomain() || v.typ.BaseType().id != d.BaseType().id {
		return Value{}, fmt.Errorf("incompatible scalar type identity")
	}
	fromEnum, toEnum := v.typ.BaseType(), d.BaseType()
	if fromEnum.id == PgNodeTree && (!canonicalTreeType(toEnum) || !v.null && !v.validNodeTree()) {
		return Value{}, fmt.Errorf("invalid structural tree retag")
	}
	if fromEnum.id == XML && !v.null && !v.validXML() {
		return Value{}, fmt.Errorf("invalid XML payload")
	}
	if err := retagInstalled(fromEnum, toEnum, &v, retagBeforeEnum[:]); err != nil {
		return Value{}, err
	}
	if fromEnum.IsEnum() != toEnum.IsEnum() {
		return Value{}, fmt.Errorf("incompatible enum declaration")
	}
	if fromEnum.IsEnum() && !v.null {
		if _, ok := fromEnum.enum.ranks[v.integer]; !ok {
			return Value{}, fmt.Errorf("invalid enum member")
		}
		if _, ok := toEnum.enum.ranks[v.integer]; !ok {
			return Value{}, fmt.Errorf("foreign enum member")
		}
	}
	if err := retagInstalled(fromEnum, toEnum, &v, retagAfterEnum[:]); err != nil {
		return Value{}, err
	}
	if d.IsDomain() {
		from, to := v.typ.Usage().BaseUsage(), d.Usage().BaseUsage()
		if from.Typmod != to.Typmod || from.Collation != to.Collation {
			return Value{}, fmt.Errorf("incompatible domain base constraints")
		}
	}
	if !v.null && d.BaseType().id == JSONB && v.jsonbPayload() == nil {
		return Value{}, fmt.Errorf("missing JSONB payload")
	}
	if !v.null && d.BaseType().id == JSONPath && v.jsonpathPayload() == nil {
		return Value{}, fmt.Errorf("missing JSONPath payload")
	}
	if !v.null && IsFTS(d.BaseType().id) && !v.validFTS() {
		return Value{}, fmt.Errorf("missing FTS payload")
	}
	if !v.null && (d.BaseType().id == Box || d.BaseType().id == Line || d.BaseType().id == Lseg) && v.geometryPayload() == nil {
		return Value{}, fmt.Errorf("missing geometry payload")
	}
	if !v.null && d.BaseType().id == Path && (v.pathPayload() == nil || len(v.pathPayload().points) == 0) {
		return Value{}, fmt.Errorf("missing PATH payload")
	}
	if !v.null && d.BaseType().id == Polygon && !v.validPolygon() {
		return Value{}, fmt.Errorf("missing polygon payload")
	}
	if v.typ.BaseType().IsRange() != d.BaseType().IsRange() || v.typ.BaseType().IsMultirange() != d.BaseType().IsMultirange() {
		return Value{}, fmt.Errorf("incompatible range family identity")
	}
	if !v.null && d.BaseType().IsRange() && !v.validRange() {
		return Value{}, fmt.Errorf("invalid range datum")
	}
	if !v.null && d.BaseType().IsMultirange() {
		valid := false
		if v.typ.BaseType().RangeType().customRange != nil {
			valid = v.validMultirangeShape()
		} else {
			valid = v.validMultirange()
		}
		if !valid ||
			!d.BaseType().validMultirangeAuthority() ||
			d.BaseType().multirangeRange.id != v.typ.BaseType().multirangeRange.id ||
			d.BaseType().multirangeRange.rangeSubtype.id != v.typ.BaseType().multirangeRange.rangeSubtype.id {
			return Value{}, fmt.Errorf("invalid multirange datum")
		}
	}
	if !v.null && IsNetwork(d.BaseType().id) && !v.network.valid(d.BaseType().id == Cidr) {
		return Value{}, fmt.Errorf("invalid network datum")
	}
	if !v.null && d.BaseType().id == ACLItem && !v.aclitem.valid() {
		return Value{}, fmt.Errorf("invalid aclitem datum")
	}
	if v.typ.BaseType().IsComposite() != d.BaseType().IsComposite() {
		return Value{}, fmt.Errorf("incompatible composite declaration")
	}
	if !v.null && v.typ.BaseType().IsComposite() && !v.validCompositePayload() {
		return Value{}, fmt.Errorf("invalid composite payload")
	}
	if !v.null && IsStatisticsType(d.BaseType().id) && !v.validStatistics() {
		return Value{}, fmt.Errorf("invalid statistics payload")
	}
	if !v.null && d.BaseType().IsCatalogVector() && !v.validCatalogVectorPayload() {
		return Value{}, fmt.Errorf("invalid catalog vector payload")
	}
	if v.typ == d {
		if !v.null && d.BaseType().IsArray() && v.arrayPayload() == nil {
			return Value{}, fmt.Errorf("missing array payload")
		}
		return v, nil
	}
	if v.typ.BaseType().IsArray() {
		if toEnum.IsArray() {
			fromElem, toElem := fromEnum.Element().BaseType(), toEnum.Element().BaseType()
			if (fromElem.IsLtreeGiST() || toElem.IsLtreeGiST()) && fromElem != toElem {
				return Value{}, fmt.Errorf("incompatible ltree_gist array element declaration")
			}
		}
		out, err := v.MapArray(d, func(element Value, target *Descriptor) (Value, error) { return element.Retag(target) })
		if err == nil {
			out.representation = v.representation
		}
		return out, err
	}
	if fromEnum.RangeType() != nil && fromEnum.RangeType().customRange != nil {
		out, err := v.MapRange(d, RangeMapGeneration, func(endpoint Value, target *Descriptor) (Value, error) { return endpoint.Retag(target) })
		if err == nil {
			out.representation = v.representation
		}
		return out, err
	}
	if v.typ.BaseType().IsComposite() {
		for _, member := range d.BaseType().composite.members {
			if at, found := v.typ.BaseType().composite.attributes[member.Attribute]; found {
				old := v.typ.BaseType().composite.members[at].Usage
				if old.Typmod != member.Usage.Typmod || old.Collation != member.Usage.Collation {
					return Value{}, fmt.Errorf("incompatible composite member usage")
				}
			}
		}
		out, err := v.MapComposite(d, func(field Value, target *Descriptor) (Value, error) { return field.Retag(target) })
		if err == nil {
			out.representation = v.representation
		}
		return out, err
	}
	v.typ = d
	return v, nil
}
func Null(d *Descriptor) Value {
	if d == nil || !d.Concrete() && !d.Usage().QueryNullUsage() {
		panic("invalid NULL descriptor")
	}
	return Value{typ: d, null: true}
}

// VoidValue is a concrete nonnull function result, distinct from typed NULL.
func VoidValue(d *Descriptor) Value {
	if d == nil || d.id != Void {
		panic("invalid void descriptor")
	}
	return Value{typ: d}
}
func Integer(d *Descriptor, n int64) (Value, error) {
	if d == nil || (d.id != Int2 && d.id != Int4 && d.id != Int8) {
		return Value{}, fmt.Errorf("invalid integer descriptor")
	}
	if d.id == Int2 && (n < -32768 || n > 32767) {
		return Value{}, sqlstate.New("22003", "smallint out of range")
	}
	if d.id == Int4 && (n < -2147483648 || n > 2147483647) {
		return Value{}, sqlstate.New("22003", "integer out of range")
	}
	return Value{typ: d, integer: n}, nil
}
func Boolean(d *Descriptor, b bool) Value {
	if d == nil || d.id != Bool {
		panic("invalid boolean descriptor")
	}
	return Value{typ: d, boolean: b}
}
func String(d *Descriptor, s string) Value {
	if d == nil ||
		(!IsCharacter(d.id) && !d.IsCitext() && d.id != CString && d.id != Refcursor && d.id != Name && d.id != Regclass && d.id != Regtype && d.id != Char) {
		panic("invalid string descriptor")
	}
	v := Value{typ: d, text: s}
	if (d.id == Regclass || d.id == Regtype) && len(s) != 0 && (len(s) == 1 || s[0] != '0') {
		// Keep unresolved regclass input text intact. Canonical identities also
		// carry an inline unsigned payload, validated once rather than per
		// sort comparison; integer marks that payload as valid (OID zero too).
		canonical := true
		for i := range len(s) {
			if s[i] < '0' || s[i] > '9' {
				canonical = false
				break
			}
		}
		if canonical {
			if oid, err := strconv.ParseUint(s, 10, 32); err == nil {
				v.oid, v.integer = uint32(oid), 1
				if d.id == Regtype {
					v.text = ""
				}
			}
		}
	}
	return v
}

// Names is a checked NAME[] result constructor through the generic payload.
func Names(d *Descriptor, names []string) (Value, error) {
	if d == nil || !d.IsArray() || d.element.ID() != Name {
		return Value{}, fmt.Errorf("invalid NAME[] descriptor")
	}
	elements := make([]Value, len(names))
	for i, name := range names {
		if err := ValidateTextInput(name); err != nil {
			return Value{}, err
		}
		if len(name) > 63 {
			return Value{}, fmt.Errorf("invalid NAME[] element")
		}
		elements[i] = String(d.element, name)
	}
	var dimensions []ArrayDimension
	if len(names) > 0 {
		dimensions = []ArrayDimension{{1, int32(len(names))}}
	}
	return ownedArray(d, dimensions, elements)
}
func (v Value) NamesOutput() (string, error) {
	if v.null || v.typ == nil || !v.typ.IsArray() || v.typ.Element().ID() != Name {
		return "", fmt.Errorf("not a NAME[] value")
	}
	return v.typ.Output(context.Background(), v)
}
func (v Value) Integer() (int64, error) {
	if v.null || v.typ == nil || (v.typ.id != Int2 && v.typ.id != Int4 && v.typ.id != Int8) {
		return 0, fmt.Errorf("not an integer value")
	}
	return v.integer, nil
}
func (v Value) Boolean() (bool, error) {
	if v.null || v.typ == nil || v.typ.id != Bool {
		return false, fmt.Errorf("not a boolean value")
	}
	return v.boolean, nil
}
func (v Value) Text() (string, error) {
	if v.null ||
		v.typ == nil ||
		(!IsCharacter(v.typ.id) &&
			!v.typ.IsCitext() &&
			v.typ.id != Refcursor &&
			v.typ.id != Name &&
			v.typ.id != Regclass &&
			v.typ.id != Regtype &&
			v.typ.id != Char) {
		return "", fmt.Errorf("not a text value")
	}
	if v.typ.id == Regtype {
		id, err := v.TypeOID()
		if err != nil {
			return "", err
		}
		return strconv.FormatUint(uint64(id), 10), nil
	}
	if v.typ.id == Regclass && v.integer == 1 && v.text == "" {
		return strconv.FormatUint(uint64(v.oid), 10), nil
	}
	return v.text, nil
}

func space(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v'
}
func trim(s string) string {
	for len(s) > 0 && space(s[0]) {
		s = s[1:]
	}
	for len(s) > 0 && space(s[len(s)-1]) {
		s = s[:len(s)-1]
	}
	return s
}
