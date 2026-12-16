package sqltype

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"

	"stuntgres/internal/sqlstate"
	"stuntgres/internal/trgm"
)

// TrigramProbe is an execution-local request for necessary keys, never a scalar
// predicate. Its typed operand and live threshold are not stored in any root.
type TrigramProbe struct {
	query     Value
	collation CollationRef
	threshold float64
	strategy  int16
	keys      []uint32
	required  int
	prepared  bool
	all       bool
}

func BindTrigramProbe(ctx context.Context, strategy int16, query Value, collation CollationRef, threshold float64) (TrigramProbe, error) {
	if err := ctx.Err(); err != nil {
		return TrigramProbe{}, err
	}
	if trigramSearchOrdinal(strategy) == 0 || query.typ == nil || query.typ.id != Text {
		return TrigramProbe{}, fmt.Errorf("invalid trigram probe strategy or operand")
	}
	if trigramThresholdStrategy(strategy) && (math.IsNaN(threshold) || threshold < 0 || threshold > 1) {
		return TrigramProbe{}, fmt.Errorf("invalid trigram probe threshold")
	}
	return TrigramProbe{query: query, strategy: strategy, collation: collation, threshold: threshold}, nil
}

// IndexSearch ordinals are consecutive even though the true family strategies
// skip the three distance roles.
func trigramSearchOrdinal(strategy int16) int {
	switch strategy {
	case 1:
		return 1
	case 3, 4, 5, 6, 7:
		return int(strategy) - 1
	case 9:
		return 7
	case 11:
		return 8
	}
	return 0
}

func trigramThresholdStrategy(strategy int16) bool {
	return strategy == 1 || strategy == 7 || strategy == 9
}

// Prepare resolves the necessary keys once for a sequence of exact GiST keys.
// GIN uses the same extraction inside its authenticated query callback.
func (p TrigramProbe) Prepare(ctx context.Context) (TrigramProbe, error) {
	next, err := p.extract(ctx)
	if err == nil {
		next.required = next.minimumMatches()
	}
	return next, err
}

func (p TrigramProbe) extract(ctx context.Context) (TrigramProbe, error) {
	if err := ctx.Err(); err != nil {
		return TrigramProbe{}, err
	}
	if p.prepared {
		return p, nil
	}
	if p.query.typ == nil || p.query.typ.id != Text || trigramSearchOrdinal(p.strategy) == 0 {
		return TrigramProbe{}, fmt.Errorf("unbound trigram probe")
	}
	p.prepared = true
	if p.query.null {
		return p, nil
	}
	var err error
	if trigramThresholdStrategy(p.strategy) {
		// Jaccard and the two extent scores are never negative, including
		// empty extraction. A zero threshold includes every non-NULL value.
		if p.threshold == 0 {
			p.all = true
			return p, nil
		}
		p.keys, err = trgm.Distinct(ctx, p.query.text)
	} else {
		// Do not assume that a different comparison profile preserves the
		// ASCII/C extraction used by the stored keys and scalar similarity.
		if !p.collation.Valid() || p.collation.Unicode() {
			p.all = true
			return p, nil
		}
		switch p.strategy {
		case 3, 4:
			p.keys, err = likeTrigramKeys(ctx, p.query.text)
		case 5, 6:
			p.keys, err = regexTrigramKeys(ctx, p.query.text, p.strategy == 6, p.collation)
		case 11:
			p.keys, err = trgm.Distinct(ctx, p.query.text)
		}
		p.all = len(p.keys) == 0
	}
	if err != nil {
		return TrigramProbe{}, err
	}
	return p, ctx.Err()
}

// Every key is necessary for equality and pattern strategies. Similarity's
// upper bound uses the same float4 division and widened comparison as the scalar
// score; taking an integer ceiling on the unrounded ratio is not equivalent.
func (p TrigramProbe) minimumMatches() int {
	n := len(p.keys)
	if n == 0 || !trigramThresholdStrategy(p.strategy) {
		return n
	}
	return 1 + sort.Search(n, func(i int) bool {
		return float64(float32(i+1)/float32(n)) >= p.threshold
	})
}

// Maybe tests the shared necessary conditions for one exact GiST key. Even
// identical trigram sets do not establish equality, match, or a distance.
func (p TrigramProbe) Maybe(ctx context.Context, value Value) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if !p.prepared || value.typ != p.query.typ || len(p.keys) != 0 && p.required == 0 {
		return false, fmt.Errorf("foreign or unprepared trigram probe")
	}
	if p.query.null || value.null {
		return false, nil
	}
	if p.all || p.required == 0 {
		return p.all, nil
	}
	keys, err := trgm.Distinct(ctx, value.text)
	if err != nil {
		return false, err
	}
	hits := 0
	for i, j := 0, 0; i < len(p.keys) && j < len(keys) && hits+len(p.keys)-i >= p.required; {
		if (i+j)&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return false, err
			}
		}
		switch {
		case p.keys[i] < keys[j]:
			i++
		case p.keys[i] > keys[j]:
			j++
		default:
			i++
			j++
			hits++
			if hits == p.required {
				return true, ctx.Err()
			}
		}
	}
	return false, ctx.Err()
}

// LIKE's operand has already passed through the usual escape normalization.
// The grams are necessary contiguous literals, without any assumed word edges.
func likeTrigramKeys(ctx context.Context, pattern string) ([]uint32, error) {
	var keys []uint32
	var run trgm.LiteralRun
	for i, steps := 0, 0; i < len(pattern); i, steps = i+1, steps+1 {
		if steps&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		switch pattern[i] {
		case '%', '_':
			run = trgm.LiteralRun{}
			continue
		case '\\':
			i++
			if i == len(pattern) {
				// The scalar matcher owns whether the malformed escape is reached.
				return nil, ctx.Err()
			}
		}
		keys = run.Append(keys, rune(pattern[i]))
	}
	return trgm.SortDistinct(keys), ctx.Err()
}

// The existing regex compiler owns the language and its diagnostics. Only
// a straight-line literal/anchor program proves any necessary keys here.
func regexTrigramKeys(ctx context.Context, pattern string, fold bool, collation CollationRef) ([]uint32, error) {
	p, err := CompilePGRegex(ctx, pattern, PGRegexOptions{CaseInsensitive: fold}, collation.CaseMode())
	if err != nil {
		if failed := ctx.Err(); failed != nil {
			return nil, failed
		}
		var diagnostic *sqlstate.Error
		if errors.As(err, &diagnostic) && diagnostic.Code == "2201B" {
			return nil, nil // Preserve lazy scalar error demand.
		}
		return nil, err
	}
	if !p.freshBooleanScratchFits() {
		return nil, ctx.Err()
	}
	var keys []uint32
	var run trgm.LiteralRun
	for pc, steps := p.start, 0; pc >= 0 && pc < len(p.code); steps++ {
		if steps&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		inst := p.code[pc]
		switch inst.op {
		case pgRegexLiteral:
			keys = run.Append(keys, inst.value)
		case pgRegexBegin, pgRegexEnd, pgRegexAbsoluteBegin, pgRegexAbsoluteEnd:
			run = trgm.LiteralRun{}
		case pgRegexAccept:
			return trgm.SortDistinct(keys), ctx.Err()
		default:
			return nil, ctx.Err()
		}
		if inst.x >= pc {
			break
		}
		pc = inst.x
	}
	return nil, ctx.Err()
}
