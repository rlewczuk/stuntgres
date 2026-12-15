package sqltype

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"

	"stuntgres/internal/sqlstate"
)

// Grouping binds NOT DISTINCT equality and a compatible hash to one concrete
// key usage. SQL strict comparison and its NULL semantics are unchanged.
type Grouping struct {
	usage                          Usage
	comparison                     Comparison
	element                        *Grouping
	prepare                        bool
	equalityCallback, hashCallback GroupingCallbackReference
}

func BindGrouping(usage Usage) (Grouping, error) {
	if usage.Type == nil || !usage.Type.Concrete() {
		return Grouping{}, fmt.Errorf("invalid grouping usage")
	}
	if usage.Type.BaseType().id == JSON {
		return Grouping{}, sqlstate.New("42883", "could not identify an equality operator for type json")
	}
	if !usage.validCollation() {
		return Grouping{}, fmt.Errorf("invalid grouping collation")
	}
	g := Grouping{usage: usage}
	base := usage.Type.BaseType()
	if base.IsArray() {
		elementUsage := base.element.Usage()
		elementUsage.Collation = usage.Collation
		element, err := BindGrouping(elementUsage)
		if err != nil {
			if diagnostic, ok := err.(*sqlstate.Error); ok && diagnostic.Code == "42883" {
				copy := *diagnostic
				copy.Message = "could not identify an equality operator for type " + usage.Type.DiagnosticName()
				return Grouping{}, &copy
			}
			return Grouping{}, err
		}
		g.element, g.prepare = &element, element.prepare
		return g, nil
	}
	if base.IsCube() || base.IsHstore() || base.IsLtree() {
		comparison, err := BindComparison(usage.Type, usage.Type, usage.Collation, false)
		g.comparison = comparison
		return g, err
	}
	if base.IsEnum() {
		return g, nil
	}
	if base.id == PgNodeTree {
		g.prepare = true
		return g, nil
	}
	if IsTransactionIdentifier(base.id) {
		return g, nil
	}
	switch base.id {
	case Bool,
		Bytea,
		Char,
		Name,
		Int2,
		Int4,
		Int8,
		Tid,
		Macaddr,
		Money,
		Text,
		Oid,
		BPChar,
		VarChar,
		Bit,
		VarBit,
		Float4,
		Float8,
		Date,
		Time,
		Timestamp,
		Timestamptz,
		Timetz,
		Interval,
		Numeric,
		UUID,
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
		JSONB,
		Inet,
		Cidr,
		PgLSN:
	default:
		return Grouping{}, sqlstate.New("42883", "could not identify an equality operator for type "+usage.Type.DiagnosticName())
	}
	comparison, err := BindComparison(usage.Type, usage.Type, usage.Collation, false)
	if err != nil {
		return Grouping{}, err
	}
	g.comparison = comparison
	return g, nil
}

