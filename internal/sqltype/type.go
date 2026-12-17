// Package sqltype owns concrete type identity, immutable values and the bounded
// input, assignment and comparison providers used by the SQL engine.
package sqltype

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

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

func (d *Descriptor) Input(ctx context.Context, text string, typmod int32) (Value, error) {
	return d.InputWithEnvironment(ctx, text, typmod, InputEnvironment{})
}

func (d *Descriptor) InputWithEnvironment(ctx context.Context, text string, typmod int32, env InputEnvironment) (Value, error) {
	return d.inputWithPurpose(ctx, text, typmod, env, implicitTypeIO)
}

// InputEnteredTypeIO executes the same kernel for an authenticated explicit
// input routine whose actual body has already been entered by its SQL owner.
// Only this exact installed scalar leaf is suppressed, never child codecs.
func (d *Descriptor) InputEnteredTypeIO(ctx context.Context, text string, typmod int32, env InputEnvironment) (Value, error) {
	if !d.IsInstalledScalar() {
		return Value{}, fmt.Errorf("stuntgres: entered type input requires an exact installed scalar leaf")
	}
	return d.inputWithPurpose(ctx, text, typmod, env, enteredTypeIOLeaf)
}

func (d *Descriptor) inputWithPurpose(ctx context.Context, text string, typmod int32, env InputEnvironment, purpose typeIOPurpose) (Value, error) {
	if err := ctx.Err(); err != nil {
		return Value{}, err
	}
	if d.IsDomain() {
		if typmod != -1 {
			return Value{}, fmt.Errorf("invalid domain input modifier")
		}
		base := d.Usage().BaseUsage()
		value, err := base.Type.InputWithEnvironment(ctx, text, base.Typmod, env)
		if err != nil {
			return Value{}, err
		}
		if err := d.CheckDomainInput(ctx, value, env); err != nil {
			return Value{}, err
		}
		return d.Wrap(value)
	}
	// Dummy pseudo input routines report their SQL diagnostic without granting
	// the lookup-only identity ordinary datum or codec authority.
	if IsPseudo(d.id) && d.id != Void && d.id != Unknown && d.id != CString && d.id != Record {
		return Value{}, sqlstate.New("0A000", "cannot accept a value of type "+d.DiagnosticName())
	}
	if !d.Concrete() || !d.validTypmod(typmod) {
		return Value{}, fmt.Errorf("invalid input usage")
	}
	if env.ExactSnapshot && typmod >= 0 {
		value, err := d.inputWithPurpose(ctx, text, -1, env, purpose)
		if err != nil {
			return Value{}, err
		}
		target := d.Usage()
		target.Typmod = typmod
		plan, err := PlanCoercion(d.Usage(), target, Assignment)
		if err != nil {
			return Value{}, err
		}
		return plan.Apply(ctx, value, env, OutputEnvironment{})
	}
	if purpose != enteredTypeIOLeaf && env.TypeIO != nil && d.IsInstalledScalar() {
		body, err := env.TypeIO.EnterTypeIO(ctx, d, TypeIOInput)
		if err != nil {
			return Value{}, err
		}
		defer body.Leave()
	}
	if c := d.installedCodec(); c != nil && c.noIO {
		return c.input(d, ctx, text, typmod, env)
	}
	if d.IsCatalogVector() {
		if err := ValidateTextInput(text); err != nil {
			return Value{}, err
		}
		return d.catalogVectorInput(ctx, text)
	}
	if d.IsArray() {
		if err := ValidateTextInput(text); err != nil {
			return Value{}, err
		}
		return d.arrayInput(ctx, text, typmod, env)
	}
	if d.IsDeferredRecord() {
		return Value{}, sqlstate.New("0A000", "input of anonymous composite types is not implemented")
	}
	if d.IsComposite() {
		if err := validateCompositeInput(ctx, text); err != nil {
			return Value{}, err
		}
		// A negative typmod carries no anonymous record declaration. JSON's
		// fixed RECORD formal may transport NULL on an occurrence-owned shape,
		// but record_in cannot decode text without a named/registered layout.
		if d.id == Record && typmod < 0 {
			return Value{}, sqlstate.New("0A000", "input of anonymous composite types is not implemented")
		}
		return d.compositeInput(ctx, text, env)
	}
	if IsStatisticsType(d.id) {
		return Value{}, sqlstate.New("0A000", "cannot accept a value of type "+d.name)
	}
	if d.id == PgNodeTree {
		return Value{}, sqlstate.New("0A000", "cannot accept a value of type pg_node_tree")
	}
	if d.id == XML {
		return XMLInput(ctx, d, text, env.XMLMode, env)
	}
	if IsFTS(d.id) ||
		d.IsInstalledScalar() ||
		IsCharacter(d.id) ||
		d.id == Char ||
		d.id == Refcursor ||
		d.id == Name ||
		d.id == JSON ||
		d.id == JSONB ||
		d.id == JSONPath {
		if err := ValidateTextInput(text); err != nil {
			return Value{}, err
		}
	} else if !utf8.ValidString(text) || strings.IndexByte(text, 0) >= 0 {
		return Value{}, sqlstate.New("22P02", "invalid textual input")
	}
	if d.IsEnum() {
		return d.enumInput(text, env)
	}
	if c := d.installedCodec(); c != nil {
		return c.input(d, ctx, text, typmod, env)
	}
	if d.IsRange() {
		return d.rangeInput(ctx, text, env)
	}
	if d.IsMultirange() {
		return d.multirangeInput(ctx, text, env)
	}
	switch d.id {
	case Path:
		return d.pathInput(text)
	case Polygon:
		return d.polygonInput(ctx, text)
	case Line:
		return d.lineInput(text, env)
	case Lseg:
		return d.lsegInput(text)
	case Point:
		return d.pointInput(text)
	case Box:
		return d.geometryInput(text, env)
	case TSVector, TSQuery:
		return d.ftsInput(ctx, text, env)
	case Tid:
		return d.tidInput(ctx, text)
	case Macaddr:
		return d.macaddrInput(ctx, text)
	case Macaddr8:
		return d.macaddr8Input(ctx, text)
	case ACLItem:
		return d.aclitemInput(ctx, text, env)
	case Inet, Cidr:
		return d.networkInput(text)
	case Money:
		return d.moneyInput(text, env.MonetaryLocale)
	case Bit, VarBit:
		return d.bitInput(text, typmod)
	case JSON:
		return d.jsonInput(ctx, text)
	case JSONB:
		return d.jsonInput(ctx, text)
	case JSONPath:
		return d.jsonpathInput(ctx, text)
	case Void:
		return VoidValue(d), nil
	case PgSnapshot, TxidSnapshot:
		return d.snapshotInput(text)
	case PgLSN:
		return d.pgLSNInput(text)
	case Oid, Xid, Cid, Xid8:
		return d.oidInput(text)
	case Char:
		if len(text) == 4 && text[0] == '\\' && text[1] >= '0' && text[1] <= '7' && text[2] >= '0' && text[2] <= '7' && text[3] >= '0' && text[3] <= '7' {
			value := byte((text[1]-'0')<<6 | (text[2]-'0')<<3 | (text[3] - '0'))
			if value == 0 {
				return String(d, ""), nil
			}
			return String(d, string([]byte{value})), nil
		}
		if len(text) > 1 {
			text = text[:1]
		}
		return String(d, text), nil
	case Name:
		return String(d, clipName(text)), nil
	case Bytea:
		return d.byteaInput(ctx, text)
	case UUID:
		return d.uuidInput(text)
	case Date:
		return d.civilInput(text, typmod, env)
	case Time, Timetz:
		return d.timeInput(text, typmod, env)
	case Interval:
		return d.intervalInput(ctx, text, typmod, env)
	case Numeric:
		return d.numericInput(text, typmod)
	case Timestamp, Timestamptz:
		return d.civilInput(text, typmod, env)
	case Refcursor, CString:
		return String(d, text), nil
	case Text, BPChar, VarChar:
		return sizeCharacter(String(d, text), typmod, false)
	case Regconfig, Regdictionary:
		return regTSInput(ctx, d, text, env)
	case Regoper, Regoperator:
		if env.Operator == nil {
			return Value{}, fmt.Errorf("operator input lacks catalog authority")
		}
		var id uint32
		var err error
		if d.id == Regoper {
			id, err = env.Operator.ResolveRegoper(ctx, text)
		} else {
			id, err = env.Operator.ResolveRegoperator(ctx, text)
		}
		if err != nil {
			return Value{}, err
		}
		return OperatorValue(d, id)
	case Regproc, Regprocedure:
		if env.Regproc == nil {
			return Value{}, fmt.Errorf("routine alias input lacks catalog authority")
		}
		var n uint32
		var err error
		if d.id == Regprocedure {
			n, err = env.Regproc.ResolveRegprocedure(ctx, text)
		} else {
			n, err = env.Regproc.ResolveRegproc(ctx, text)
		}
		if err != nil {
			return Value{}, err
		}
		return RegprocValue(d, n)
	case Regtype:
		if env.Regtype == nil {
			return Value{}, fmt.Errorf("regtype input lacks catalog authority")
		}
		n, err := env.Regtype.ResolveRegtype(ctx, text)
		if err != nil {
			return Value{}, err
		}
		return RegtypeValue(d, n)
	case Regrole:
		return d.regroleInput(ctx, text, env)
	case Regcollation, Regnamespace:
		return d.regObjectInput(ctx, text, env)
	case Regclass:
		if env.Regclass != nil {
			n, err := env.Regclass.ResolveRegclass(ctx, text)
			if err != nil {
				return Value{}, err
			}
			return String(d, strconv.FormatUint(uint64(n), 10)), nil
		}
		n, err := strconv.ParseUint(text, 10, 32)
		if err != nil {
			return Value{}, fmt.Errorf("regclass input lacks catalog authority")
		}
		return String(d, strconv.FormatUint(n, 10)), nil
	case Bool:
		s := strings.ToLower(trim(text))
		if s == "1" {
			return Boolean(d, true), nil
		}
		if s == "0" {
			return Boolean(d, false), nil
		}
		if s != "" && s != "o" {
			for _, p := range []string{"true", "yes", "on"} {
				if strings.HasPrefix(p, s) {
					return Boolean(d, true), nil
				}
			}
			for _, p := range []string{"false", "no", "off"} {
				if strings.HasPrefix(p, s) {
					return Boolean(d, false), nil
				}
			}
		}
		return Value{}, sqlstate.New("22P02", fmt.Sprintf("invalid input syntax for type boolean: \"%s\"", text))
	case Int2, Int4, Int8:
		return d.integerInput(text)
	case Circle:
		return d.circleInput(text)
	case Float4, Float8:
		return d.floatInput(text)
	}
	return Value{}, fmt.Errorf("missing input provider")
}

