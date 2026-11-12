package tsdict

import (
	"context"
	"slices"
	"stuntgres/internal/fts"
	"stuntgres/internal/sqltype/unicode16"
)

// SimpleDictionary is an immutable whole-token normalizer, not a tokenizer.
type SimpleDictionary struct {
	accept    bool
	stopwords string
	words     []string
}

// DefaultSimpleDictionary is the immutable resource-free bootstrap state.
var DefaultSimpleDictionary = &SimpleDictionary{accept: true}

func CompileSimpleDictionary(ctx context.Context, accept bool, stopwords string) (*SimpleDictionary, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	words, err := loadDictionaryStopwords(ctx, stopwords)
	if err != nil {
		return nil, err
	}
	return &SimpleDictionary{accept: accept, stopwords: stopwords, words: words}, nil
}

func (d *SimpleDictionary) Configured(accept bool, stopwords string) bool {
	return d != nil && d.accept == accept && d.stopwords == stopwords
}

func (*SimpleDictionary) Filtering() bool { return false }

func (d *SimpleDictionary) Lexize(ctx context.Context, input string) (fts.LexicalResult, error) {
	token, err := unicode16.ConvertCase(ctx, input, unicode16.Lower, unicode16.ASCII)
	if err != nil {
		return fts.LexicalResult{}, err
	}
	_, stopped := slices.BinarySearch(d.words, token)
	if token == "" || stopped {
		return fts.LexicalResult{Recognized: true}, ctx.Err()
	}
	if !d.accept {
		return fts.LexicalResult{}, ctx.Err()
	}
	return fts.LexicalResult{Recognized: true, Lexemes: []fts.Lexeme{{Text: token}}}, ctx.Err()
}
