package sqltype

import (
	"context"
	"fmt"
)

// WithHstoreGinTypes captures the live formal type generations after the
// catalog has authenticated the installed class and its declared members.
func (c IndexClass) WithHstoreGinTypes(hstore, texts *Descriptor) IndexClass {
	c.ginHstore, c.ginHstoreTexts = hstore, texts
	return c
}

func (c IndexClass) HstoreGinTypes() (hstore, texts *Descriptor) {
	return c.ginHstore, c.ginHstoreTexts
}

func validHstoreGinBinding(u Usage, class IndexClass, base *Descriptor) bool {
	texts := class.ginHstoreTexts
	if !base.IsHstore() || class.ginHstore != base || class.InputOID() != uint32(base.ID()) ||
		class.MethodOID() != 2742 || class.StorageOID() != uint32(Text) || class.OID() == 0 || class.FamilyOID() == 0 ||
		!texts.IsBuiltin() || texts.ID() != 1009 || !texts.IsArray() || !texts.Concrete() ||
		texts.Element().ID() != Text || !texts.Element().IsBuiltin() || !u.validCollation() {
		return false
	}
	comparator := class.Support(1)
	if comparator.Authority == nil || comparator.Routine != 360 {
		return false
	}
	for slot := 1; slot <= 4; slot++ {
		support := class.Support(slot)
		search := class.Search(slot)
		if support.Provider != HstoreGinSupport || support.Authority != comparator.Authority ||
			support.Class != class.OID() || support.Family != class.FamilyOID() ||
			support.Left != class.InputOID() || support.Right != support.Left ||
			support.Member == 0 || support.Routine == 0 || support.Revision == 0 || support.RoutineRevision == 0 ||
			support.ClassRevision == 0 || support.ClassRevision != comparator.ClassRevision ||
			support.FamilyRevision == 0 || support.FamilyRevision != comparator.FamilyRevision ||
			search.Member == 0 || search.Operator == 0 || search.Routine == 0 ||
			search.MemberRevision == 0 || search.OperatorRevision == 0 || search.RoutineRevision == 0 {
			return false
		}
	}
	return true
}

func validHstoreGinToken(token GinToken) bool {
	switch token.Kind {
	case GinOrdinary:
		switch token.Tag {
		case 'K', 'V':
			return true
		case 'N':
			return token.Lexeme == ""
		}
	case GinEmptyItem, GinNullItem:
		return token.Tag == 0 && token.Lexeme == ""
	}
	return false
}

func walkHstoreGinPairs(ctx context.Context, pairs []hstorePair, emit func(GinToken) error) error {
	for i := range pairs {
		if err := ctx.Err(); err != nil {
			return err
		}
		pair := &pairs[i]
		if err := emit(GinToken{Tag: 'K', Lexeme: pair.key}); err != nil {
			return err
		}
		token := GinToken{Tag: 'N'}
		if !pair.null {
			token = GinToken{Tag: 'V', Lexeme: pair.value}
		}
		if err := emit(token); err != nil {
			return err
		}
	}
	return ctx.Err()
}

// ExtractHstoreQueryWithEnvironment enters the captured query support once.
// The query has the operator's formal type, not the domain usage of the key.
// allNonNull is the ALL search mode, distinct from a strict SQL NULL query.
func (p GinBinding) ExtractHstoreQueryWithEnvironment(
	ctx context.Context,
	strategy int16,
	v Value,
	emit func(GinToken) error,
	input InputEnvironment,
) (allNonNull bool, err error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if !p.hstore {
		return false, fmt.Errorf("stuntgres: foreign GIN hstore query")
	}
	var formal *Descriptor
	switch strategy {
	case 7:
		formal = p.Class.ginHstore
	case 9:
		formal = p.Class.ginHstoreTexts.Element()
	case 10, 11:
		formal = p.Class.ginHstoreTexts
	default:
		return false, fmt.Errorf("stuntgres: invalid GIN hstore strategy")
	}
	if v.typ != formal {
		return false, fmt.Errorf("stuntgres: foreign GIN hstore query type")
	}
	if v.null {
		return false, ctx.Err()
	}
	body, err := enterIndexSupport(input, p.Class.Support(3), 3)
	if err != nil {
		return false, err
	}
	defer body.Leave()
	switch strategy {
	case 7:
		if err := v.checkHstore(formal); err != nil {
			return false, err
		}
		if err := walkHstoreGinPairs(ctx, v.hstorePayload().pairs, emit); err != nil {
			return false, err
		}
		return len(v.hstorePayload().pairs) == 0, nil
	case 9:
		if err := emit(GinToken{Tag: 'K', Lexeme: v.text}); err != nil {
			return false, err
		}
		return false, ctx.Err()
	default: // 10 ?| and 11 ?&
		if v.arrayPayload() == nil {
			return false, fmt.Errorf("stuntgres: invalid GIN hstore query array payload")
		}
		emitted := false
		for i := range v.arrayPayload().elements {
			if err := ctx.Err(); err != nil {
				return false, err
			}
			element := &v.arrayPayload().elements[i]
			if element.null {
				continue
			}
			if err := emit(GinToken{Tag: 'K', Lexeme: element.text}); err != nil {
				return false, err
			}
			emitted = true
		}
		return strategy == 11 && !emitted, ctx.Err()
	}
}