func digit(c byte, base uint64) (uint64, bool) {
	var n uint64
	switch {
	case c >= '0' && c <= '9':
		n = uint64(c - '0')
	case c >= 'a' && c <= 'f':
		n = uint64(c - 'a' + 10)
	case c >= 'A' && c <= 'F':
		n = uint64(c - 'A' + 10)
	default:
		return 0, false
	}
	return n, n < base
}

func (d *Descriptor) integerInput(text string) (Value, error) {
	name, limit := "integer", uint64(2147483648)
	if d.id == Int2 {
		name, limit = "smallint", 32768
	}
	if d.id == Int8 {
		name, limit = "bigint", uint64(1)<<63
	}
	invalid := func() (Value, error) {
		return Value{}, sqlstate.New("22P02", fmt.Sprintf("invalid input syntax for type %s: \"%s\"", name, text))
	}
	overflow := func() (Value, error) {
		return Value{}, sqlstate.New("22003", fmt.Sprintf("value \"%s\" is out of range for type %s", text, name))
	}
	s := text
	for len(s) > 0 && space(s[0]) {
		s = s[1:]
	}
	negative := false
	if len(s) > 0 && (s[0] == '+' || s[0] == '-') {
		negative, s = s[0] == '-', s[1:]
	}
	base, prefixed := uint64(10), false
	if len(s) >= 2 && s[0] == '0' {
		switch s[1] {
		case 'x', 'X':
			base, prefixed = 16, true
		case 'o', 'O':
			base, prefixed = 8, true
		case 'b', 'B':
			base, prefixed = 2, true
		}
		if prefixed {
			s = s[2:]
		}
	}
	var n uint64
	digits, previous := 0, false
	for i := range len(s) {
		c := s[i]
		if c == '_' {
			if (!previous && !(prefixed && i == 0)) || i+1 == len(s) {
				return invalid()
			}
			if _, ok := digit(s[i+1], base); !ok {
				return invalid()
			}
			previous = false
			continue
		}
		v, ok := digit(c, base)
		if !ok {
			if digits == 0 {
				return invalid()
			}
			rest := s[i:]
			for len(rest) > 0 && space(rest[0]) {
				rest = rest[1:]
			}
			if rest != "" {
				return invalid()
			}
			break
		}
		// Match release parsing order: check the accumulated prefix before
		// multiplying, then reject final range only after trailing syntax.
		if n > limit/base {
			return overflow()
		}
		n = n*base + v
		digits++
		previous = true
	}
	if digits == 0 {
		return invalid()
	}
	if n > limit || !negative && n == limit {
		return overflow()
	}
	value := int64(n)
	if negative {
		value = -value
	}
	return Integer(d, value)
}

func (d *Descriptor) Output(ctx context.Context, v Value) (string, error) {
	return d.OutputWithEnvironment(ctx, v, OutputEnvironment{})
}

func (d *Descriptor) OutputWithEnvironment(ctx context.Context, v Value, env OutputEnvironment) (string, error) {
	return d.outputWithPurpose(ctx, v, env, implicitTypeIO)
}

// OutputEnteredTypeIO is the output counterpart of InputEnteredTypeIO. The
// explicit routine owner, not a recursive array/domain/composite wrapper, owns
// the already-entered leaf.
func (d *Descriptor) OutputEnteredTypeIO(ctx context.Context, v Value, env OutputEnvironment) (string, error) {
	if !d.IsInstalledScalar() {
		return "", fmt.Errorf("stuntgres: entered type output requires an exact installed scalar leaf")
	}
	return d.outputWithPurpose(ctx, v, env, enteredTypeIOLeaf)
}

