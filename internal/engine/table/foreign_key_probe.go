package table

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/sqltype"
)

func (r ForeignKeyRows) CommittedLive(v storage.RowVersion) bool {
	return r.committedLive(r.Headers.Apply(v))
}

func (r ForeignKeyRows) committedLive(v storage.RowVersion) bool {
	return r.shadow[foreignKeyHeader{v.Version, v.RepairStamp}] == 0 &&
		visibility.LiveVersion(v, r.Frontier, r.Ends, r.PriorDeletes) &&
		visibility.LiveVersion(v, r.Frontier, r.Ends, r.CurrentDeletes)
}
func PrepareForeignKeyChild(ctx context.Context, comparisons []ForeignKeyComparison, child, key []sqltype.Value, input sqltype.InputEnvironment) error {
	for i, comparison := range comparisons {
		var err error
		key[i], err = comparison.Comparison.PrepareChild(ctx, child[comparison.Child], input)
		if err != nil {
			return err
		}
	}
	return nil
}

// probeForeignKeyIndex borrows the selected logical index's immutable ordered
// entries. Compare owns the selected family and child input semantics; it need
// not construct a narrowed parent-width key. Stop is a successful visit result.
func ProbeForeignKeyIndex(root *storage.IndexRoot, compare func(storage.IndexEntry) (int, error), visit func(storage.IndexEntry) (bool, error)) error {
	if root == nil {
		return fmt.Errorf("stuntgres: ready foreign-key index root is missing")
	}
	lo, hi := 0, len(root.Entries)
	for lo < hi {
		mid := lo + (hi-lo)/2
		order, err := compare(root.Entries[mid])
		if err != nil {
			return err
		}
		if order < 0 {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	for at := lo; at < len(root.Entries); at++ {
		entry := root.Entries[at]
		order, err := compare(entry)
		if err != nil || order != 0 {
			return err
		}
		if stop, err := visit(entry); err != nil || stop {
			return err
		}
	}
	return nil
}

func ForeignKeyIndexOrder(
	ctx context.Context,
	index *catalog.Relation,
	comparisons []ForeignKeyComparison,
	entry storage.IndexEntry,
	child []sqltype.Value,
	input sqltype.InputEnvironment,
) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	for i, comparison := range comparisons {
		key := index.SQLIndex.Keys[i]
		parent := entry.Keys[i]
		if parent.IsNull() {
			if key.NullsFirst {
				return -1, nil
			}
			return 1, nil
		}
		order, err := comparison.Comparison.ComparePrepared(ctx, parent, child[i], input)
		if err != nil {
			return 0, err
		}
		if key.Desc {
			order = -order
		}
		if order != 0 {
			return order, nil
		}
	}
	return 0, nil
}

func FindForeignKeyParent(
	ctx context.Context,
	idx *catalog.Relation,
	comparisons []ForeignKeyComparison,
	rows ForeignKeyRows,
	child []sqltype.Value,
	input sqltype.InputEnvironment,
) (storage.RowVersion, storage.IndexEntry, error) {
	// Only actual private writes bypass the supporting committed root.
	// Additional repaired heaps must not recreate missing index membership.
	var matching storage.RowVersion
	if err := rows.EachPrivate(func(parent storage.RowVersion) (bool, error) {
		match := true
		var err error
		for i, comparison := range comparisons {
			if parent.Values[comparison.Parent].IsNull() {
				match = false
				break
			}
			var order int
			order, err = comparison.Comparison.ComparePrepared(ctx, parent.Values[comparison.Parent], child[i], input)
			if err != nil || order != 0 {
				match = false
				break
			}
		}
		if match {
			matching = parent
		}
		return match, err
	}); err != nil || matching.Row != 0 {
		return matching, storage.IndexEntry{}, err
	}
	var locator storage.IndexEntry
	err := ProbeForeignKeyIndex(rows.Root, func(entry storage.IndexEntry) (int, error) {
		return ForeignKeyIndexOrder(ctx, idx, comparisons, entry, child, input)
	}, func(entry storage.IndexEntry) (bool, error) {
		parent, err := index.ConflictEntryVersion(rows.Committed, entry)
		if err != nil {
			return false, err
		}
		parent = rows.Headers.Apply(parent)
		if !rows.committedLive(parent) {
			return false, nil
		}
		matching, locator = parent, entry
		return true, nil
	})
	return matching, locator, err
}

// TemporalForeignKeyParent pairs one live matching/overlapping parent row with
// its committed index locator (zero Locator for private own/staged rows).
type TemporalForeignKeyParent struct {
	Row     storage.RowVersion
	Locator storage.IndexEntry
}

func TemporalForeignKeyPeriodComparison(comparisons []ForeignKeyComparison) (int, ForeignKeyComparison, bool) {
	for i, c := range comparisons {
		if c.Period {
			return i, c, true
		}
	}
	return -1, ForeignKeyComparison{}, false
}

// CollectTemporalForeignKeyParents returns all live parent rows (private and
// committed via the supporting GiST index root) whose non-period keys match
// child and whose period overlaps child's period.
func CollectTemporalForeignKeyParents(
	ctx context.Context,
	idx *catalog.Relation,
	comparisons []ForeignKeyComparison,
	rows ForeignKeyRows,
	child []sqltype.Value,
	input sqltype.InputEnvironment,
) ([]TemporalForeignKeyParent, error) {
	var matches []TemporalForeignKeyParent
	if err := rows.EachPrivate(func(parent storage.RowVersion) (bool, error) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		for i, comparison := range comparisons {
			v := parent.Values[comparison.Parent]
			if v.IsNull() {
				return false, nil
			}
			order, err := comparison.Comparison.ComparePrepared(ctx, v, child[i], input)
			if err != nil {
				return false, err
			}
			if order != 0 {
				return false, nil
			}
		}
		matches = append(matches, TemporalForeignKeyParent{Row: parent})
		return false, nil
	}); err != nil {
		return nil, err
	}
	if rows.Root == nil {
		return nil, fmt.Errorf("stuntgres: ready foreign-key index root is missing")
	}
	for _, entry := range rows.Root.Entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		matched := true
		for i, comparison := range comparisons {
			if entry.Keys[i].IsNull() {
				matched = false
				break
			}
			order, err := comparison.Comparison.ComparePrepared(ctx, entry.Keys[i], child[i], input)
			if err != nil {
				return nil, err
			}
			if order != 0 {
				matched = false
				break
			}
		}
		if !matched {
			continue
		}
		parent, err := index.ConflictEntryVersion(rows.Committed, entry)
		if err != nil {
			return nil, err
		}
		parent = rows.Headers.Apply(parent)
		if !rows.committedLive(parent) {
			continue
		}
		matches = append(matches, TemporalForeignKeyParent{Row: parent, Locator: entry})
	}
	return matches, nil
}

// TemporalForeignKeyCovered reports whether targetPeriod is covered by the
// combined range_agg union of parents' period columns.
func TemporalForeignKeyCovered(
	ctx context.Context,
	comparisons []ForeignKeyComparison,
	targetPeriod sqltype.Value,
	parents []TemporalForeignKeyParent,
	input sqltype.InputEnvironment,
) (bool, error) {
	if len(parents) == 0 {
		return false, nil
	}
	_, periodCmp, ok := TemporalForeignKeyPeriodComparison(comparisons)
	if !ok {
		return false, fmt.Errorf("stuntgres: missing temporal foreign-key period comparison")
	}
	periods := make([]sqltype.Value, 0, len(parents))
	for _, p := range parents {
		periods = append(periods, p.Row.Values[periodCmp.Parent])
	}
	return periodCmp.Comparison.PeriodPlan().CoveredBy(ctx, targetPeriod, periods, input)
}
