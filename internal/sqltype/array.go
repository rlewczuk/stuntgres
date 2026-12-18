package sqltype

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"stuntgres/internal/sqlstate"
)

// Array dimensions describe a rectangular flat payload, not nested Go arrays.
type ArrayDimension struct{ Lower, Length int32 }
type arrayPayload struct {
	dimensions []ArrayDimension
	elements   []Value
	// Only output-only native arrays set this: array_out resolves the embedded
	// element identity without requiring its declared companion array type.
	nativeElement *Descriptor
}

func (d *Descriptor) IsArray() bool        { return d != nil && d.element != nil }
func (d *Descriptor) Element() *Descriptor { return d.element }
func (d *Descriptor) AssociatedArray() ID  { return d.associatedArray }

// IsHstoreCompanion reports whether the array has a direct hstore element
// descriptor, not a domain over hstore. The catalog owns the association.
func (d *Descriptor) IsHstoreCompanion() bool {
	return d.IsArray() && d.element.IsHstore()
}

func (d *Descriptor) Delimiter() byte {
	if d.IsDomain() {
		return d.base.Type.Delimiter()
	}
	if d.delimiter != 0 {
		return d.delimiter
	}
	return ','
}
func (d *Descriptor) ContainsRegclass() bool {
	if d == nil {
		return false
	}
	physical := d.BaseType()
	if r := physical.RangeType(); r != nil {
		return r.rangeSubtype.ContainsRegclass()
	}
	if physical.IsArray() {
		return physical.element.ContainsRegclass()
	}
	if physical.IsComposite() {
		for _, member := range physical.composite.members {
			if member.Usage.Type.ContainsRegclass() {
				return true
			}
		}
	}
	return physical.ID() == Regclass
}

// ArrayElementAdmitted is the scalar admission surface shared by generic array
// codecs and storage. Internal char does not widen scalar annotations.
func ArrayElementAdmitted(id ID) bool {
	return id != PgLSN && (id == Char || isBitString(id) || StoredScalarCastType(id) || id == Regclass)
}

// IsXMLArray reports an array, possibly behind domains, whose leaves are XML.
// Their text input reparses each leaf under the session xmloption.
func (d *Descriptor) IsXMLArray() bool {
	if d == nil || !d.BaseType().IsArray() {
		return false
	}
	return d.BaseType().element.BaseType().ID() == XML
}

func Array(id ID, name string, element *Descriptor) (*Descriptor, error) {
	if element != nil && (IsSnapshot(element.BaseType().ID()) || element.BaseType().ID() == PgLSN) {
		return nil, fmt.Errorf("invalid array descriptor")
	}
	if id == 0 ||
		id == Unknown ||
		name == "" ||
		!element.Concrete() ||
		element.BaseType().ID() == Macaddr ||
		element.BaseType().ID() == Macaddr8 ||
		IsOperatorAlias(element.BaseType().ID()) ||
		IsNetwork(element.BaseType().ID()) ||
		IsTransactionIdentifier(element.BaseType().ID()) && element.ID() != Xid && element.ID() != Xid8 ||
		!element.IsDomain() &&
			!element.IsEnum() &&
			!element.IsComposite() &&
			!element.IsRange() &&
			!element.IsMultirange() &&
			!element.IsLtree() &&
			!element.IsLquery() &&
			!element.IsVector() &&
			!element.IsHalfvec() &&
			!element.IsSparsevec() &&
			!element.IsIntbigGkey() &&
			!element.IsGiSTStorageKey() &&
			!element.IsGhstore() &&
			!element.IsLtreeGiST() &&
			!ArrayElementAdmitted(element.ID()) &&
			!element.IsHstore() {
		return nil, fmt.Errorf("invalid array descriptor")
	}
	return &Descriptor{id: id, name: name, sql: element.SQLName() + "[]", database: strings.ToUpper(name), element: element}, nil
}