func (d *Descriptor) outputWithPurpose(ctx context.Context, v Value, env OutputEnvironment, purpose typeIOPurpose) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if d == nil || v.typ != d || v.null {
		return "", fmt.Errorf("invalid output value")
	}
	if purpose != enteredTypeIOLeaf && env.TypeIO != nil && d.IsInstalledScalar() {
		body, err := env.TypeIO.EnterTypeIO(ctx, d, TypeIOOutput)
		if err != nil {
			return "", err
		}
		defer body.Leave()
	}
	if d.id == AnyArray && d.Usage().CatalogNullUsage() {
		return v.statisticArrayOutput(ctx, env)
	}
	if d.id == PgDDLCommand {
		return "", sqlstate.New("0A000", "cannot display a value of type pg_ddl_command")
	}
	if c := d.installedCodec(); c != nil && c.noIO {
		return c.output(d, ctx, v, env)
	}
	if d.IsDomain() {
		v.typ = d.BaseType()
		return v.typ.OutputWithEnvironment(ctx, v, env)
	}
	if d.id == XML {
		return d.xmlOutput(ctx, v, env, false)
	}
	if IsStatisticsType(d.id) {
		return d.statisticsOutput(ctx, v, env)
	}
	if d.IsCatalogVector() {
		return d.catalogVectorOutput(ctx, v)
	}
	if d.IsArray() {
		return d.arrayOutput(ctx, v, env)
	}
	if d.IsDeferredRecord() && v.compositePayload() != nil && v.compositePayload().shape != nil {
		v.typ = v.compositePayload().shape
		return v.typ.OutputWithEnvironment(ctx, v, env)
	}
	if d.IsComposite() {
		return d.compositeOutput(ctx, v, env)
	}
	if d.IsEnum() {
		return d.enumOutput(v)
	}
	if c := d.installedCodec(); c != nil {
		return c.output(d, ctx, v, env)
	}
	if d.IsRange() {
		return v.rangeOutput(ctx, env)
	}
	if d.IsMultirange() {
		return v.multirangeOutput(ctx, env)
	}
	switch d.id {
	case Path:
		return pathOutput(v, env)
	case Polygon:
		return d.polygonOutput(ctx, v, env)
	case Box, Point, Line, Lseg:
		return d.geometryOutput(v, env)
	case Circle:
		return circleOutput(v.circlePayload(), env), nil
	case TSVector, TSQuery:
		return d.ftsOutput(v)
	case Tid:
		return tidOutput(v)
	case Macaddr:
		return macaddrOutput(v)
	case Macaddr8:
		return macaddr8Output(v)
	case ACLItem:
		return v.aclitemOutput(env)
	case Inet, Cidr:
		if !v.network.valid(d.id == Cidr) {
			return "", fmt.Errorf("invalid network value")
		}
		return v.network.output(d.id == Cidr), nil
	case Money:
		return moneyOutput(v.integer, env.MonetaryLocale), nil
	case Bit, VarBit:
		return v.text, nil
	case PgNodeTree:
		if v.treeKey {
			return v.text, nil
		}
		if v.treePayload() == nil {
			return "", fmt.Errorf("missing structural tree payload")
		}
		return v.treePayload().output(ctx)
	case Void:
		return "", nil
	case Oid, Xid, Cid:
		return strconv.FormatUint(uint64(v.oid), 10), nil
	case PgSnapshot, TxidSnapshot:
		s, err := v.Snapshot()
		if err != nil {
			return "", err
		}
		return s.String(), nil
	case PgLSN:
		return pgLSNOutput(uint64(v.integer)), nil
	case Xid8:
		return strconv.FormatUint(uint64(v.integer), 10), nil
	case Bytea:
		return byteaOutput(v.text, env.ByteaOutput)
	case UUID:
		return uuidOutput(v.uuid), nil
	case Date:
		return dateStyledOutput(v.integer, env.DateStyle), nil
	case Time:
		return timeOutput(v.integer), nil
	case Timetz:
		return timeOutput(v.integer) + zoneOffsetOutput(-v.west), nil
	case Interval:
		return intervalOutput(v, env.IntervalStyle)
	case Numeric:
		return numericOutput(v), nil
	case Timestamp:
		return timestampStyledOutput(v.integer, env.DateStyle, "", 0, false), nil
	case Timestamptz:
		return timestamptzOutput(v.integer, env), nil
	case Int2, Int4, Int8:
		return strconv.FormatInt(v.integer, 10), nil
	case Float4, Float8:
		return floatOutputWithEnvironment(v.floating, d.id, env), nil
	case Char:
		if len(v.text) > 0 && v.text[0] >= 128 {
			return fmt.Sprintf("\\%03o", v.text[0]), nil
		}
		return v.text, nil
	case Regtype:
		id, err := v.TypeOID()
		if err != nil {
			return "", err
		}
		if env.Regtype != nil {
			return env.Regtype.FormatRegtype(id)
		}
		return strconv.FormatUint(uint64(id), 10), nil
	case Regrole:
		id, err := v.RoleOID()
		if err != nil {
			return "", err
		}
		if env.Regrole != nil {
			return env.Regrole.FormatRegrole(id)
		}
		return strconv.FormatUint(uint64(id), 10), nil
	case Regconfig, Regdictionary:
		id, err := v.RegTSOID()
		if err != nil {
			return "", err
		}
		if id == 0 || env.RegTS == nil {
			return regTSNumericOutput(id), nil
		}
		if d.id == Regconfig {
			return env.RegTS.FormatRegconfig(id)
		}
		return env.RegTS.FormatRegdictionary(id)
	case Regoper, Regoperator:
		id, err := v.OperatorOID()
		if err != nil {
			return "", err
		}
		if env.Operator == nil {
			return strconv.FormatUint(uint64(id), 10), nil
		}
		if d.id == Regoper {
			return env.Operator.FormatRegoper(id)
		}
		return env.Operator.FormatRegoperator(id)
	case Regcollation, Regnamespace:
		return d.regObjectOutput(v, env)
	case Regproc, Regprocedure:
		id, err := v.ProcedureOID()
		if err != nil {
			return "", err
		}
		if env.Regproc == nil {
			return "", fmt.Errorf("missing regproc output snapshot")
		}
		if d.id == Regprocedure {
			return env.Regproc.FormatRegprocedure(id)
		}
		return env.Regproc.FormatRegproc(id)
	case Regclass:
		if env.Regclass != nil {
			if v.integer == 1 {
				return env.Regclass.FormatRegclass(v.oid)
			}
			n, err := strconv.ParseUint(v.text, 10, 32)
			if err != nil {
				return "", err
			}
			return env.Regclass.FormatRegclass(uint32(n))
		}
		return v.Text()
	case Refcursor, Text, BPChar, VarChar, Name, JSON, CString:
		return v.text, nil
	case JSONB:
		if v.jsonbPayload() == nil {
			return "", fmt.Errorf("missing JSONB payload")
		}
		return v.text, nil
	case JSONPath:
		if v.jsonpathPayload() == nil {
			return "", fmt.Errorf("missing JSONPath payload")
		}
		return v.text, nil
	case Bool:
		if v.boolean {
			return "t", nil
		}
		return "f", nil
	}
	return "", fmt.Errorf("missing output provider")
}
func (d *Descriptor) SQLLiteral(ctx context.Context, v Value) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if v.typ != d || !d.Concrete() {
		return "", fmt.Errorf("invalid literal value")
	}
	if v.null {
		if IsSnapshot(d.BaseType().id) {
			return "NULL::" + d.BaseType().name, nil
		}
		if d.BaseType().id == PgLSN {
			return "NULL::pg_lsn", nil
		}
		if IsNetwork(d.BaseType().id) || d.BaseType().id == Tid || d.BaseType().id == Macaddr || d.BaseType().id == Macaddr8 {
			return "CAST(NULL AS " + d.BaseType().SQLName() + ")", nil
		}
		if d.BaseType().id == Money {
			return "CAST(NULL AS money)", nil
		}
		return "NULL", nil
	}
	if d.IsDomain() {
		v.typ = d.BaseType()
		return v.typ.SQLLiteral(ctx, v)
	}
	if d.id == XML {
		return xmlLiteral(ctx, v)
	}
	if d.IsComposite() {
		text, err := d.compositeOutput(ctx, v, OutputEnvironment{})
		if err != nil {
			return "", err
		}
		return QuoteLiteral(text), nil
	}
	if d.IsCatalogVector() {
		text, err := d.catalogVectorOutput(ctx, v)
		if err != nil {
			return "", err
		}
		return "'" + text + "'", nil
	}
	if d.IsArray() || d.IsEnum() {
		var text string
		var err error
		if d.IsArray() {
			text, err = arrayPayloadOutput(ctx, v, d.element, OutputEnvironment{}, d.IsBuiltinGeometryCompanion())
		} else {
			text, err = d.enumOutput(v)
		}
		if err != nil {
			return "", err
		}
		return QuoteLiteral(text), nil
	}
	if d.IsRange() || d.IsMultirange() {
		text, err := d.Output(ctx, v)
		if err != nil {
			return "", err
		}
		return QuoteLiteral(text), nil
	}
	if c := d.installedCodec(); c != nil {
		if c.sqlLiteral != nil {
			return c.sqlLiteral(d, v)
		}
		text, err := c.output(d, ctx, v, OutputEnvironment{})
		if err != nil {
			return "", err
		}
		if c.literal == literalEscaped {
			return QuoteLiteral(text), nil
		}
		return "'" + text + "'", nil
	}
	switch d.id {
	case Path:
		text, err := formatPath(v, OutputEnvironment{}, true)
		if err != nil {
			return "", err
		}
		return "'" + text + "'", nil
	case Polygon:
		text, err := d.formatPolygon(ctx, v, OutputEnvironment{}, true)
		if err != nil {
			return "", err
		}
		return "'" + text + "'", nil
	case Box, Point, Line, Lseg:
		text, err := d.geometryOutput(v, OutputEnvironment{})
		if err != nil {
			return "", err
		}
		return "'" + text + "'", nil
	case Circle:
		if v.circlePayload().radius < 0 {
			return circleConstructorLiteral(v.circlePayload()), nil
		}
		return "'" + circleOutput(v.circlePayload(), OutputEnvironment{}) + "'", nil
	case TSVector, TSQuery:
		text, err := d.ftsOutput(v)
		if err != nil {
			return "", err
		}
		if d.id == TSQuery {
			text, err = v.ftsQueryPayload().InputText(ctx)
			if err != nil {
				return "", err
			}
		}
		return QuoteLiteral(text), nil
	case Tid:
		text, err := tidOutput(v)
		if err != nil {
			return "", err
		}
		return "TID '" + text + "'", nil
	case Macaddr:
		text, err := macaddrOutput(v)
		if err != nil {
			return "", err
		}
		return "MACADDR '" + text + "'", nil
	case Macaddr8:
		text, err := macaddr8Output(v)
		if err != nil {
			return "", err
		}
		return "MACADDR8 '" + text + "'", nil
	case Inet, Cidr:
		text, err := d.Output(ctx, v)
		if err != nil {
			return "", err
		}
		return d.sql + " '" + text + "'", nil
	case Money:
		return "MONEY '" + moneyOutput(v.integer, Locale{}) + "'", nil
	case Bit, VarBit:
		return "B'" + v.text + "'", nil
	case Bytea:
		return byteaHex(v.text, true), nil
	case UUID:
		return "'" + uuidOutput(v.uuid) + "'", nil
	case Date:
		return "'" + dateOutput(v.integer) + "'", nil
	case Time:
		return "'" + timeOutput(v.integer) + "'", nil
	case Timetz:
		return timetzSQLLiteral(v), nil
	case Timestamptz:
		if v.integer == timestampEnd {
			return "TIMESTAMPTZ(0) '294276-12-31 23:59:59.999999+00'", nil
		}
		return "'" + timestamptzOutput(v.integer, OutputEnvironment{}) + "'", nil
	case Interval:
		return "INTERVAL '" + intervalCanonical(v) + "'", nil
	case Timestamp:
		if v.integer == timestampEnd {
			return "TIMESTAMP(0) '294276-12-31 23:59:59.999999'", nil
		}
		return "'" + timestampOutput(v.integer) + "'", nil
	case Char:
		text, err := d.Output(ctx, v)
		if err != nil {
			return "", err
		}
		return QuoteLiteral(text), nil
	case Regtype:
		id, err := v.TypeOID()
		if err != nil {
			return "", err
		}
		return "'" + strconv.FormatUint(uint64(id), 10) + "'", nil
	case Regrole:
		id, err := v.RoleOID()
		if err != nil {
			return "", err
		}
		return "'" + strconv.FormatUint(uint64(id), 10) + "'", nil
	case Regconfig, Regdictionary:
		id, err := v.RegTSOID()
		if err != nil {
			return "", err
		}
		return "'" + regTSNumericOutput(id) + "'", nil
	case Regoper, Regoperator:
		id, err := v.OperatorOID()
		if err != nil {
			return "", err
		}
		return "'" + strconv.FormatUint(uint64(id), 10) + "'", nil
	case Regcollation, Regnamespace:
		id, err := v.ObjectOID()
		if err != nil {
			return "", err
		}
		return "'" + strconv.FormatUint(uint64(id), 10) + "'", nil
	case Regproc, Regprocedure:
		id, err := v.ProcedureOID()
		if err != nil {
			return "", err
		}
		return "'" + strconv.FormatUint(uint64(id), 10) + "'", nil
	case Regclass:
		text, err := v.Text()
		if err != nil {
			return "", err
		}
		return QuoteLiteral(text), nil
	case Refcursor, Text, BPChar, VarChar, Name, JSON, CString:
		return QuoteLiteral(v.text), nil
	case JSONB, JSONPath:
		text, err := d.Output(ctx, v)
		if err != nil {
			return "", err
		}
		return QuoteLiteral(text), nil
	case PgLSN:
		return "'" + pgLSNOutput(uint64(v.integer)) + "'::pg_lsn", nil
	case PgSnapshot, TxidSnapshot:
		s, err := v.Snapshot()
		if err != nil {
			return "", err
		}
		return "'" + s.String() + "'::" + d.BaseType().name, nil
	case Oid, Xid, Cid, Xid8, Float4, Float8, Numeric:
		text, err := d.Output(ctx, v)
		if err != nil {
			return "", err
		}
		return "'" + text + "'", nil
	case Bool:
		if v.boolean {
			return "TRUE", nil
		}
		return "FALSE", nil
	}
	return d.Output(ctx, v)
}

