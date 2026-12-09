package index

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sync/atomic"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

var catalogRootSerial atomic.Uint64

// CatalogRoot is one immutable, sorted logical root of a declared system
// catalog key. Entries reference row ordinals in the owning CatalogCell.
type CatalogRoot struct {
	Index      *catalog.Relation
	Generation uint64
	Serial     uint64
	Entries    []storage.IndexEntry
	ordering   Ordering
}

// BuildCatalogRoot constructs one immutable logical catalog index root from
// captured canonical rows. It never mutates rows and enforces declared
// uniqueness using the bound index ordering.
func BuildCatalogRoot(
	ctx context.Context,
	view catalog.Read,
	source, index *catalog.Relation,
	rows [][]sqltype.Value,
	generation uint64,
) (*CatalogRoot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if source == nil || index == nil || index.SQLIndex == nil || !catalog.IsCatalogIndex(index) || index.SQLIndex.Parent != source.Address() {
		return nil, fmt.Errorf("stuntgres: invalid catalog index root target")
	}
	ordering, err := BindIndexOrdering(view, source, index.SQLIndex)
	if err != nil {
		return nil, err
	}
	keyCount := len(ordering.Slots)
	if keyCount == 0 {
		return nil, fmt.Errorf("stuntgres: catalog index has no key columns")
	}
	for _, slot := range ordering.Slots {
		if slot < 0 {
			return nil, fmt.Errorf("stuntgres: catalog index key slot is unbound")
		}
	}
	entries := make([]storage.IndexEntry, len(rows))
	var flat []sqltype.Value
	if len(rows) > 0 {
		flat = make([]sqltype.Value, len(rows)*keyCount)
	}
	for i, row := range rows {
		if i&255 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		keys := flat[i*keyCount : (i+1)*keyCount]
		for k, slot := range ordering.Slots {
			if slot >= len(row) {
				return nil, fmt.Errorf("stuntgres: catalog row missing key column %d", slot)
			}
			keys[k] = row[slot]
		}
		entries[i] = storage.IndexEntry{Keys: keys, Position: i}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var sortErr error
	slices.SortStableFunc(entries, func(a, b storage.IndexEntry) int {
		if sortErr != nil {
			return 0
		}
		c, err := ordering.CompareKeys(ctx, a, b)
		if err != nil {
			sortErr = err
			return 0
		}
		if c != 0 {
			return c
		}
		return cmp.Compare(a.Position, b.Position)
	})
	if sortErr != nil {
		return nil, sortErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if index.SQLIndex.Unique {
		for i := 1; i < len(entries); i++ {
			if i&255 == 0 {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
			}
			if !index.SQLIndex.NullsNotDistinct && UniqueHasNull(entries[i].Keys) {
				continue
			}
			c, err := ordering.CompareKeys(ctx, entries[i-1], entries[i])
			if err != nil {
				return nil, err
			}
			if c == 0 {
				return nil, UniqueDiagnostic(ctx, source, index, entries[i-1].Keys, "pg_catalog", sqltype.OutputEnvironment{}, true, true, view)
			}
		}
	}
	return &CatalogRoot{
		Index:      index,
		Generation: generation,
		Serial:     catalogRootSerial.Add(1),
		Entries:    entries,
		ordering:   ordering,
	}, nil
}

// Lookup returns the ascending row ordinals in the owning cell whose leading
// key columns equal prefix. A prefix containing NULL matches no rows.
func (r *CatalogRoot) Lookup(ctx context.Context, prefix []sqltype.Value) ([]int, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r == nil {
		return nil, fmt.Errorf("stuntgres: nil catalog index root")
	}
	if len(prefix) == 0 || len(prefix) > len(r.ordering.Keys) {
		return nil, fmt.Errorf("stuntgres: invalid catalog index lookup prefix")
	}
	if UniqueHasNull(prefix) || len(r.Entries) == 0 {
		return []int{}, nil
	}
	lo, hi := 0, len(r.Entries)
	for lo < hi {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		mid := int(uint(lo+hi) >> 1)
		c, err := r.comparePrefix(ctx, r.Entries[mid], prefix)
		if err != nil {
			return nil, err
		}
		if c < 0 {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	var positions []int
	for i := lo; i < len(r.Entries); i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c, err := r.comparePrefix(ctx, r.Entries[i], prefix)
		if err != nil {
			return nil, err
		}
		if c != 0 {
			break
		}
		positions = append(positions, r.Entries[i].Position)
	}
	if len(positions) > 1 {
		slices.Sort(positions)
	}
	if positions == nil {
		positions = []int{}
	}
	return positions, nil
}

func (r *CatalogRoot) comparePrefix(ctx context.Context, entry storage.IndexEntry, prefix []sqltype.Value) (int, error) {
	for i, pv := range prefix {
		key := r.ordering.Keys[i]
		ev := entry.Keys[i]
		if ev.IsNull() {
			if key.NullsFirst {
				return -1, nil
			}
			return 1, nil
		}
		c, err := r.ordering.Comparisons[i].Compare(ctx, ev, pv, r.ordering.input)
		if err != nil {
			return 0, err
		}
		if key.Desc {
			c = -c
		}
		if c != 0 {
			return c, nil
		}
	}
	return 0, nil
}
