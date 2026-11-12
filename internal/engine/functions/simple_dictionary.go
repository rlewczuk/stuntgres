package functions

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"stuntgres/internal/engine/tsdict"
	"stuntgres/internal/fts"
)

func CompileUnaccentDictionary(ctx context.Context, name string) (*unaccentMatcher, error) {
	if err := tsdict.CheckDictionaryResourceName(ctx, name); err != nil {
		return nil, err
	}
	if name == "unaccent" {
		return StockUnaccent, nil
	}
	path := name + ".rules"
	_, err := tsdict.DictionaryResources.ReadFile(path)
	if err == nil {
		return nil, fmt.Errorf("stuntgres: uncompiled dictionary resource %s", path)
	}
	reason := err.Error()
	if errors.Is(err, fs.ErrNotExist) {
		reason = "No such file or directory"
	}
	return nil, tsdict.DictionaryError("F0000", fmt.Sprintf(`could not open unaccent file "%s": %s`, path, reason))
}

func (*unaccentMatcher) Filtering() bool { return true }

// Lexize retains the filtering provider's recognized/unrecognized distinction.
func (p *unaccentMatcher) Lexize(ctx context.Context, input string) (fts.LexicalResult, error) {
	token, changed, err := p.lexize(ctx, p.init(), input)
	if err != nil {
		return fts.LexicalResult{}, err
	}
	if !changed {
		return fts.LexicalResult{}, ctx.Err()
	}
	return fts.LexicalResult{Recognized: true, Lexemes: []fts.Lexeme{{Text: token}}}, ctx.Err()
}