// ArrayValue freezes externally owned slices. Internal codec/coercion builders
// already own their buffers and use the same checked constructor without copying.
func ArrayValue(d *Descriptor, dimensions []ArrayDimension, elements []Value) (Value, error) {
	value, err := ownedArray(d, dimensions, elements)
	if err != nil {
		return Value{}, err
	}
	value.arrayPayload().dimensions = slices.Clone(dimensions)
	value.arrayPayload().elements = slices.Clone(elements)
	return value, nil
}

// OwnedArrayValue transfers exclusive ownership of both buffers to the value.
// Callers must not retain mutable aliases. Validation matches ArrayValue.
func OwnedArrayValue(d *Descriptor, dimensions []ArrayDimension, elements []Value) (Value, error) {
	return ownedArray(d, dimensions, elements)
}

// ArrayElementBuffer checks elements as they are appended and publishes
// immutable array prefixes. Once storage is allocated, copies of the buffer
// share one append cursor; they cannot append over an already published prefix.
type ArrayElementBuffer struct {
	typ      *Descriptor
	elements *[]Value
}

func NewArrayElementBuffer(d *Descriptor) (ArrayElementBuffer, error) {
	if !d.Concrete() || !d.IsArray() {
		return ArrayElementBuffer{}, fmt.Errorf("invalid array payload descriptor")
	}
	return ArrayElementBuffer{typ: d}, nil
}

func (b ArrayElementBuffer) values() []Value {
	if b.elements == nil {
		return nil
	}
	return *b.elements
}

func (b ArrayElementBuffer) Len() int { return len(b.values()) }

func (b *ArrayElementBuffer) Append(element Value) error {
	if b.typ == nil {
		return fmt.Errorf("invalid array payload descriptor")
	}
	if err := checkArrayElement(b.typ.element, b.typ.IsCatalogVector(), element); err != nil {
		return err
	}
	if b.elements == nil {
		b.elements = new([]Value)
	}
	*b.elements = append(*b.elements, element)
	return nil
}

// Snapshot freezes the supplied dimensions but shares the checked elements.
// Dropping the buffer after the last snapshot transfers the backing storage
// without copying it.
func (b ArrayElementBuffer) Snapshot(dimensions []ArrayDimension) (Value, error) {
	elements := b.values()
	if err := checkArrayShape(b.typ, dimensions, len(elements)); err != nil {
		return Value{}, err
	}
	return Value{typ: b.typ, payload: &arrayPayload{
		dimensions: slices.Clone(dimensions),
		elements:   elements[:len(elements):len(elements)],
	}}, nil
}

// EmptyACLArrayValue preserves PostgreSQL's one-dimensional empty ACL datum.
// Generic array constructors and text input continue to normalize empty arrays.
func EmptyACLArrayValue(d *Descriptor) (Value, error) {
	if d == nil || !d.Concrete() || d.ID() != ACLItemArray || !d.IsArray() || d.Element().ID() != ACLItem {
		return Value{}, fmt.Errorf("invalid empty ACL array descriptor")
	}
	return Value{typ: d, payload: &arrayPayload{dimensions: []ArrayDimension{{Lower: 1, Length: 0}}}}, nil
}
func ownedArray(d *Descriptor, dimensions []ArrayDimension, elements []Value) (Value, error) {
	if err := checkArrayShape(d, dimensions, len(elements)); err != nil {
		return Value{}, err
	}
	vector := d.IsCatalogVector()
	for _, element := range elements {
		if err := checkArrayElement(d.element, vector, element); err != nil {
			return Value{}, err
		}
	}
	return Value{typ: d, payload: &arrayPayload{dimensions: dimensions, elements: elements}}, nil
}

func checkArrayElement(expected *Descriptor, vector bool, element Value) error {
	if vector {
		if element.typ != expected || element.null {
			return fmt.Errorf("invalid catalog vector element")
		}
		return nil
	}
	if element.typ != expected {
		return fmt.Errorf("foreign array element generation")
	}
	if !validCatalogVectorArrayElement(element, expected) {
		return fmt.Errorf("invalid catalog vector array element")
	}
	return nil
}

