package index

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

// Only ordinary hstore query tokens are emitted. Their tag and borrowed
// lexeme are exactly the dictionary's bytewise comparison identity.
type hstoreGinQueryToken struct {
	lexeme string
	tag    byte
}

func (token hstoreGinQueryToken) lookup(ctx context.Context, column *storage.GinColumn, input sqltype.InputEnvironment) ([]storage.GinPosting, error) {
	return column.Lookup(ctx, sqltype.GinToken{Tag: token.tag, Lexeme: token.lexeme}, input)
}

// GinHstoreCandidates returns logical dictionary candidates only. Containment
// requires the owning scalar predicate to recheck which value belongs to each
// key; the three existence strategies are exact.
func GinHstoreCandidates(
	ctx context.Context,
	root *storage.GinRoot,
	ordinal int,
	strategy int,
	query sqltype.Value,
	input sqltype.InputEnvironment,
) ([]storage.GinPosting, bool, error) {
	if root == nil || ordinal < 0 || ordinal >= len(root.Columns) || len(root.Pending) != 0 && len(root.Pending) != len(root.Columns) {
		return nil, false, fmt.Errorf("stuntgres: invalid GIN hstore probe ordinal")
	}
	if strategy != 7 && strategy != 9 && strategy != 10 && strategy != 11 {
		return nil, false, fmt.Errorf("stuntgres: invalid GIN hstore strategy")
	}
	main := &root.Columns[ordinal]
	if !main.Binding.IsHstore() {
		return nil, false, fmt.Errorf("stuntgres: foreign GIN hstore probe")
	}
	var pending *storage.GinColumn
	if len(root.Pending) != 0 {
		pending = &root.Pending[ordinal]
		if !pending.Binding.Same(main.Binding) {
			return nil, false, fmt.Errorf("stuntgres: foreign GIN hstore pending binding")
		}
	}

	// Collect distinct tokens in extraction order before entering comparison
	// support. Repeated emissions stay in the small buffer until a third
	// distinct token needs the set; neither case copies the lexeme bytes.
	var scratch [2]hstoreGinQueryToken
	tokens := scratch[:0]
	var seen map[hstoreGinQueryToken]struct{}
	allNonNull, err := main.Binding.ExtractHstoreQueryWithEnvironment(ctx, int16(strategy), query, func(token sqltype.GinToken) error {
		key := hstoreGinQueryToken{lexeme: token.Lexeme, tag: token.Tag}
		if seen == nil {
			for _, old := range tokens {
				if old == key {
					return nil
				}
			}
			if len(tokens) == len(scratch) {
				seen = make(map[hstoreGinQueryToken]struct{})
				for _, old := range tokens {
					seen[old] = struct{}{}
				}
			}
		} else if _, ok := seen[key]; ok {
			return nil
		}
		if seen != nil {
			seen[key] = struct{}{}
		}
		tokens = append(tokens, key)
		return nil
	}, input)
	if err != nil {
		return nil, false, err
	}
	recheck := strategy == 7
	if !allNonNull && len(tokens) == 0 {
		return nil, recheck, ctx.Err()
	}

	if strategy == 10 && len(tokens) > 1 {
		postings, err := unionHstoreGinPostings(ctx, main, pending, tokens, input)
		return postings, false, err
	}

	// Remaining probes either intersect their tokens or look up a single one.
	mainPostings := main.NonNull
	if !allNonNull {
		mainPostings, err = intersectHstoreGinPostings(ctx, main, tokens, input)
		if err != nil {
			return nil, false, err
		}
	}
	if pending == nil {
		return mainPostings, recheck, ctx.Err()
	}
	// Whole row versions reside in one tier, so intersecting each tier before
	// the union preserves the same posting identities as a union per token.
	pendingPostings := pending.NonNull
	if !allNonNull {
		pendingPostings, err = intersectHstoreGinPostings(ctx, pending, tokens, input)
		if err != nil {
			return nil, false, err
		}
	}
	if len(mainPostings) == 0 {
		return pendingPostings, recheck, ctx.Err()
	}
	if len(pendingPostings) == 0 {
		return mainPostings, recheck, ctx.Err()
	}
	postings, err := storage.CombineGinPostings(ctx, mainPostings, pendingPostings, false)
	if err != nil {
		return nil, false, err
	}
	return postings, recheck, nil
}

func intersectHstoreGinPostings(
	ctx context.Context,
	column *storage.GinColumn,
	tokens []hstoreGinQueryToken,
	input sqltype.InputEnvironment,
) ([]storage.GinPosting, error) {
	var result []storage.GinPosting
	for i, token := range tokens {
		postings, err := token.lookup(ctx, column, input)
		if err != nil {
			return nil, err
		}
		if len(postings) == 0 {
			return nil, ctx.Err()
		}
		if i == 0 {
			result = postings
			continue
		}
		result, err = storage.CombineGinPostings(ctx, result, postings, true)
		if err != nil || len(result) == 0 {
			return result, err
		}
	}
	return result, ctx.Err()
}

func unionHstoreGinPostings(
	ctx context.Context,
	main, pending *storage.GinColumn,
	tokens []hstoreGinQueryToken,
	input sqltype.InputEnvironment,
) ([]storage.GinPosting, error) {
	var scratch [2]storage.GinPostingList
	lists := scratch[:0]
	for _, column := range [2]*storage.GinColumn{main, pending} {
		if column == nil {
			continue
		}
		for _, token := range tokens {
			postings, err := token.lookup(ctx, column, input)
			if err != nil {
				return nil, err
			}
			if len(postings) != 0 {
				lists = append(lists, storage.GinPostingList{Postings: postings})
			}
		}
	}
	if len(lists) == 2 {
		return storage.CombineGinPostings(ctx, lists[0].Postings, lists[1].Postings, false)
	}
	return storage.UnionGinPostingLists(ctx, lists)
}
