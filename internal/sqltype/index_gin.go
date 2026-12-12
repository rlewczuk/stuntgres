package sqltype

import (
	"cmp"
	"context"
	"encoding/binary"
	"fmt"
	"strings"

	"stuntgres/internal/sqlstate"
)

// lookupGinIndexClass supplies bootstrap facts only. Live binding uses catalog
// descriptors and the selected family's registered support capabilities.
func lookupGinIndexClass(name string) (IndexClass, bool) {
	d := IndexClassDefinition{Name: name, FamilyName: name, Method: 2742, Gin: true}
	switch name {
	case "array_ops":
		d.OID, d.Family, d.Input, d.Storage = 10064, 2745, 2277, 2283
	case "tsvector_ops":
		d.OID, d.Family, d.Input, d.Storage = 10073, 3659, uint32(TSVector), uint32(Text)
	case "jsonb_ops":
		d.OID, d.Family, d.Input, d.Storage = 10090, 4036, uint32(JSONB), uint32(Text)
	case "jsonb_path_ops":
		d.OID, d.Family, d.Input, d.Storage = 10091, 4037, uint32(JSONB), uint32(Int4)
	default:
		return IndexClass{}, false
	}
	return NewIndexClass(d), true
}

// GinToken categories cannot alias ordinary elements, lexemes, or each other.
type GinTokenKind uint8

const (
	GinOrdinary GinTokenKind = iota
	GinNullElement
	GinEmptyItem
	GinNullItem
)

type GinToken struct {
	Kind    GinTokenKind
	Tag     byte // hstore's K/N/V prefix; Lexeme borrows the unprefixed payload.
	Element Value
	Lexeme  string
	trigram *IndexAuthority
}

// GinBinding owns the exact key/element generations and scalar comparison.
// Its dictionary ordering is internal, not an SQL ordering/index capability.
type GinBinding struct {
	Usage      Usage
	Class      IndexClass
	element    *Descriptor
	comparison Comparison
	scalar     bool
	intarray   bool
	jsonb      ginJSONBProvider
	hstore     bool
}

func BindGinTokens(u Usage, class IndexClass) (GinBinding, error) {
	p := GinBinding{Usage: u, Class: class}
	if !class.IsGin() || !class.Accepts(u.Type) {
		return p, fmt.Errorf("invalid GIN token binding")
	}
	if class.IsTrigramGin() {
		p.element = class.trigramStorage
		return p, nil
	}
	if base := u.Type.BaseType(); base.IsHstore() || class.Support(1).Provider == HstoreGinSupport {
		if !validHstoreGinBinding(u, class, base) {
			return GinBinding{}, fmt.Errorf("invalid installed hstore GIN support")
		}
		p.hstore = true
		return p, nil
	}
	if class.Support(3).Provider == IntarrayGINIndexSupport {
		base := u.Type.BaseType()
		p.element = base.Element()
		if class.InputOID() != 1007 || class.StorageOID() != uint32(Int4) ||
			base.ID() != 1007 || !base.IsArray() || p.element == nil || p.element.ID() != Int4 ||
			!validIntarrayGINSupports(class) {
			return GinBinding{}, fmt.Errorf("invalid intarray GIN token authority")
		}
		p.intarray = true
		var err error
		p.comparison, err = BindComparison(p.element, p.element, u.Collation, false)
		return p, err
	}
	if class.InputOID() == 2277 {
		p.element = u.Type.BaseType().Element()
		base := p.element.BaseType()
		_, ordering := ComparisonCapabilities(base)
		if !ordering {
			return p, sqlstate.New("0A000", "GIN array element token provider is unsupported")
		}
		var err error
		p.comparison, err = BindComparison(base, base, u.Collation, false)
		return p, err
	}
	switch class.InputOID() {
	case uint32(Bit), uint32(VarBit), 3500, uint32(Money), uint32(Inet), uint32(Cidr), uint32(Macaddr), uint32(Macaddr8), uint32(UUID), uint32(Oid),
		uint32(Int2), uint32(Int4), uint32(Int8), uint32(Float4), uint32(Float8), uint32(Bool),
		uint32(Date), uint32(Time), uint32(Timetz), uint32(Timestamp), uint32(Timestamptz), uint32(Interval),
		uint32(Text), uint32(VarChar), uint32(BPChar), uint32(Char), uint32(Name), uint32(Bytea):
		if class.Support(1).Authority == nil {
			return p, fmt.Errorf("missing scalar GIN installation authority")
		}
		p.scalar = true
		p.element = u.Type
		base := u.Type.BaseType()
		var err error
		p.comparison, err = BindComparison(base, base, u.Collation, false)
		return p, err
	}
	if class.InputOID() == uint32(JSONB) {
		switch class.FamilyOID() {
		case 4036:
			p.jsonb = ginJSONBOps
		case 4037:
			p.jsonb = ginJSONBPathOps
		default:
			return p, sqlstate.New("0A000", "GIN JSONB token provider is unsupported")
		}
		return p, nil
	}
	if class.InputOID() != uint32(TSVector) {
		return p, sqlstate.New("0A000", "GIN token provider is unsupported")
	}
	return p, nil
}
func (p GinBinding) Same(other GinBinding) bool {
	return p.Class == other.Class && p.SameTokenSemantics(other)
}