// checkArrayShape is shared by array constructors, mapping, and append-only
// publication. Mapping and append-only publication check leaves separately.
func checkArrayShape(d *Descriptor, dimensions []ArrayDimension, count int) error {
	if !d.Concrete() || !d.IsArray() || len(dimensions) > 6 {
		return fmt.Errorf("invalid array payload descriptor or rank")
	}
	if d.IsCatalogVector() {
		if len(dimensions) != 1 || dimensions[0].Lower != 0 || dimensions[0].Length != int32(count) {
			return fmt.Errorf("invalid catalog vector dimensions")
		}
		return nil
	}
	product := int64(1)
	for _, dim := range dimensions {
		if dim.Length <= 0 || int64(dim.Lower)+int64(dim.Length)-1 >= math.MaxInt32 {
			return fmt.Errorf("invalid array dimension")
		}
		if product > int64(math.MaxInt32)/int64(dim.Length) {
			return sqlstate.New("54000", "array size exceeds the maximum allowed")
		}
		product *= int64(dim.Length)
	}
	if len(dimensions) == 0 {
		product = 0
	}
	if product != int64(count) {
		return fmt.Errorf("array shape does not match elements")
	}
	return nil
}

// Only genuine catalog-vector leaves need nested validation here. Their scalar
// payloads are immutable and can be shared once their captured numeric authority
// and representation have been checked.
func validCatalogVectorArrayElement(v Value, expected *Descriptor) bool {
	if !expected.IsCatalogVector() {
		return true
	}
	if v.null {
		return v == (Value{typ: expected, null: true})
	}
	if !v.validCatalogVectorPayload() {
		return false
	}
	for _, number := range v.arrayPayload().elements {
		if number.typ != expected.element || number.null ||
			expected.id == Int2Vector && (number.integer < math.MinInt16 || number.integer > math.MaxInt16) {
			return false
		}
	}
	return true
}
func (v Value) ArrayLen() int {
	if v.null || v.arrayPayload() == nil {
		return 0
	}
	return len(v.arrayPayload().elements)
}
func (v Value) ArrayElement(i int) Value { return v.arrayPayload().elements[i] }
func (v Value) ArrayDimensions() []ArrayDimension {
	if v.arrayPayload() == nil {
		return nil
	}
	return slices.Clone(v.arrayPayload().dimensions)
}

// ArrayRank and ArrayDimension inspect immutable dimensions without cloning.
// ArrayDimension requires an index in [0, ArrayRank()), like ArrayElement.
func (v Value) ArrayRank() int {
	if v.arrayPayload() == nil {
		return 0
	}
	return len(v.arrayPayload().dimensions)
}
func (v Value) ArrayDimension(i int) ArrayDimension { return v.arrayPayload().dimensions[i] }