// EqualityGrouping binds hash membership to the predicate's retained authority.
func (p ComparisonPredicate) EqualityGrouping() (Grouping, error) {
	if p.circle.input != nil || p.operator != CompareEqual || p.operands.left != p.operands.right {
		return Grouping{}, fmt.Errorf("comparison is not a same-type hash equality")
	}
	usage := p.operands.left.Usage()
	usage.Collation = p.operands.inputCollation
	g, err := BindGrouping(usage)
	if err != nil {
		return Grouping{}, err
	}
	g.comparison = p.operands
	return g, nil
}
func (g Grouping) check(v Value) error {
	if g.usage.Type == nil || v.typ != g.usage.Type {
		return fmt.Errorf("invalid grouping value")
	}
	if !v.null && v.typ.BaseType().IsEnum() {
		base := v.typ.BaseType()
		value := v
		value.typ = base
		if _, err := base.enumOutput(value); err != nil {
			return err
		}
	}
	if !v.null && v.typ.BaseType().id == Regclass && v.integer != 1 {
		return fmt.Errorf("invalid canonical regclass grouping value")
	}
	return nil
}
func (g Grouping) Equal(ctx context.Context, a, b Value) (bool, error) {
	return g.EqualWithBoundary(ctx, a, b, nil)
}
func (g Grouping) EqualWithBoundary(ctx context.Context, a, b Value, boundary GroupingBoundary) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := g.check(a); err != nil {
		return false, err
	}
	if err := g.check(b); err != nil {
		return false, err
	}
	if a.null || b.null {
		return a.null == b.null, ctx.Err()
	}
	body, err := enterGroupingCallback(g.equalityCallback, boundary)
	if err != nil {
		return false, err
	}
	defer body.Leave()
	if g.comparison.collationIndeterminate {
		return false, &sqlstate.Error{
			Severity:            "ERROR",
			SeverityUnlocalized: "ERROR",
			Code:                "42P22",
			Message:             "could not determine which collation to use for string comparison",
			Hint:                "Use the COLLATE clause to set the collation explicitly.",
		}
	}
	if g.element != nil {
		if a.arrayPayload() == nil || b.arrayPayload() == nil {
			return false, fmt.Errorf("missing grouping array payload")
		}
		if len(a.arrayPayload().dimensions) != len(b.arrayPayload().dimensions) {
			return false, nil
		}
		for i, dim := range a.arrayPayload().dimensions {
			if err := ctx.Err(); err != nil {
				return false, err
			}
			if dim != b.arrayPayload().dimensions[i] {
				return false, nil
			}
		}
		for i, value := range a.arrayPayload().elements {
			equal, err := g.element.EqualWithBoundary(ctx, value, b.arrayPayload().elements[i], boundary)
			if err != nil || !equal {
				return equal, err
			}
		}
		return true, ctx.Err()
	}
	if a.typ.BaseType().IsEnum() {
		return a.integer == b.integer, ctx.Err()
	}
	if a.typ.BaseType().id == PgNodeTree {
		var err error
		a, err = g.PrepareKey(ctx, a)
		if err != nil {
			return false, err
		}
		b, err = g.PrepareKey(ctx, b)
		if err != nil {
			return false, err
		}
		return groupingTextEqual(ctx, a.text, b.text)
	}
	switch a.typ.BaseType().id {
	case Xid, Cid, Regclass, Regtype, Regproc, Regprocedure, Regrole, Regoper, Regoperator, Regcollation, Regnamespace, Regconfig, Regdictionary:
		return a.oid == b.oid, ctx.Err()
	case Xid8:
		return a.integer == b.integer, ctx.Err()
	case Text, VarChar, Name:
		return g.usage.Collation.EqualText(ctx, a.text, b.text)
	case Bytea, Char:
		return groupingTextEqual(ctx, a.text, b.text)
	case BPChar:
		return g.usage.Collation.EqualText(ctx, strings.TrimRight(a.text, " "), strings.TrimRight(b.text, " "))
	}
	var input InputEnvironment
	if owner, ok := boundary.(interface{ FunctionInput() InputEnvironment }); ok {
		input = owner.FunctionInput()
	}
	n, err := g.comparison.Compare(ctx, a, b, input)
	if err != nil {
		return false, err
	}
	return n == 0, ctx.Err()
}
func indeterminateHashCollation() error {
	return &sqlstate.Error{
		Severity:            "ERROR",
		SeverityUnlocalized: "ERROR",
		Code:                "42P22",
		Message:             "could not determine which collation to use for string hashing",
		Hint:                "Use the COLLATE clause to set the collation explicitly.",
	}
}

