package sqltype

import (
	"context"
	"fmt"

	"stuntgres/internal/trgm"
)

// GinExtraction is the immutable native extract result. It borrows existing
// datum storage, not the entered callback or its execution environment.
type GinExtraction struct {
	value   Value
	element *Descriptor
	lexemes TSVectorLexemeView
	scalar  bool
	jsonb   ginJSONBProvider
	trigram *IndexAuthority
	keys    []uint32
	hstore  bool
}

// PrepareExtract runs exactly the selected whole-input value/query callback.
// Its lexical body ends before the caller consumes tokens or compares them.
func (p GinBinding) PrepareExtract(ctx context.Context, v Value, input InputEnvironment, slot uint16) (GinExtraction, error) {
	if err := ctx.Err(); err != nil {
		return GinExtraction{}, err
	}
	if v.typ != p.Usage.Type || slot != 2 && (slot != 3 || p.intarray) {
		return GinExtraction{}, fmt.Errorf("foreign GIN extraction authority")
	}
	if p.Class.IsTrigramGin() && slot != 2 {
		return GinExtraction{}, fmt.Errorf("trigram GIN query requires a search strategy")
	}
	if p.hstore && (slot != 2 || v.typ.BaseType() != p.Class.ginHstore) {
		return GinExtraction{}, fmt.Errorf("foreign GIN hstore extraction authority")
	}
	if v.null {
		return GinExtraction{value: v, element: p.element, scalar: p.scalar}, nil
	}
	body, err := enterIndexSupport(input, p.Class.Support(int(slot)), slot)
	if err != nil {
		return GinExtraction{}, err
	}
	defer body.Leave()
	result := GinExtraction{value: v, element: p.element, scalar: p.scalar}
	if p.Class.IsTrigramGin() {
		result.trigram = p.Class.Support(2).Authority
		result.keys, err = trgm.Distinct(ctx, v.text)
		return result, err
	}
	if p.hstore {
		result.value.typ = p.Class.ginHstore
		if err := result.value.checkHstore(p.Class.ginHstore); err != nil {
			return GinExtraction{}, err
		}
		result.hstore = true
		return result, nil
	}
	if p.scalar {
		return result, nil
	}
	if p.element != nil {
		if v.arrayPayload() == nil {
			return GinExtraction{}, fmt.Errorf("invalid GIN array payload")
		}
		for i := range v.ArrayLen() {
			if err := ctx.Err(); err != nil {
				return GinExtraction{}, err
			}
			if v.ArrayElement(i).typ != p.element {
				return GinExtraction{}, fmt.Errorf("foreign GIN element generation")
			}
		}
		return result, nil
	}
	if p.jsonb != ginJSONBNone {
		if v.jsonbPayload() == nil {
			return GinExtraction{}, fmt.Errorf("invalid JSONB GIN payload")
		}
		result.jsonb = p.jsonb
		return result, nil
	}
	result.lexemes, err = TSVectorLexemes(v, p.Usage.Type)
	return result, err
}

func (p GinExtraction) Emit(ctx context.Context, emit func(GinToken) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.value.null {
		return emit(GinToken{Kind: GinNullItem})
	}
	if p.hstore {
		if len(p.value.hstorePayload().pairs) == 0 {
			if err := emit(GinToken{Kind: GinEmptyItem}); err != nil {
				return err
			}
			return ctx.Err()
		}
		return walkHstoreGinPairs(ctx, p.value.hstorePayload().pairs, emit)
	}
	if p.scalar {
		return emit(GinToken{Element: p.value})
	}
	if p.trigram != nil {
		if len(p.keys) == 0 {
			return emit(GinToken{Kind: GinEmptyItem})
		}
		for _, key := range p.keys {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := emit(trigramGinToken(p.element, p.trigram, key)); err != nil {
				return err
			}
		}
		return ctx.Err()
	}
	if p.element != nil {
		if p.value.ArrayLen() == 0 {
			return emit(GinToken{Kind: GinEmptyItem})
		}
		for i := range p.value.ArrayLen() {
			if err := ctx.Err(); err != nil {
				return err
			}
			element := p.value.ArrayElement(i)
			token := GinToken{Element: element}
			if element.IsNull() {
				token = GinToken{Kind: GinNullElement}
			}
			if err := emit(token); err != nil {
				return err
			}
		}
	} else if p.jsonb != ginJSONBNone {
		if p.value.jsonbPayload() == nil {
			return fmt.Errorf("invalid JSONB GIN payload")
		}
		return walkJSONB(ctx, p.jsonb, &p.value.jsonbPayload().root, emit)
	} else {
		if p.lexemes.Count() == 0 {
			return emit(GinToken{Kind: GinEmptyItem})
		}
		for i := range p.lexemes.Count() {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := emit(GinToken{Lexeme: p.lexemes.At(i)}); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}