// MapArray retains the original immutable payload if every element/descriptor is
// unchanged, otherwise owns one new element buffer. The callback is internal
// typed transformation, never a driver/user callback.
func (v Value) MapArray(d *Descriptor, transform func(Value, *Descriptor) (Value, error)) (Value, error) {
	if v.typ != nil && v.typ.ID() == PgStatisticArray && v.typ.Usage().CatalogNullUsage() {
		if d == nil || d.ID() != PgStatisticArray || !d.Usage().CatalogNullUsage() || !v.validStatisticResult() {
			return Value{}, fmt.Errorf("invalid statistic array mapping")
		}
		if v.null {
			return ResultNull(d.Usage()), nil
		}
		var rows []Value
		for i, old := range v.arrayPayload().elements {
			next, err := transform(old, d.Element())
			if err != nil {
				return Value{}, err
			}
			if next.null || !next.ValidResult(d.Element().Usage()) {
				return Value{}, fmt.Errorf("invalid mapped statistic row")
			}
			if next != old && rows == nil {
				rows = slices.Clone(v.arrayPayload().elements)
			}
			if rows != nil {
				rows[i] = next
			}
		}
		if rows == nil {
			v.typ = d
			return v, nil
		}
		return OwnedStatisticRowsValue(d, rows)
	}
	if !v.typ.Concrete() || !v.typ.BaseType().IsArray() || !d.Concrete() || !d.BaseType().IsArray() {
		return Value{}, fmt.Errorf("invalid array mapping")
	}
	if v.null {
		return Null(d), nil
	}
	if v.arrayPayload() == nil {
		return Value{}, fmt.Errorf("missing array payload")
	}
	if d.BaseType().IsCatalogVector() && (v.ArrayRank() != 1 || v.ArrayDimension(0).Lower != 0 || v.ArrayDimension(0).Length != int32(v.ArrayLen())) {
		return Value{}, fmt.Errorf("invalid catalog vector mapping dimensions")
	}
	var elements []Value
	for i, old := range v.arrayPayload().elements {
		next, err := transform(old, d.BaseType().element)
		if err != nil {
			return Value{}, err
		}
		if next.typ != d.BaseType().element || d.BaseType().IsCatalogVector() && next.null {
			return Value{}, fmt.Errorf("invalid mapped element generation")
		}
		if !validCatalogVectorArrayElement(next, d.BaseType().element) {
			return Value{}, fmt.Errorf("invalid mapped catalog vector element")
		}
		if next != old && (next.typ != old.typ || !SameDatum(next, old)) && elements == nil {
			elements = slices.Clone(v.arrayPayload().elements)
		}
		if elements != nil {
			elements[i] = next
		}
	}
	if elements == nil {
		v.typ = d
		return v, nil
	}
	if err := checkArrayShape(d.BaseType(), v.arrayPayload().dimensions, len(elements)); err != nil {
		return Value{}, err
	}
	return Value{typ: d, payload: &arrayPayload{dimensions: v.arrayPayload().dimensions, elements: elements}}, nil
}

// arrayElementRelabel classifies the selected SQL operation, not whether mapping
// happened to change a value. An empty array never evaluates an element callback.
func (p CoercionPlan) arrayElementRelabel() bool {
	if p.logicalTarget != nil && p.logicalTarget != p.logicalSource && p.logicalTarget.IsDomain() {
		return false
	}
	if p.binary.method != binaryCoercionNone {
		return true
	}
	switch coercionTraitsOf(p.method).FunctionExpression {
	case functionExpressionIdentityTypmod, functionExpressionOID, functionExpressionString,
		functionExpressionNetwork, functionExpressionBitTypmod:
		return !p.FunctionExpression()
	default:
		return false
	}
}

func (p CoercionPlan) sizeArray(ctx context.Context, v Value, input InputEnvironment, output OutputEnvironment) (Value, error) {
	if p.target.Typmod < 0 && p.source.Type == p.target.Type {
		return v, nil
	}
	source, target := p.source.Type.element.Usage(), p.target.Type.element.Usage()
	source.Typmod = p.source.Typmod
	target.Typmod = p.target.Typmod
	source.Collation = p.source.Collation
	target.Collation = p.target.Collation
	plan, err := PlanCoercion(source, target, p.context)
	if err != nil {
		return Value{}, err
	}
	return v.MapArray(p.target.Type, func(element Value, _ *Descriptor) (Value, error) { return plan.Apply(ctx, element, input, output) })
}

type arrayReader struct {
	ctx         context.Context
	input       string
	at          int
	elementType *Descriptor
	typmod      int32
	environment InputEnvironment
	elements    []Value
}