// SameTokenSemantics compares stored value-key semantics only. Its caller must
// first certify the old and new class and probe capabilities in their owners.
func (p GinBinding) SameTokenSemantics(other GinBinding) bool {
	return p.Usage == other.Usage &&
		p.element == other.element &&
		p.intarray == other.intarray &&
		p.scalar == other.scalar &&
		p.jsonb == other.jsonb &&
		p.hstore == other.hstore &&
		p.comparison.Equal(other.comparison)
}

func (p GinBinding) IsScalar() bool { return p.scalar }

func (p GinBinding) IsHstore() bool { return p.hstore }

func (p GinBinding) IsIntarray() bool { return p.intarray }

// ArrayTokenType is the exact element generation for an array extractor,
// including an installed intarray GIN class over a domain key.
func (p GinBinding) ArrayTokenType() *Descriptor {
	if p.scalar || p.Class.IsTrigramGin() {
		return nil
	}
	return p.element
}

// IsJSONB reports the lexeme-provider discriminator. It grants no ordering or
// SQL predicate authority; the scalar jsonb matcher remains the sole authority.
func (p GinBinding) IsJSONB() bool { return p.jsonb != ginJSONBNone }

// JSONBPathOps selects the path-hash dictionary rather than flag+payload keys.
func (p GinBinding) JSONBPathOps() bool { return p.jsonb == ginJSONBPathOps }

// WithElementComparison captures the default B-tree comparator selected for
// array keys, whose GIN class has no explicit comparison support member.
func (p GinBinding) WithElementComparison(comparison Comparison) (GinBinding, error) {
	if p.scalar || p.intarray || p.Class.IsTrigramGin() || p.element == nil || comparison.left != p.comparison.left || comparison.right != p.comparison.right {
		return GinBinding{}, fmt.Errorf("invalid GIN element comparison capture")
	}
	p.comparison = comparison
	return p, nil
}

func (p GinBinding) ElementComparison() (Comparison, bool) {
	return p.comparison, p.element != nil && !p.scalar && !p.intarray && !p.Class.IsTrigramGin()
}
func (p GinBinding) Extract(ctx context.Context, v Value, emit func(GinToken) error) error {
	return p.ExtractWithEnvironment(ctx, v, emit, InputEnvironment{})
}
func (p GinBinding) ExtractWithEnvironment(ctx context.Context, v Value, emit func(GinToken) error, input InputEnvironment) error {
	return p.extractWithEnvironment(ctx, v, emit, input, 2)
}

// ExtractQueryWithEnvironment is the selected extractQuery callback, not a
// replay of extractValue for a probe. The native token representation is shared.
func (p GinBinding) ExtractQueryWithEnvironment(ctx context.Context, v Value, emit func(GinToken) error, input InputEnvironment) error {
	return p.extractWithEnvironment(ctx, v, emit, input, 3)
}

func (p GinBinding) extractWithEnvironment(ctx context.Context, v Value, emit func(GinToken) error, input InputEnvironment, slot uint16) error {
	extracted, err := p.PrepareExtract(ctx, v, input, slot)
	if err != nil {
		return err
	}
	return extracted.Emit(ctx, emit)
}

// ValidTokenShape checks the physical token payload without invoking the
// selected comparison callback. Integrity checks separately validate ordering.
func (p GinBinding) ValidTokenShape(token GinToken) bool {
	if token.Kind > GinNullItem {
		return false
	}
	if p.hstore {
		return token.Element == (Value{}) && validHstoreGinToken(token)
	}
	if token.Tag != 0 {
		return false
	}
	if p.Class.IsTrigramGin() {
		return p.ValidTrigramToken(token)
	}
	if p.scalar {
		if token.Kind == GinNullItem {
			return token.Element == (Value{}) && token.Lexeme == ""
		}
		return token.Kind == GinOrdinary && token.Element.typ == p.Usage.Type && !token.Element.null && token.Lexeme == ""
	}
	if token.Kind != GinOrdinary {
		return token.Element == (Value{}) && token.Lexeme == "" && (token.Kind != GinNullElement || p.element != nil)
	}
	if p.element != nil {
		return token.Lexeme == "" && token.Element.typ == p.element && !token.Element.null
	}
	return token.Element == (Value{}) && token.Lexeme != ""
}

