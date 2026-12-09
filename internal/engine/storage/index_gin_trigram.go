package storage

import (
	"context"
	"fmt"

	"stuntgres/internal/sqltype"
)

// GinTrigramCandidates reads only selected dictionary postings, or the
// non-NULL membership when no necessary key exists. Every candidate is lossy
// and its visibility and scalar recheck belong to the admitted query source.
func GinTrigramCandidates(ctx context.Context, root *GinRoot, ordinal int, probe sqltype.TrigramProbe, input sqltype.InputEnvironment) ([]GinPosting, error) {
	if root == nil || ordinal < 0 || ordinal >= len(root.Columns) || len(root.Pending) != 0 && len(root.Pending) != len(root.Columns) {
		return nil, fmt.Errorf("stuntgres: invalid trigram GIN probe ordinal")
	}
	main := &root.Columns[ordinal]
	var pending *GinColumn
	if len(root.Pending) != 0 {
		pending = &root.Pending[ordinal]
		if !main.Binding.Same(pending.Binding) {
			return nil, fmt.Errorf("stuntgres: foreign trigram GIN pending binding")
		}
	}
	probe, err := main.Binding.PrepareTrigramQuery(ctx, probe, input)
	if err != nil {
		return nil, err
	}
	var bulk, deferred []GinPosting
	if probe.AllNonNull() {
		bulk = main.NonNull
		if pending != nil {
			deferred = pending.NonNull
		}
	} else if probe.KeyCount() != 0 {
		required, err := main.Binding.TrigramPostingThreshold(ctx, probe, input)
		if err != nil {
			return nil, err
		}
		// GIN assigns a complete row version to one portion (never individual
		// token incidences), so counts cannot straddle main and pending.
		bulk, err = ginTrigramMatches(ctx, main, probe, required, input)
		if err != nil {
			return nil, err
		}
		if pending != nil {
			deferred, err = ginTrigramMatches(ctx, pending, probe, required, input)
			if err != nil {
				return nil, err
			}
		}
	}
	if len(bulk) == 0 {
		return deferred, ctx.Err()
	}
	if len(deferred) == 0 {
		return bulk, ctx.Err()
	}
	return CombineGinPostings(ctx, bulk, deferred, false)
}

func ginTrigramMatches(ctx context.Context, column *GinColumn, probe sqltype.TrigramProbe, required int, input sqltype.InputEnvironment) ([]GinPosting, error) {
	var small [8]ginPostingCursor
	heap := small[:0]
	if probe.KeyCount() > len(small) {
		heap = make([]ginPostingCursor, 0, probe.KeyCount())
	}
	for k := range probe.KeyCount() {
		postings, err := column.Lookup(ctx, column.Binding.TrigramQueryToken(probe, k), input)
		if err != nil {
			return nil, err
		}
		if len(postings) != 0 {
			heap = append(heap, ginPostingCursor{postings: postings})
		} else if len(heap)+probe.KeyCount()-k-1 < required {
			return nil, ctx.Err()
		}
	}
	if len(heap) == 0 {
		return nil, ctx.Err()
	}
	if len(heap) == 1 {
		return heap[0].postings, ctx.Err()
	}
	for i := len(heap)/2 - 1; i >= 0; i-- {
		if err := siftGinPostingCursor(ctx, heap, i); err != nil {
			return nil, err
		}
	}
	var result []GinPosting
	for len(heap) >= required {
		current := heap[0].postings[0]
		hits := 0
		for len(heap) != 0 && heap[0].postings[0] == current {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			hits++
			heap[0].postings = heap[0].postings[1:]
			if len(heap[0].postings) == 0 {
				heap[0] = heap[len(heap)-1]
				heap = heap[:len(heap)-1]
			}
			if len(heap) > 1 {
				if err := siftGinPostingCursor(ctx, heap, 0); err != nil {
					return nil, err
				}
			}
		}
		if hits >= required {
			result = append(result, current)
		}
	}
	return result, ctx.Err()
}