func (p *arrayReader) malformed(detail string) error {
	err := sqlstate.New("22P02", fmt.Sprintf("malformed array literal: \"%s\"", p.input))
	err.Detail = detail
	return err
}
func (p *arrayReader) whitespace() {
	for p.at < len(p.input) && space(p.input[p.at]) {
		p.at++
	}
}
func (p *arrayReader) boundInteger(initial bool) (int32, error) {
	start := p.at
	if p.at < len(p.input) && (p.input[p.at] == '-' || p.input[p.at] == '+') {
		p.at++
	}
	digits := p.at
	for p.at < len(p.input) && p.input[p.at] >= '0' && p.input[p.at] <= '9' {
		if err := p.ctx.Err(); err != nil {
			return 0, err
		}
		p.at++
	}
	if digits == p.at {
		if initial {
			return 0, p.malformed(`"[" must introduce explicitly-specified array dimensions.`)
		}
		return 0, p.malformed("Missing array dimension value.")
	}
	n, err := strconv.ParseInt(p.input[start:p.at], 10, 32)
	if err != nil {
		return 0, sqlstate.SoftInputError(sqlstate.New("54000", "array bound is out of integer range"))
	}
	return int32(n), nil
}
func (p *arrayReader) token() (string, bool, error) {
	p.whitespace()
	if p.at == len(p.input) {
		return "", false, p.malformed("Unexpected end of input.")
	}
	quoted := p.input[p.at] == '"'
	if quoted {
		p.at++
	}
	start, end := p.at, p.at
	var out strings.Builder
	protected, escaped := quoted, false
	delimiter := p.elementType.Delimiter()
	for p.at < len(p.input) {
		if err := p.ctx.Err(); err != nil {
			return "", false, err
		}
		c := p.input[p.at]
		if c == '\\' {
			if !escaped {
				out.WriteString(p.input[start:p.at])
				escaped = true
			}
			protected = true
			p.at++
			if p.at == len(p.input) {
				return "", false, p.malformed("Unexpected end of input.")
			}
			out.WriteByte(p.input[p.at])
			p.at++
			end = out.Len()
			continue
		}
		if quoted && c == '"' {
			text := p.input[start:p.at]
			if escaped {
				text = out.String()
			}
			p.at++
			p.whitespace()
			if p.at == len(p.input) {
				return "", false, p.malformed("Unexpected end of input.")
			}
			c = p.input[p.at]
			if c == '{' {
				return "", false, p.malformed(`Unexpected "{" character.`)
			}
			if c != delimiter && c != '}' {
				return "", false, p.malformed("Incorrectly quoted array element.")
			}
			return text, false, nil
		}
		if !quoted && (c == delimiter || c == '}') {
			var text string
			if escaped {
				text = out.String()[:end]
			} else {
				text = p.input[start:end]
			}
			if text == "" {
				return "", false, p.malformed(fmt.Sprintf("Unexpected \"%c\" character.", c))
			}
			return text, !protected && strings.EqualFold(text, "NULL"), nil
		}
		if !quoted && c == '"' {
			return "", false, p.malformed("Incorrectly quoted array element.")
		}
		if !quoted && c == '{' {
			return "", false, p.malformed(`Unexpected "{" character.`)
		}
		if escaped {
			out.WriteByte(c)
		}
		p.at++
		if quoted || !space(c) {
			if escaped {
				end = out.Len()
			} else {
				end = p.at
			}
		}
	}
	return "", false, p.malformed("Unexpected end of input.")
}
func (p *arrayReader) dimensionError(specified bool) error {
	if specified {
		return p.malformed("Specified array dimensions do not match array contents.")
	}
	return p.malformed("Multidimensional arrays must have sub-arrays with matching dimensions.")
}