func (p GinBinding) Compare(ctx context.Context, a, b GinToken, input InputEnvironment) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	trigram := p.Class.IsTrigramGin()
	if trigram {
		if !p.ValidTrigramToken(a) || !p.ValidTrigramToken(b) {
			return 0, fmt.Errorf("foreign trigram GIN token")
		}
	} else if a.trigram != nil || b.trigram != nil {
		return 0, fmt.Errorf("foreign trigram GIN token")
	}
	if a.Kind > GinNullItem || b.Kind > GinNullItem {
		return 0, fmt.Errorf("invalid GIN token category")
	}
	if p.hstore {
		if !validHstoreGinToken(a) || !validHstoreGinToken(b) {
			return 0, fmt.Errorf("invalid hstore GIN token")
		}
	} else if a.Tag != 0 || b.Tag != 0 {
		return 0, fmt.Errorf("foreign GIN token tag")
	}
	if p.element == nil && (a.Element.typ != nil || b.Element.typ != nil) {
		return 0, fmt.Errorf("non-lexeme GIN token")
	}
	if p.element != nil && (a.Lexeme != "" || b.Lexeme != "") {
		return 0, fmt.Errorf("non-element GIN token")
	}
	if a.Kind < b.Kind {
		return -1, nil
	}
	if a.Kind > b.Kind {
		return 1, nil
	}
	if a.Kind != GinOrdinary {
		return 0, nil
	}
	if p.intarray && (a.Element.typ != p.element || b.Element.typ != p.element || a.Element.null || b.Element.null) {
		return 0, fmt.Errorf("foreign GIN intarray token")
	}
	if p.scalar || p.intarray || trigram || p.element == nil {
		body, err := enterIndexSupport(input, p.Class.Support(1), 1)
		if err != nil {
			return 0, err
		}
		defer body.Leave()
		if p.intarray {
			return p.comparison.Compare(ctx, a.Element, b.Element, input)
		}
	}
	if trigram {
		return cmp.Compare(a.Element.integer, b.Element.integer), nil
	}
	if p.hstore {
		if order := cmp.Compare(a.Tag, b.Tag); order != 0 {
			return order, nil
		}
		return strings.Compare(a.Lexeme, b.Lexeme), nil
	}
	if p.element == nil {
		switch p.jsonb {
		case ginJSONBOps:
			if a.Lexeme == "" || b.Lexeme == "" {
				return 0, fmt.Errorf("empty JSONB GIN token")
			}
			return strings.Compare(a.Lexeme, b.Lexeme), nil
		case ginJSONBPathOps:
			if len(a.Lexeme) != 4 || len(b.Lexeme) != 4 {
				return 0, fmt.Errorf("invalid JSONB path GIN token")
			}
			left := int32(binary.BigEndian.Uint32([]byte(a.Lexeme)))
			right := int32(binary.BigEndian.Uint32([]byte(b.Lexeme)))
			switch {
			case left < right:
				return -1, nil
			case left > right:
				return 1, nil
			}
			return 0, nil
		}
		return strings.Compare(a.Lexeme, b.Lexeme), nil
	}
	if a.Element.typ != p.element || b.Element.typ != p.element {
		return 0, fmt.Errorf("foreign GIN token generation")
	}
	base := p.element.BaseType()
	if p.scalar && p.Class.InputOID() == uint32(BPChar) {
		if a.Element.null || b.Element.null {
			return 0, fmt.Errorf("invalid scalar GIN token")
		}
		return compareIndexBPChar(ctx, p.comparison.inputCollation, a.Element, b.Element)
	}
	if p.scalar && p.Class.InputOID() == uint32(Oid) && base.id == Int4 {
		if a.Element.null || b.Element.null {
			return 0, fmt.Errorf("invalid scalar GIN token")
		}
		return compareIndexOIDInt4(a.Element, b.Element), nil
	}
	a.Element.typ, b.Element.typ = base, base
	return p.comparison.Compare(ctx, a.Element, b.Element, input)
}
