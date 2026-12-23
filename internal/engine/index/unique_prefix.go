package index

import (
	"context"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/sqltype"
)

// prefixKeys indexes the unique keys of one write batch's rows. Accepted rows
// have no version identity yet and live only as long as their batch, so the
// batch owns their keys; a probe synchronises them with the rows it is given.
type prefixKeys struct{ indexes []*prefixIndex }

// prefixIndex is the keys of one unique index. Keys depend only on the row
// and these two descriptors.
type prefixIndex struct {
	index, parent *catalog.Relation
	slots         UniqueKeySlots
	// rows is the first datum of each indexed row: copies of a batch that
	// diverge share the keys, and the last row tells them apart.
	rows []*sqltype.Value
}

func (p *prefixIndex) truncate(n int) {
	if n < len(p.rows) {
		p.slots.Truncate(n)
		p.rows = p.rows[:n]
	}
}

// truncate forgets the keys of the rows from n on.
func (k *prefixKeys) truncate(n int) {
	for _, p := range k.indexes {
		p.truncate(n)
	}
}

// sync is the keys of index over exactly values, computing with key those of
// the rows not indexed yet. After an error the rows before it stay indexed.
func (k *prefixKeys) sync(
	index, parent *catalog.Relation,
	values [][]sqltype.Value,
	key func(int) (UniqueSlotKey, error),
) (*UniqueKeySlots, error) {
	at := slices.IndexFunc(k.indexes, func(p *prefixIndex) bool { return p.index == index && p.parent == parent })
	if at < 0 {
		at, k.indexes = len(k.indexes), append(k.indexes, &prefixIndex{index: index, parent: parent})
	}
	p := k.indexes[at]
	first := func(row []sqltype.Value) *sqltype.Value {
		if len(row) == 0 {
			return nil
		}
		return &row[0]
	}
	p.truncate(len(values))
	if n := len(p.rows); n != 0 && p.rows[n-1] != first(values[n-1]) {
		p.truncate(0)
	}
	for i := len(p.rows); i < len(values); i++ {
		next, err := key(i)
		if err != nil {
			return nil, err
		}
		p.slots.Add(next)
		p.rows = append(p.rows, first(values[i]))
	}
	return &p.slots, nil
}

// uniqueKeys is b's shared keys, or keys for one call when b has none.
func (b WriteBatch) uniqueKeys() *prefixKeys {
	if b.keys != nil {
		return b.keys
	}
	return new(prefixKeys)
}

// DiscardUniqueKeys drops the keys of b's rows. Required after its rows move
// within Values.
func (b *WriteBatch) DiscardUniqueKeys() { b.keys = nil }

// NewUniqueSlotKey is the slot of a member row with key on bound's index.
func NewUniqueSlotKey(ctx context.Context, bound *UniqueBoundKey, key []sqltype.Value) (UniqueSlotKey, error) {
	if !bound.Index.SQLIndex.NullsNotDistinct && UniqueHasNull(key) {
		return UniqueSlotKey{}, nil
	}
	hash, err := UniqueKeyHash(ctx, bound.Ordering, bound.Grouping, key)
	return UniqueSlotKey{Kind: KeyedSlot, Hash: hash}, err
}

// ConflictsUnique reports whether one of b's rows has key on bound's index.
func (b WriteBatch) ConflictsUnique(bound *UniqueBoundKey, evaluation *exec.Context, key []sqltype.Value) (bool, error) {
	if len(b.Values) == 0 {
		return false, nil
	}
	slots, err := b.uniqueKeys().sync(bound.Index, bound.Parent, b.Values, func(i int) (UniqueSlotKey, error) {
		row := b.Candidate(i)
		member, existing, err := row.producedUniqueKey(bound, evaluation)
		if err != nil || !member {
			return UniqueSlotKey{}, err
		}
		return NewUniqueSlotKey(evaluation.Context, bound, existing)
	})
	if err != nil {
		return false, err
	}
	hash, err := UniqueKeyHash(evaluation.Context, bound.Ordering, bound.Grouping, key)
	if err != nil {
		return false, err
	}
	for slot := range slots.Candidates(hash) {
		row := b.Candidate(slot)
		if equal, err := row.MatchesUnique(bound, evaluation, key); err != nil || equal {
			return equal, err
		}
	}
	return false, nil
}