type Comparison struct {
	left, right            *Descriptor
	defaultBtreeOpclass    uint32
	orderingBound          bool
	orderingSupport        IndexSupport // Flat installed kernel provenance; original declarations belong to the owning sort capture.
	inputCollation         CollationRef
	collationIndeterminate bool
	element                *Comparison
	composite              *compositeComparison
	missingEquality        bool
	missingOrdering        bool
}

// DefaultBtreeOpclass identifies the provider admitted by BindOrdering.
// Comparisons bound for scalar equality do not imply an ordering provider.
func (p Comparison) DefaultBtreeOpclass() uint32 { return p.defaultBtreeOpclass }

// OrderingBound distinguishes an admitted sort provider from plain comparison.
// Occurrence records and bounded vector sorting have no physical index opclass.
func (p Comparison) OrderingBound() bool { return p.orderingBound }

// VisitIndexSupports visits only callbacks retained by this comparison graph.
// It is metadata-only; initialization never invokes an unused support member.
func (p Comparison) VisitIndexSupports(visit func(IndexSupport, uint16) error) error {
	if p.orderingSupport.Member != 0 {
		if err := visit(p.orderingSupport, 1); err != nil {
			return err
		}
	}
	if p.element != nil {
		if err := p.element.VisitIndexSupports(visit); err != nil {
			return err
		}
	}
	if p.composite != nil {
		for _, field := range p.composite.fields {
			if field.err == nil && !field.typeMismatch {
				if err := field.operands.VisitIndexSupports(visit); err != nil {
					return err
				}
			}
		}
	}
	if p.left != nil {
		if r := p.left.BaseType().RangeType(); r != nil && r.customRange != nil {
			if support := r.customRange.Ordering.Support(); support.Member != 0 {
				if err := visit(support, 1); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// CaptureIndexSupports maps only executable ordering leaves. Containers keep
// their native wrapper and borrow each selected child at the actual comparison.
func (p Comparison) CaptureIndexSupports(selectSupport func(Usage) (IndexSupport, error)) (Comparison, error) {
	if p.element != nil {
		element, err := p.element.CaptureIndexSupports(selectSupport)
		if err != nil {
			return Comparison{}, err
		}
		p.element = &element
	} else if p.composite != nil {
		copy := *p.composite
		copy.fields = append([]compositeFieldComparison(nil), copy.fields...)
		for i, field := range copy.fields {
			if field.err != nil || field.typeMismatch {
				continue
			}
			child, err := field.operands.CaptureIndexSupports(selectSupport)
			if err != nil {
				return Comparison{}, err
			}
			copy.fields[i].operands = child
		}
		p.composite = &copy
	} else if p.left == p.right && !p.missingOrdering && p.left != nil {
		base := p.left.BaseType()
		if base.IsCube() || base.IsHstore() || base.IsLtree() || base.IsISN() {
			usage := p.left.Usage()
			usage.Collation = p.inputCollation
			support, err := selectSupport(usage)
			if err != nil {
				return Comparison{}, err
			}
			p.orderingSupport = support
		}
	}
	return p, nil
}

// OrderingFor checks exact operand-generation and collation ownership before
// transporting a captured ordering; a type capability alone is insufficient.
func (p Comparison) OrderingFor(u Usage) bool {
	return u.Type != nil && u.Type.Concrete() && u.validCollation() &&
		p.left == u.Type && p.right == u.Type && p.inputCollation == u.Collation &&
		p.orderingBound && !p.missingOrdering && !p.collationIndeterminate
}

// InputCollation is the retained comparison authority, independent of BOOL
// result metadata. The flag defers implicit conflicts until a comparison occurs.
func (p Comparison) InputCollation() (CollationRef, bool) {
	return p.inputCollation, p.collationIndeterminate
}

// BindOrdering validates the actual builtin provider and bounded C collation
// before any rows are read, including empty and all-NULL inputs.
func BindOrdering(u Usage) (Comparison, error) {
	if !u.Type.Concrete() {
		return Comparison{}, fmt.Errorf("invalid ordering usage")
	}
	if !u.validCollation() {
		return Comparison{}, fmt.Errorf("invalid ordering collation")
	}
	if u.Type.BaseType().IsCatalogVector() ||
		u.Type.id == Record && u.Type.IsComposite() ||
		u.Type.id == RecordArray && u.Type.IsArray() && u.Type.Element().id == Record && u.Type.Element().IsComposite() {
		p, err := BindComparison(u.Type, u.Type, u.Collation, false)
		if err != nil {
			return Comparison{}, err
		}
		p.orderingBound = true
		return p, nil
	}
	if u.Type.BaseType().IsArray() {
		// Every array orders through the element type's default btree
		// comparison, so the released default array_ops class carries the
		// authority. A missing element comparator stays a demand-time 42883.
		class, ok := DefaultIndexClass(u.Type)
		if !ok || class.OID() == 0 {
			return Comparison{}, fmt.Errorf("invalid ordering class identity")
		}
		p, err := BindComparison(u.Type, u.Type, u.Collation, false)
		if err != nil {
			return Comparison{}, err
		}
		p.orderingBound, p.defaultBtreeOpclass = true, class.OID()
		return p, nil
	}
	if u.Type.BaseType().id == Box ||
		u.Type.BaseType().id == Point ||
		u.Type.BaseType().id == Line ||
		u.Type.BaseType().id == Lseg ||
		u.Type.BaseType().id == Path ||
		u.Type.BaseType().id == JSON ||
		u.Type.BaseType().id == JSONPath ||
		u.Type.BaseType().id == Xid ||
		u.Type.BaseType().id == Cid {
		return Comparison{}, &sqlstate.Error{
			Severity:            "ERROR",
			SeverityUnlocalized: "ERROR",
			Code:                "42883",
			Message:             "could not identify an ordering operator for type " + u.Type.DiagnosticName(),
			Hint:                "Use an explicit ordering operator or modify the query.",
		}
	}
	if !u.Type.BaseType().IsEnum() {
		switch u.Type.BaseType().id {
		case Bool,
			BPChar,
			Bytea,
			Char,
			Date,
			Float4,
			Float8,
			Int2,
			Int4,
			Int8,
			Money,
			Interval,
			Name,
			Numeric,
			Oid,
			Regclass,
			Regtype,
			Regproc,
			Regprocedure,
			Regrole,
			Regoper,
			Regoperator,
			Regcollation,
			Regnamespace,
			Regconfig,
			Regdictionary,
			Text,
			VarChar,
			Time,
			Timestamp,
			Timestamptz,
			Timetz,
			UUID,
			JSONB,
			Inet,
			Cidr,
			Xid8,
			PgLSN,
			Tid,
			Macaddr,
			PgNodeTree:
		default:
			message := "could not identify an ordering operator for type " + u.Type.DiagnosticName()
			return Comparison{}, &sqlstate.Error{
				Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42883",
				Message: message,
				Hint:    "Use an explicit ordering operator or modify the query.",
			}
		}
	}
	class, ok := DefaultIndexClass(u.Type)
	if !ok || class.OID() == 0 {
		return Comparison{}, fmt.Errorf("invalid ordering class identity")
	}
	if u.Type.BaseType().id == PgNodeTree && u.Collation.ID == 0 {
		u.Collation = CollationRef{ID: 100}
	}
	return Comparison{left: u.Type, right: u.Type, defaultBtreeOpclass: class.OID(), orderingBound: true, inputCollation: u.Collation}, nil
}

func (p Comparison) SessionDependent() bool {
	return p.left != nil &&
		p.right != nil &&
		p.left.BaseType().id != p.right.BaseType().id &&
		(p.left.BaseType().id == Timestamptz || p.right.BaseType().id == Timestamptz)
}

// checkComparisonTypes validates SQL operand compatibility during analysis,
// before contextual input conversion. Array signatures are independent of
// demand-driven element capabilities; BindComparison retains their authority.
func checkComparisonTypes(left, right *Descriptor) error {
	_, err := bindComparisonTypes(left, right)
	return err
}

// checkComparisonOperator separates SQL operator admission from datum providers.
func checkComparisonOperator(operator ComparisonOperator, left, right *Descriptor) error {
	_, err := ResolveComparison(operator, left, right)
	return err
}

func BindComparison(left, right *Descriptor, collation CollationRef, indeterminate bool) (Comparison, error) {
	p, err := bindComparisonTypes(left, right)
	if err != nil {
		return p, err
	}
	collatable := left.Usage().Collation.ID != 0 || right.Usage().Collation.ID != 0
	if collatable && !collation.Valid() || !collatable && (collation != (CollationRef{}) || indeterminate) {
		return Comparison{}, fmt.Errorf("invalid comparison collation")
	}
	p.inputCollation, p.collationIndeterminate = collation, indeterminate
	if left.BaseType().IsArray() {
		p.element, err = bindArrayComparisonElement(left.BaseType(), collation, indeterminate)
		if err != nil {
			return Comparison{}, err
		}
	}
	if left.BaseType().IsComposite() && right.BaseType().IsComposite() {
		p.composite = bindCompositeComparison(left, right, collation, indeterminate)
	}
	return p, nil
}

func bindComparisonTypes(left, right *Descriptor) (Comparison, error) {
	p := Comparison{left: left, right: right}
	if !left.Concrete() || !right.Concrete() {
		return p, fmt.Errorf("invalid comparison usage")
	}
	if left.BaseType().IsComposite() || right.BaseType().IsComposite() || left.IsDeferredRecord() || right.IsDeferredRecord() {
		if !(left.BaseType().IsComposite() || left.IsDeferredRecord()) || !(right.BaseType().IsComposite() || right.IsDeferredRecord()) {
			return p, sqlstate.New("42883", "incompatible comparison operands")
		}
		return p, nil
	}
	if left.BaseType().IsArray() || right.BaseType().IsArray() {
		if !left.BaseType().IsArray() || left.BaseType() != right.BaseType() {
			return p, sqlstate.New("42883", "incompatible comparison operands")
		}
		return p, nil
	}
	// Enum operators are polymorphic over actual enum types. Domains are not
	// enum inputs, even when both operands name the same domain over an enum.
	if left.BaseType().IsEnum() || right.BaseType().IsEnum() {
		if !left.IsEnum() || !right.IsEnum() || left != right {
			return p, sqlstate.New("42883", "incompatible comparison operands")
		}
		return p, nil
	}
	if left.IsDomain() || right.IsDomain() {
		_, err := bindComparisonTypes(left.BaseType(), right.BaseType())
		return p, err
	}
	if left.id == JSON || right.id == JSON || left.id == JSONPath || right.id == JSONPath {
		return p, sqlstate.New("42883", "incompatible comparison operands")
	}
	if left.IsRange() || right.IsRange() || left.IsMultirange() || right.IsMultirange() {
		if left != right {
			return p, sqlstate.New("42883", "incompatible comparison operands")
		}
		return p, nil
	}
	if left.IsISN() || right.IsISN() {
		if isnPair(isnRole(left), isnRole(right)) {
			return p, nil
		}
		return p, sqlstate.New("42883", "incompatible comparison operands")
	}
	if IsTransactionIdentifier(left.id) || IsTransactionIdentifier(right.id) {
		if left == right || left.id == Xid && right.id == Int4 {
			return p, nil
		}
		return p, sqlstate.New("42883", "incompatible comparison operands")
	}
	if IsNetwork(left.id) && IsNetwork(right.id) {
		return p, nil
	}
	if dateTimestampType(left.id) && dateTimestampType(right.id) {
		return p, nil
	}
	if IsCharacter(left.id) && IsCharacter(right.id) {
		return p, nil
	}
	if left.id == Name && right.id == Text || left.id == Text && right.id == Name {
		return p, nil
	}
	if exactNumber(left.id) && exactNumber(right.id) {
		return p, nil
	}
	if (isFloat(left.id) && numericFloatOperand(right.id)) || (isFloat(right.id) && numericFloatOperand(left.id)) {
		return p, nil
	}
	if left.id == Box && right.id == Box || left.id == Lseg && right.id == Lseg {
		return p, nil
	}
	if left == right {
		equality, ordering := ComparisonCapabilities(left)
		if equality || ordering {
			p.missingOrdering = !ordering
			return p, nil
		}
	}
	return p, sqlstate.New("42883", "incompatible comparison operands")
}
func (p Comparison) Compare(ctx context.Context, a, b Value, input InputEnvironment) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if a.typ != p.left || b.typ != p.right || a.null || b.null || !p.left.Concrete() {
		return 0, fmt.Errorf("invalid comparison values")
	}
	if err := p.demandOrdering(input); err != nil {
		return 0, err
	}
	if p.orderingSupport.Member != 0 {
		body, err := enterIndexSupport(input, p.orderingSupport, 1)
		if err != nil {
			return 0, err
		}
		defer body.Leave()
	}
	if p.element != nil {
		return p.compareArrays(ctx, a, b, input)
	}
	if p.composite != nil {
		return p.compareComposites(ctx, a, b, input, true)
	}
	if p.collationIndeterminate {
		return 0, &sqlstate.Error{
			Severity:            "ERROR",
			SeverityUnlocalized: "ERROR",
			Code:                "42P22",
			Message:             "could not determine which collation to use for string comparison",
			Hint:                "Use the COLLATE clause to set the collation explicitly.",
		}
	}
	a.typ, b.typ = p.left.BaseType(), p.right.BaseType()
	p.left, p.right = a.typ, b.typ
	if p.left.IsISN() {
		if !validIsnPayload(p.left, a.integer) || !validIsnPayload(p.right, b.integer) {
			return 0, fmt.Errorf("invalid ISN comparison payload")
		}
		if a.integer < b.integer {
			return -1, nil
		}
		if a.integer > b.integer {
			return 1, nil
		}
		return 0, nil
	}
	if p.left.IsLtree() {
		if !a.validLtree() || !b.validLtree() {
			return 0, fmt.Errorf("invalid ltree comparison payload")
		}
		return compareLtree(ctx, a.ltreePayload(), b.ltreePayload())
	}
	if p.left.IsHstore() {
		if !a.validHstore() || !b.validHstore() {
			return 0, fmt.Errorf("invalid hstore comparison payload")
		}
		return compareHstore(ctx, a.hstorePayload(), b.hstorePayload())
	}
	if p.left.IsCube() {
		if !a.validCube() || !b.validCube() {
			return 0, fmt.Errorf("invalid cube comparison payload")
		}
		return compareCube(a.cubePayload(), b.cubePayload()), nil
	}
	if p.left.IsRange() {
		return p.left.compareRangeValues(ctx, a.rangeDatum, b.rangeDatum, input)
	}
	if p.left.IsMultirange() {
		if a.multirangePayload() == nil || b.multirangePayload() == nil {
			return 0, fmt.Errorf("missing multirange comparison payload")
		}
		return p.left.multirangeRange.compareMultirangeValues(ctx, a.multirangePayload().members, b.multirangePayload().members, input)
	}
	if p.left.IsEnum() {
		if _, err := p.left.enumOutput(a); err != nil {
			return 0, err
		}
		if _, err := p.right.enumOutput(b); err != nil {
			return 0, err
		}
		if p.left.enum.ranks[a.integer] < p.right.enum.ranks[b.integer] {
			return -1, nil
		}
		if p.left.enum.ranks[a.integer] > p.right.enum.ranks[b.integer] {
			return 1, nil
		}
		return 0, nil
	}
	if p.left.id == JSONB {
		if a.jsonbPayload() == nil || b.jsonbPayload() == nil {
			return 0, fmt.Errorf("missing JSONB payload")
		}
		return compareJSONB(ctx, &a.jsonbPayload().root, &b.jsonbPayload().root, false)
	}
	if p.left.id == PgNodeTree {
		// Reuse the represented binary TEXT conversion, including prepared
		// grouping keys. No input parser, descriptor lookup or retagging is
		// needed, and structural-output failures are not overload retries.
		left, err := p.left.Output(ctx, a)
		if err != nil {
			return 0, err
		}
		right, err := p.right.Output(ctx, b)
		if err != nil {
			return 0, err
		}
		return p.inputCollation.CompareText(ctx, left, right)
	}
	if p.left.id != p.right.id && dateTimestampType(p.left.id) && dateTimestampType(p.right.id) {
		return compareDatetime(a, b, input), nil
	}
	if IsCharacter(p.left.id) && IsCharacter(p.right.id) {
		left, right := a.text, b.text
		if p.left.id == BPChar {
			left = strings.TrimRight(left, " ")
		}
		if p.right.id == BPChar {
			right = strings.TrimRight(right, " ")
		}
		if p.left.id == BPChar && p.right.id == VarChar || p.right.id == BPChar && p.left.id == VarChar {
			left, right = strings.TrimRight(left, " "), strings.TrimRight(right, " ")
		}
		return p.inputCollation.CompareText(ctx, left, right)
	}
	if p.left.id == Name && p.right.id == Text || p.left.id == Text && p.right.id == Name {
		return p.inputCollation.CompareText(ctx, a.text, b.text)
	}
	if isFloat(p.left.id) || isFloat(p.right.id) {
		left, err := checkedFloatOperand(ctx, a)
		if err != nil {
			return 0, err
		}
		right, err := checkedFloatOperand(ctx, b)
		if err != nil {
			return 0, err
		}
		return compareFloats(left, right), nil
	}
	if p.left.id == Numeric || p.right.id == Numeric {
		return compareNumeric(a, b), nil
	}
	if p.left.id == Timetz {
		ak, bk := a.integer+int64(a.west)*1000000, b.integer+int64(b.west)*1000000
		if ak < bk {
			return -1, nil
		}
		if ak > bk {
			return 1, nil
		}
		if a.west < b.west {
			return -1, nil
		}
		if a.west > b.west {
			return 1, nil
		}
		return 0, nil
	}
	switch p.left.id {
	case Macaddr8:
		left, err := a.MACADDR8()
		if err != nil {
			return 0, err
		}
		right, err := b.MACADDR8()
		if err != nil {
			return 0, err
		}
		if left < right {
			return -1, nil
		}
		if left > right {
			return 1, nil
		}
	case Macaddr:
		left, err := a.MACADDR()
		if err != nil {
			return 0, err
		}
		right, err := b.MACADDR()
		if err != nil {
			return 0, err
		}
		if left < right {
			return -1, nil
		}
		if left > right {
			return 1, nil
		}
	case Tid:
		ab, ao, err := a.TID()
		if err != nil {
			return 0, err
		}
		bb, bo, err := b.TID()
		if err != nil {
			return 0, err
		}
		if ab < bb || ab == bb && ao < bo {
			return -1, nil
		}
		if ab > bb || ab == bb && ao > bo {
			return 1, nil
		}
	case Xid, Cid:
		right := b.oid
		if p.right.id == Int4 {
			right = uint32(b.integer)
		}
		if a.oid < right {
			return -1, nil
		}
		if a.oid > right {
			return 1, nil
		}
	case Xid8, PgLSN:
		if uint64(a.integer) < uint64(b.integer) {
			return -1, nil
		}
		if uint64(a.integer) > uint64(b.integer) {
			return 1, nil
		}
	case Inet, Cidr:
		return compareNetwork(a.network, b.network), nil
	case Regclass, Regtype, Regproc, Regprocedure, Regrole, Regoper, Regoperator, Regcollation, Regnamespace, Regconfig, Regdictionary:
		if a.integer != 1 || b.integer != 1 {
			return 0, fmt.Errorf("invalid regclass comparison value")
		}
		if a.oid < b.oid {
			return -1, nil
		}
		if a.oid > b.oid {
			return 1, nil
		}
	case Interval:
		return compareIntervals(a, b), nil
	case Oid:
		if a.oid < b.oid {
			return -1, nil
		}
		if a.oid > b.oid {
			return 1, nil
		}
	case UUID:
		for i, x := range a.uuid {
			if x < b.uuid[i] {
				return -1, nil
			}
			if x > b.uuid[i] {
				return 1, nil
			}
		}
	case Int2, Int4, Int8, Money, Timestamp, Timestamptz, Time, Date:
		if a.integer < b.integer {
			return -1, nil
		}
		if a.integer > b.integer {
			return 1, nil
		}
	case Name:
		return p.inputCollation.CompareText(ctx, a.text, b.text)
	case Bytea, Char, Bit, VarBit:
		return strings.Compare(a.text, b.text), nil
	case Bool:
		if !a.boolean && b.boolean {
			return -1, nil
		}
		if a.boolean && !b.boolean {
			return 1, nil
		}
	default:
		return 0, sqlstate.New("0A000", "scalar comparison provider is unsupported in embedded mode")
	}
	return 0, nil
}

// ComparisonPredicate applies strict whole-value SQL NULL policy over a bound
// equality or ordering provider.
type ComparisonOperator uint8

const (
	CompareEqual ComparisonOperator = iota
	CompareNotEqual
	CompareLess
	CompareLessEqual
	CompareGreater
	CompareGreaterEqual
)

type ComparisonPredicate struct {
	operands Comparison
	result   *Descriptor
	operator ComparisonOperator
	// Circle's scalar area predicates have no default comparator or hash law.
	circle CirclePlan
	point  PointPlan
}

func (p ComparisonPredicate) SessionDependent() bool { return p.operands.SessionDependent() }

// EqualityFor proves the owned strict same-type predicate used by hash probes.
func (p ComparisonPredicate) EqualityFor(u Usage) bool {
	t := u.Type
	return p.circle.input == nil &&
		t.Concrete() &&
		t.BaseType().id != Lseg &&
		t.BaseType().id != Path &&
		u.validCollation() &&
		!p.operands.collationIndeterminate &&
		p.operands.inputCollation == u.Collation &&
		p.operator == CompareEqual &&
		p.operands.left == t &&
		p.operands.right == t &&
		p.result.Concrete() &&
		p.result.id == Bool
}

func (p ComparisonPredicate) InputCollation() (CollationRef, bool) {
	return p.operands.InputCollation()
}

// DemandCollation initializes an equality key strategy independently of tuple
// population. Scalar strict NULL policy remains in Evaluate.
func (p ComparisonPredicate) DemandCollation(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.operands.collationIndeterminate {
		return &sqlstate.Error{
			Severity:            "ERROR",
			SeverityUnlocalized: "ERROR",
			Code:                "42P22",
			Message:             "could not determine which collation to use for string comparison",
			Hint:                "Use the COLLATE clause to set the collation explicitly.",
		}
	}
	return nil
}

func BindComparisonPredicate(
	operator ComparisonOperator,
	left, right, result *Descriptor,
	collation CollationRef,
	indeterminate bool,
) (ComparisonPredicate, error) {
	if operator > CompareGreaterEqual || !left.Concrete() || !right.Concrete() || result == nil || result.id != Bool || !result.Concrete() {
		return ComparisonPredicate{}, fmt.Errorf("invalid comparison predicate")
	}
	if left.BaseType().ID() == ACLItem || right.BaseType().ID() == ACLItem || left.BaseType().ID() == Line || right.BaseType().ID() == Line {
		if left.BaseType() != right.BaseType() || collation != (CollationRef{}) || indeterminate || operator != CompareEqual {
			return ComparisonPredicate{}, sqlstate.New("42883", "incompatible comparison operands")
		}
		return ComparisonPredicate{operands: Comparison{left: left, right: right}, result: result, operator: operator}, nil
	}
	if left.BaseType().id == Path || right.BaseType().id == Path {
		if left.BaseType() != right.BaseType() || operator == CompareNotEqual || collation != (CollationRef{}) || indeterminate {
			return ComparisonPredicate{}, sqlstate.New("42883", "incompatible comparison operands")
		}
		return ComparisonPredicate{operands: Comparison{left: left, right: right}, result: result, operator: operator}, nil
	}
	if err := checkComparisonOperator(operator, left, right); err != nil {
		return ComparisonPredicate{}, err
	}
	if left.id == Point && right.id == Point {
		if collation != (CollationRef{}) || indeterminate {
			return ComparisonPredicate{}, fmt.Errorf("invalid point comparison collation")
		}
		provider, err := BindPoint(pointNotEqual, result.Usage(), left.Usage(), right.Usage())
		if err != nil {
			return ComparisonPredicate{}, err
		}
		return ComparisonPredicate{operands: Comparison{left: left, right: right}, result: result, operator: operator, point: provider}, nil
	}
	if left.id == Circle && right.id == Circle {
		if collation != (CollationRef{}) || indeterminate {
			return ComparisonPredicate{}, fmt.Errorf("invalid circle comparison collation")
		}
		operations := [...]CircleOperator{CircleEqual, circleNotEqual, circleLess, circleLessEqual, circleGreater, circleGreaterEqual}
		provider, err := BindCircle(operations[operator], result.Usage(), left.Usage(), right.Usage())
		if err != nil {
			return ComparisonPredicate{}, err
		}
		return ComparisonPredicate{operands: Comparison{left: left, right: right}, result: result, operator: operator, circle: provider}, nil
	}
	operands, err := BindComparison(left, right, collation, indeterminate)
	if err != nil {
		return ComparisonPredicate{}, err
	}
	return ComparisonPredicate{operands: operands, result: result, operator: operator}, nil
}

func (p ComparisonPredicate) Evaluate(ctx context.Context, a, b Value, input InputEnvironment) (Value, error) {
	if p.operator > CompareGreaterEqual ||
		a.typ != p.operands.left ||
		b.typ != p.operands.right ||
		!p.operands.left.Concrete() ||
		!p.operands.right.Concrete() ||
		!p.result.Concrete() ||
		p.result.id != Bool {
		return Value{}, fmt.Errorf("invalid comparison predicate values")
	}
	if err := ctx.Err(); err != nil {
		return Value{}, err
	}
	if a.null || b.null {
		return Null(p.result), nil
	}
	if a.typ.BaseType().id == Path && b.typ.BaseType().id == Path {
		truth, err := pathPredicate(p.operator, a, b)
		if err != nil {
			return Value{}, err
		}
		return Boolean(p.result, truth), nil
	}
	if a.typ.BaseType().id == Line && b.typ.BaseType().id == Line {
		truth, err := lineEqual(a, b)
		if err != nil {
			return Value{}, err
		}
		return Boolean(p.result, truth), nil
	}
	if a.typ.BaseType().id == Box && b.typ.BaseType().id == Box {
		truth, err := boxPredicate(p.operator, a, b)
		if err != nil {
			return Value{}, err
		}
		return Boolean(p.result, truth), nil
	}
	if a.typ.BaseType().id == Lseg && b.typ.BaseType().id == Lseg {
		truth, err := lsegPredicate(p.operator, a, b)
		if err != nil {
			return Value{}, err
		}
		return Boolean(p.result, truth), nil
	}
	if p.circle.input != nil {
		return p.circle.Evaluate(ctx, [2]Value{a, b})
	}
	if p.point.input != nil {
		return p.point.Evaluate(ctx, [2]Value{a, b})
	}
	if p.operator == CompareEqual || p.operator == CompareNotEqual {
		equal, err := p.operands.EqualValues(ctx, a, b, input)
		if err != nil {
			return Value{}, err
		}
		if p.operator == CompareNotEqual {
			equal = !equal
		}
		return Boolean(p.result, equal), nil
	}
	sign, err := p.operands.Compare(ctx, a, b, input)
	if err != nil {
		return Value{}, err
	}
	var truth bool
	switch p.operator {
	case CompareLess:
		truth = sign < 0
	case CompareLessEqual:
		truth = sign <= 0
	case CompareGreater:
		truth = sign > 0
	case CompareGreaterEqual:
		truth = sign >= 0
	}
	return Boolean(p.result, truth), nil
}
