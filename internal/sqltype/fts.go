package sqltype

import (
	"context"
	"fmt"
	"stuntgres/internal/fts"
)

func IsFTS(id ID) bool { return id == TSVector || id == TSQuery }

// TSVectorValue wraps an immutable decoded vector with the result's SQL type.
func TSVectorValue(d *Descriptor, vector *fts.Vector) (Value, error) {
	if d == nil || d.ID() != TSVector || !vector.Valid() {
		return Value{}, fmt.Errorf("invalid tsvector result authority")
	}
	return Value{typ: d, payload: vector}, nil
}

// TSQueryValue wraps a constructed immutable arena without text re-input.
func TSQueryValue(d *Descriptor, query *fts.Query) (Value, error) {
	if d == nil || d.ID() != TSQuery || !query.Valid() {
		return Value{}, fmt.Errorf("invalid tsquery result authority")
	}
	return Value{typ: d, payload: query}, nil
}

// LexicalArray projects internal dictionary metadata at the SQL boundary only.
func LexicalArray(d *Descriptor, result fts.LexicalResult) (Value, error) {
	if d == nil || d.ID() != TextArray || !d.IsArray() || d.Element().ID() != Text {
		return Value{}, fmt.Errorf("invalid dictionary result descriptor")
	}
	if !result.Recognized {
		return Null(d), nil
	}
	if len(result.Lexemes) == 0 {
		return OwnedArrayValue(d, nil, nil)
	}
	values := make([]Value, len(result.Lexemes))
	for i, lexeme := range result.Lexemes {
		values[i] = String(d.Element(), lexeme.Text)
	}
	return OwnedArrayValue(d, []ArrayDimension{{Lower: 1, Length: int32(len(values))}}, values)
}

// FTSInputNotices belongs to an operation, never to a stored datum or codec.
type FTSInputNotices interface {
	EmptyQuery(context.Context, string)
	FTSLiteral(int) FTSInputNotices
	FTSParameter(int, bool) FTSInputNotices
}

func (d *Descriptor) ftsInput(ctx context.Context, text string, input InputEnvironment) (Value, error) {
	v := Value{typ: d}
	if d.id == TSVector {
		payload, err := fts.ParseVector(ctx, text)
		if err != nil {
			return Value{}, err
		}
		v.payload = payload
	} else {
		payload, err := fts.ParseQuery(ctx, text)
		if err != nil {
			return Value{}, err
		}
		v.payload = payload
		if payload.Empty() && input.FTS != nil {
			input.FTS.EmptyQuery(ctx, text)
		}
	}
	return v, nil
}
func (v Value) validFTS() bool {
	return v.typ != nil &&
		((v.typ.BaseType().id == TSVector && v.ftsVectorPayload().Valid() && v.ftsQueryPayload() == nil) ||
			(v.typ.BaseType().id == TSQuery && v.ftsQueryPayload().Valid() && v.ftsVectorPayload() == nil))
}
func (d *Descriptor) ftsOutput(v Value) (string, error) {
	if v.typ != d || v.null || !v.validFTS() {
		return "", fmt.Errorf("invalid FTS payload")
	}
	if d.id == TSVector {
		return v.ftsVectorPayload().String(), nil
	}
	return v.ftsQueryPayload().String(), nil
}
func (a Value) sameFTS(ctx context.Context, b Value) (bool, error) {
	if a.ftsVectorPayload() != nil || b.ftsVectorPayload() != nil {
		return a.ftsVectorPayload().Equal(ctx, b.ftsVectorPayload())
	}
	return a.ftsQueryPayload().Equal(ctx, b.ftsQueryPayload())
}

// TSVectorLexemeView projects canonical immutable strings, without exposing the
// vector's mutable representation or allocating a method-value closure.
type TSVectorLexemeView struct{ vector *fts.Vector }

func (v TSVectorLexemeView) Count() int      { return v.vector.LexemeCount() }
func (v TSVectorLexemeView) At(i int) string { return v.vector.LexemeAt(i) }
func TSVectorLexemes(v Value, expected *Descriptor) (TSVectorLexemeView, error) {
	if expected == nil || !expected.Concrete() || expected.BaseType().ID() != TSVector || v.typ != expected || v.null || !v.validFTS() {
		return TSVectorLexemeView{}, fmt.Errorf("invalid tsvector lexeme authority")
	}
	return TSVectorLexemeView{vector: v.ftsVectorPayload()}, nil
}