func (p *arrayReader) contents(dimensions []ArrayDimension) ([]ArrayDimension, error) {
	// Like ReadArrayStr, freeze supplied rank immediately and inferred rank at
	// the first scalar (including NULL). Each closing brace checks its own extent.
	var lengths, counts [6]int32
	for i := range lengths {
		lengths[i] = -1
	}
	rank := len(dimensions)
	specified := rank != 0
	frozen := specified
	for i, dim := range dimensions {
		lengths[i] = dim.Length
	}
	depth := 0
	expectDelimiter := false
	for {
		if err := p.ctx.Err(); err != nil {
			return nil, err
		}
		p.whitespace()
		if p.at == len(p.input) {
			return nil, p.malformed("Unexpected end of input.")
		}
		c := p.input[p.at]
		switch {
		case c == '{':
			if expectDelimiter {
				return nil, p.malformed(`Unexpected "{" character.`)
			}
			if depth == len(counts) {
				return nil, sqlstate.New("54000", "number of array dimensions exceeds the maximum allowed (6)")
			}
			counts[depth] = 0
			depth++
			if depth > rank {
				if frozen {
					return nil, p.dimensionError(specified)
				}
				rank = depth
			}
			p.at++
		case c == '}':
			if counts[depth-1] > 0 && !expectDelimiter {
				return nil, p.malformed(`Unexpected "}" character.`)
			}
			depth--
			if lengths[depth] < 0 {
				lengths[depth] = counts[depth]
			} else if lengths[depth] != counts[depth] {
				return nil, p.dimensionError(specified)
			}
			p.at++
			if depth == 0 {
				if len(p.elements) == 0 {
					return nil, nil
				}
				if !specified {
					dimensions = make([]ArrayDimension, rank)
					for i := range dimensions {
						dimensions[i] = ArrayDimension{1, lengths[i]}
					}
				}
				return dimensions, nil
			}
			if counts[depth-1] == math.MaxInt32 {
				return nil, sqlstate.New("54000", "array size exceeds the maximum allowed")
			}
			counts[depth-1]++
			expectDelimiter = true
		case c == p.elementType.Delimiter():
			if !expectDelimiter {
				return nil, p.malformed(fmt.Sprintf("Unexpected \"%c\" character.", c))
			}
			p.at++
			expectDelimiter = false
		default:
			text, isNull, err := p.token()
			if err != nil {
				return nil, err
			}
			if expectDelimiter {
				return nil, p.malformed("Unexpected array element.")
			}
			element := Null(p.elementType)
			if !isNull {
				element, err = p.elementType.InputWithEnvironment(p.ctx, text, p.typmod, p.environment)
				if err != nil {
					return nil, err
				}
			}
			if isNull {
				if err := p.elementType.CheckDomainInput(p.ctx, element, p.environment); err != nil {
					return nil, err
				}
			}
			// Scalar input intentionally precedes the scalar-depth check.
			frozen = true
			if depth != rank {
				return nil, p.dimensionError(specified)
			}
			if counts[depth-1] == math.MaxInt32 {
				return nil, sqlstate.New("54000", "array size exceeds the maximum allowed")
			}
			counts[depth-1]++
			p.elements = append(p.elements, element)
			expectDelimiter = true
		}
	}
}
func (d *Descriptor) arrayInput(ctx context.Context, text string, typmod int32, env InputEnvironment) (Value, error) {
	v, err := readArrayPayload(ctx, d.element, text, typmod, env)
	if err != nil {
		return Value{}, err
	}
	return ownedArray(d, v.arrayPayload().dimensions, v.arrayPayload().elements)
}
func readArrayPayload(ctx context.Context, element *Descriptor, text string, typmod int32, env InputEnvironment) (Value, error) {
	p := arrayReader{ctx: ctx, input: text, elementType: element, typmod: typmod, environment: env}
	p.whitespace()
	var dimensions []ArrayDimension
	for p.at < len(text) && text[p.at] == '[' {
		if len(dimensions) == 6 {
			return Value{}, sqlstate.New("54000", "number of array dimensions exceeds the maximum allowed (6)")
		}
		p.at++
		lower, err := p.boundInteger(true)
		if err != nil {
			return Value{}, err
		}
		upper := lower
		lower = 1
		if p.at < len(text) && text[p.at] == ':' {
			lower = upper
			p.at++
			upper, err = p.boundInteger(false)
			if err != nil {
				return Value{}, err
			}
		}
		if p.at == len(text) || text[p.at] != ']' {
			return Value{}, p.malformed(`Missing "]" after array dimensions.`)
		}
		if upper < lower {
			return Value{}, sqlstate.SoftInputError(sqlstate.New("2202E", "upper bound cannot be less than lower bound"))
		}
		if upper == math.MaxInt32 {
			return Value{}, sqlstate.SoftInputError(sqlstate.New("54000", "array upper bound is too large: 2147483647"))
		}
		length := int64(upper) - int64(lower) + 1
		if length > math.MaxInt32 {
			return Value{}, sqlstate.SoftInputError(arraySizeFailure())
		}
		dimensions = append(dimensions, ArrayDimension{lower, int32(length)})
		p.at++
		p.whitespace()
	}
	if len(dimensions) > 0 {
		if p.at == len(text) || text[p.at] != '=' {
			return Value{}, p.malformed(`Missing "=" after array dimensions.`)
		}
		p.at++
		p.whitespace()
		if p.at == len(text) || text[p.at] != '{' {
			return Value{}, p.malformed(`Array contents must start with "{".`)
		}
	} else if p.at == len(text) || text[p.at] != '{' {
		return Value{}, p.malformed(`Array value must start with "{" or dimension information.`)
	}
	dimensions, err := p.contents(dimensions)
	if err != nil {
		return Value{}, err
	}
	p.whitespace()
	if p.at != len(text) {
		return Value{}, p.malformed("Junk after closing right brace.")
	}
	return Value{payload: &arrayPayload{dimensions: dimensions, elements: p.elements}}, nil
}
func (d *Descriptor) arrayOutput(ctx context.Context, v Value, env OutputEnvironment) (string, error) {
	return arrayPayloadOutput(ctx, v, d.element, env, false)
}

