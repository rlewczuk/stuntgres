package sqltype

import (
	"context"
	"fmt"
)

// IsTrigramGin recognizes the installed extract-value capability, not a
// spelling, input type, or arbitrary class with an integer storage type.
func (c IndexClass) IsTrigramGin() bool {
	support := c.Support(2)
	return c.gin && support.Provider == TrigramIndexSupport && support.Authority != nil && c.trigramStorage != nil
}

// WithTrigramGinStorage retains the exact builtin key generation selected by
// the authenticated catalog binder. A detached older capture is not refreshed.
func (c IndexClass) WithTrigramGinStorage(captured IndexClass, storage *Descriptor) (IndexClass, error) {
	support := c.Support(2)
	if !c.gin || support.Provider != TrigramIndexSupport || support.Authority == nil || storage == nil || storage.ID() != Int4 ||
		captured.trigramStorage != nil && captured.trigramStorage != storage {
		return c, fmt.Errorf("invalid or stale trigram GIN storage generation")
	}
	c.trigramStorage = storage
	return c, nil
}

func trigramGinToken(storage *Descriptor, authority *IndexAuthority, key uint32) GinToken {
	return GinToken{Element: Value{typ: storage, integer: int64(key)}, trigram: authority}
}

func (p GinBinding) ValidTrigramToken(token GinToken) bool {
	if !p.Class.IsTrigramGin() || token.Lexeme != "" {
		return false
	}
	switch token.Kind {
	case GinOrdinary:
		return token.trigram == p.Class.Support(2).Authority && token.Element.typ == p.element &&
			!token.Element.null && token.Element.integer >= 0 && token.Element.integer <= 0xffffff
	case GinEmptyItem, GinNullItem:
		return token.trigram == nil && token.Element == (Value{})
	default:
		return false
	}
}

// PrepareTrigramQuery consumes the admitted RHS inside the real extractQuery
// role. A NULL query still must belong to the selected strategy and generation.
func (p GinBinding) PrepareTrigramQuery(ctx context.Context, probe TrigramProbe, input InputEnvironment) (TrigramProbe, error) {
	ordinal := trigramSearchOrdinal(probe.strategy)
	if !p.Class.IsTrigramGin() || p.element != p.Class.trigramStorage || probe.prepared || probe.query.typ != p.Usage.Type ||
		ordinal == 0 || p.Class.Search(ordinal).Member == 0 {
		return TrigramProbe{}, fmt.Errorf("foreign trigram GIN probe authority")
	}
	if err := ctx.Err(); err != nil {
		return TrigramProbe{}, err
	}
	if probe.query.null {
		return probe.extract(ctx)
	}
	body, err := enterIndexSupport(input, p.Class.Support(3), 3)
	if err != nil {
		return TrigramProbe{}, err
	}
	defer body.Leave()
	return probe.extract(ctx)
}

func (p TrigramProbe) AllNonNull() bool { return p.all }
func (p TrigramProbe) KeyCount() int    { return len(p.keys) }

func (p GinBinding) TrigramQueryToken(probe TrigramProbe, ordinal int) GinToken {
	return trigramGinToken(p.element, p.Class.Support(2).Authority, probe.keys[ordinal])
}

// TrigramPostingThreshold selects the native tri-consistent rule once for the
// posting merge. Counts below it are false; at or above it they are only maybe.
// The ordinary scalar expression must recheck every survivor.
func (p GinBinding) TrigramPostingThreshold(ctx context.Context, probe TrigramProbe, input InputEnvironment) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	body, err := enterIndexSupport(input, p.Class.Support(6), 6)
	if err != nil {
		return 0, err
	}
	defer body.Leave()
	return probe.minimumMatches(), ctx.Err()
}