func (g Grouping) Hash(ctx context.Context, value Value) (uint64, error) {
	return g.HashWithBoundary(ctx, value, nil)
}
func (g Grouping) HashWithBoundary(ctx context.Context, v Value, boundary GroupingBoundary) (uint64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := g.check(v); err != nil {
		return 0, err
	}
	v.typ = v.typ.BaseType()
	h := uint64(14695981039346656037)
	byteHash := func(b byte) { h = (h ^ uint64(b)) * 1099511628211 }
	integerHash := func(n uint64) {
		for range 8 {
			byteHash(byte(n))
			n >>= 8
		}
	}
	textHash := func(s string) error {
		var err error
		h, err = groupingTextHash(ctx, h, s)
		return err
	}
	integerHash(uint64(v.typ.id))
	if v.null {
		byteHash(0)
		return h, ctx.Err()
	}
	body, err := enterGroupingCallback(g.hashCallback, boundary)
	if err != nil {
		return 0, err
	}
	defer body.Leave()
	if g.comparison.collationIndeterminate {
		return 0, indeterminateHashCollation()
	}
	byteHash(1)
	if v.typ.IsLtree() {
		return LtreeHashExtended(ctx, v, 0)
	}
	if v.typ.IsHstore() {
		return HstoreHash(ctx, v, 0)
	}
	if v.typ.IsCube() {
		if !v.validCube() {
			return 0, fmt.Errorf("invalid cube grouping payload")
		}
		// An all-NaN point equals every cube of this dimension. Coordinates
		// cannot participate in a hash compatible with released equality.
		integerHash(uint64(v.cubePayload().dimension))
		return h, ctx.Err()
	}
	if v.typ.IsEnum() {
		integerHash(uint64(v.integer))
		return h, ctx.Err()
	}
	if g.element != nil {
		if v.arrayPayload() == nil {
			return 0, fmt.Errorf("missing grouping array payload")
		}
		integerHash(uint64(len(v.arrayPayload().dimensions)))
		for _, dim := range v.arrayPayload().dimensions {
			if err := ctx.Err(); err != nil {
				return 0, err
			}
			integerHash(uint64(int64(dim.Lower)))
			integerHash(uint64(dim.Length))
		}
		for _, value := range v.arrayPayload().elements {
			key, err := g.element.HashWithBoundary(ctx, value, boundary)
			if err != nil {
				return 0, err
			}
			integerHash(key)
		}
		return h, ctx.Err()
	}
	switch v.typ.id {
	case Inet, Cidr:
		if !v.network.valid(v.typ.id == Cidr) {
			return 0, fmt.Errorf("invalid network grouping payload")
		}
		byteHash(v.network.family)
		byteHash(v.network.prefix)
		for _, b := range v.network.address[:networkWidth(v.network)] {
			byteHash(b)
		}
	case JSONB:
		if v.jsonbPayload() == nil {
			return 0, fmt.Errorf("missing JSONB payload")
		}
		return hashJSONB(ctx, &v.jsonbPayload().root, h)
	case PgNodeTree:
		// Preserve the logical descriptor for PrepareKey's generation check.
		v.typ = g.usage.Type
		prepared, err := g.PrepareKey(ctx, v)
		if err != nil {
			return 0, err
		}
		if err := textHash(prepared.text); err != nil {
			return 0, err
		}
	case Interval:
		byteHash(byte(intervalInfinity(v) + 1))
		if intervalInfinity(v) == 0 {
			hi, lo := intervalSpan(v)
			integerHash(uint64(hi))
			integerHash(lo)
		}
	case Oid, Xid, Cid, Regtype, Regproc, Regprocedure, Regrole, Regoper, Regoperator, Regcollation, Regnamespace, Regconfig, Regdictionary:
		integerHash(uint64(v.oid))
	case Bool:
		if v.boolean {
			byteHash(1)
		} else {
			byteHash(0)
		}
	case Int2, Int4, Int8, Tid, Macaddr, Xid8, PgLSN, Money, Date, Time, Timestamp, Timestamptz:
		integerHash(uint64(v.integer))
	case Timetz:
		integerHash(uint64(v.integer))
		integerHash(uint64(int64(v.west)))
	case Float4, Float8:
		bits := math.Float64bits(v.floating)
		if math.IsNaN(v.floating) {
			bits = 0x7ff8000000000000
		} else if v.floating == 0 {
			bits = 0
		}
		integerHash(bits)
	case Numeric:
		byteHash(v.special)
		if v.special == numericFinite {
			v = normalizeNumeric(v)
			if v.negative {
				byteHash(1)
			} else {
				byteHash(0)
			}
			integerHash(uint64(v.exponent))
			if err := textHash(v.text); err != nil {
				return 0, err
			}
		}
	case Regclass:
		var buffer [10]byte
		for _, b := range strconv.AppendUint(buffer[:0], uint64(v.oid), 10) {
			byteHash(b)
		}
	case Bit, VarBit:
		integerHash(uint64(len(v.text)))
		if err := textHash(v.text); err != nil {
			return 0, err
		}
	case Text, VarChar, BPChar, Name, Bytea, Char:
		s := v.text
		if v.typ.id == BPChar {
			s = strings.TrimRight(s, " ")
		}
		if g.usage.Collation.ID != 0 {
			var err error
			h, err = g.usage.Collation.HashText(ctx, h, s)
			if err != nil {
				return 0, err
			}
		} else if err := textHash(s); err != nil {
			return 0, err
		}
	case UUID:
		for _, b := range v.uuid {
			byteHash(b)
		}
	default:
		return 0, fmt.Errorf("unsupported grouping type")
	}
	return h, ctx.Err()
}

func groupingTextEqual(ctx context.Context, a, b string) (bool, error) {
	if len(a) != len(b) {
		return false, ctx.Err()
	}
	for offset := 0; offset < len(a); offset += 1024 {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		end := min(offset+1024, len(a))
		if a[offset:end] != b[offset:end] {
			return false, ctx.Err()
		}
	}
	return true, ctx.Err()
}

func groupingTextHash(ctx context.Context, seed uint64, text string) (uint64, error) {
	for i := range len(text) {
		if i&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return 0, err
			}
		}
		seed = (seed ^ uint64(text[i])) * 1099511628211
	}
	return seed, ctx.Err()
}
