package index

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

// GinIntarrayCandidates probes the installed sparse strategy numbers. The
// result owns no execution scope; the flag identifies strategies whose
// candidates still require the ordinary scalar predicate on visible heap rows.
func GinIntarrayCandidates(
	ctx context.Context,
	root *storage.GinRoot,
	ordinal, strategy int,
	query sqltype.Value,
	input sqltype.InputEnvironment,
) ([]storage.GinPosting, bool, error) {
	if root == nil || ordinal < 0 || ordinal >= len(root.Columns) || len(root.Pending) != 0 && len(root.Pending) != len(root.Columns) {
		return nil, false, fmt.Errorf("stuntgres: invalid GIN intarray probe ordinal")
	}
	main := &root.Columns[ordinal]
	var pending *storage.GinColumn
	if len(root.Pending) != 0 {
		pending = &root.Pending[ordinal]
		if !pending.Binding.Same(main.Binding) {
			return nil, false, fmt.Errorf("stuntgres: foreign GIN intarray pending binding")
		}
	}
	probe, err := main.Binding.PrepareIntarrayQuery(ctx, strategy, query, input)
	if err != nil || probe.NoCandidates() {
		return nil, false, err
	}

	keys := probe.KeyCount()
	listCount := keys
	if strategy == sqltype.GinIntarrayContained || strategy == sqltype.GinIntarrayEqual && keys == 0 {
		listCount++ // Only these search modes consult the empty-item token.
	}
	intersect := keys != 0 && (strategy == sqltype.GinIntarrayEqual || strategy == sqltype.GinIntarrayContains)
	count := listCount
	if pending != nil {
		count += listCount
	}
	var inline [16]storage.GinPostingList
	var lists []storage.GinPostingList
	if count <= len(inline) {
		lists = inline[:count]
	} else {
		lists = make([]storage.GinPostingList, count)
	}
	mainLists, pendingLists := lists[:listCount], lists[listCount:]
	mainEmpty, pendingEmpty := false, pending == nil
	for i := range listCount {
		token := sqltype.GinToken{Kind: sqltype.GinEmptyItem}
		if i < keys {
			token = probe.Key(i)
		}
		if !mainEmpty {
			postings, err := main.Lookup(ctx, token, input)
			if err != nil {
				return nil, false, err
			}
			mainLists[i].Postings = postings
			mainEmpty = intersect && len(postings) == 0
		}
		if !pendingEmpty {
			postings, err := pending.Lookup(ctx, token, input)
			if err != nil {
				return nil, false, err
			}
			pendingLists[i].Postings = postings
			pendingEmpty = intersect && len(postings) == 0
		}
		if mainEmpty && pendingEmpty {
			break
		}
	}

	var candidates []storage.GinPosting
	switch {
	case probe.SearchAll(), strategy == sqltype.GinIntarrayContains && keys == 0:
		var deferred []storage.GinPosting
		if pending != nil {
			deferred = pending.NonNull
		}
		candidates, err = ginUnionPortions(ctx, main.NonNull, deferred)
	case intersect:
		var bulk, deferred []storage.GinPosting
		if !mainEmpty {
			bulk, err = ginIntersectPostingLists(ctx, mainLists)
		}
		if err == nil && !pendingEmpty {
			deferred, err = ginIntersectPostingLists(ctx, pendingLists)
		}
		if err == nil {
			candidates, err = ginUnionPortions(ctx, bulk, deferred)
		}
	default:
		candidates, err = storage.UnionGinPostingLists(ctx, lists)
	}
	if err != nil {
		return nil, false, err
	}
	if strategy != sqltype.GinIntarrayMatch {
		recheck, err := probe.Consistent(ctx, input, len(candidates), nil, nil)
		if err != nil {
			return nil, false, err
		}
		return candidates, recheck, nil
	}

	// Each list remains sorted in exact posting identity; Boolean membership
	// demands neither a per-row map nor a candidate-by-key matrix.
	filter := ginPostingFilter{source: candidates}
	recheck, err := probe.Consistent(ctx, input, len(candidates), func(row, key int) (bool, error) {
		p := candidates[row]
		found, err := ginHasPosting(ctx, mainLists[key].Postings, p)
		if found || err != nil || pending == nil {
			return found, err
		}
		return ginHasPosting(ctx, pendingLists[key].Postings, p)
	}, filter.keep)
	if err != nil {
		return nil, false, err
	}
	return filter.result(), recheck, nil
}

func ginIntersectPostingLists(ctx context.Context, lists []storage.GinPostingList) ([]storage.GinPosting, error) {
	shortest := 0
	for i := 1; i < len(lists); i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(lists[i].Postings) < len(lists[shortest].Postings) {
			shortest = i
		}
	}
	base := lists[shortest].Postings
	if len(lists) == 1 {
		return base, ctx.Err()
	}
	filter := ginPostingFilter{source: base}
rows:
	for i, p := range base {
		for j, list := range lists {
			if j == shortest {
				continue
			}
			found, err := ginHasPosting(ctx, list.Postings, p)
			if err != nil {
				return nil, err
			}
			if !found {
				continue rows
			}
		}
		filter.keep(i)
	}
	return filter.result(), ctx.Err()
}

// A filter borrows any retained prefix, allocating only when an accepted
// item follows a gap. Its source may be an immutable dictionary list.
type ginPostingFilter struct {
	source, out []storage.GinPosting
	prefix      int
}

func (f *ginPostingFilter) keep(i int) {
	if i == f.prefix {
		f.prefix++
		return
	}
	if f.out == nil {
		f.out = append(f.out, f.source[:f.prefix]...)
	}
	f.out = append(f.out, f.source[i])
}

func (f *ginPostingFilter) result() []storage.GinPosting {
	if f.out != nil {
		return f.out
	}
	if f.prefix == 0 {
		return nil
	}
	return f.source[:f.prefix:f.prefix]
}