// exactGeometry spells builtin geometric leaves with their retained NaN signs,
// for logical replay only.
func arrayPayloadOutput(ctx context.Context, v Value, elementType *Descriptor, env OutputEnvironment, exactGeometry bool) (string, error) {
	if !exactGeometry {
		return arrayPayloadOutputUsing(ctx, v, elementType, env, logicalDatumOutput)
	}
	return arrayPayloadOutputUsing(ctx, v, elementType, env, func(ctx context.Context, element Value, env OutputEnvironment) (string, error) {
		switch elementType.id {
		case Path:
			return formatPath(element, env, true)
		case Polygon:
			return elementType.formatPolygon(ctx, element, env, true)
		case Circle:
			return formatCircle(element.circlePayload(), env, true), nil
		default:
			return elementType.formatGeometry(element, env, true)
		}
	})
}

func arrayPayloadOutputUsing(ctx context.Context, v Value, elementType *Descriptor, env OutputEnvironment, output func(context.Context, Value, OutputEnvironment) (string, error)) (string, error) {
	if v.arrayPayload() != nil && len(v.arrayPayload().elements) == 0 {
		return "{}", nil
	}
	var text strings.Builder
	out := datumTextWriter{ctx: ctx, env: &env, output: output, out: &text}
	if err := out.array(v, elementType); err != nil {
		return "", err
	}
	return text.String(), nil
}

func (w *datumTextWriter) array(v Value, elementType *Descriptor) error {
	if v.arrayPayload() == nil {
		return fmt.Errorf("missing array payload")
	}
	if len(v.arrayPayload().elements) == 0 {
		w.text("{}")
		return w.err
	}
	custom := false
	for _, dim := range v.arrayPayload().dimensions {
		custom = custom || dim.Lower != 1
	}
	if custom {
		var integer [32]byte
		for _, dim := range v.arrayPayload().dimensions {
			w.byte('[')
			w.digits(strconv.AppendInt(integer[:0], int64(dim.Lower), 10))
			w.byte(':')
			w.digits(strconv.AppendInt(integer[:0], int64(dim.Lower)+int64(dim.Length)-1, 10))
			w.byte(']')
		}
		w.byte('=')
	}
	index := 0
	delimiter := elementType.Delimiter()
	quote := arrayDatumQuote(delimiter)
	var dimension func(int) error
	dimension = func(rank int) error {
		w.byte('{')
		for i := range int(v.arrayPayload().dimensions[rank].Length) {
			if err := w.ctx.Err(); err != nil {
				return err
			}
			if i != 0 {
				w.byte(delimiter)
			}
			if rank+1 < len(v.arrayPayload().dimensions) {
				if err := dimension(rank + 1); err != nil {
					return err
				}
				continue
			}
			element := v.arrayPayload().elements[index]
			index++
			if element.null {
				w.text("NULL")
				continue
			}
			if err := w.value(element, quote); err != nil {
				return err
			}
		}
		w.byte('}')
		return nil
	}
	if err := dimension(0); err != nil {
		return err
	}
	// array_out sizes all elements and then pallocs the final C string.
	if w.parts != nil && w.size.length >= nativeMaxAllocSize {
		return nativeOutputAllocationError(w.size.length + 1)
	}
	return w.err
}
