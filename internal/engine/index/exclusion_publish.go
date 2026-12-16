package index

import (
	"context"
	"fmt"
	"slices"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// ValidateWithoutOverlapsEntry rejects empty range or multirange values in the
// final WITHOUT OVERLAPS key column before NULL-skip or deferred checking.
func ValidateWithoutOverlapsEntry(parent, index *catalog.Relation, keys []sqltype.Value) error {
	if !index.SQLIndex.IsWithoutOverlaps() || len(keys) == 0 {
		return nil
	}
	empty, err := sqltype.IsEmptyRangeOrMultirange(keys[len(keys)-1])
	if err != nil {
		return err
	}
	if !empty {
		return nil
	}
	lastKey := index.SQLIndex.Keys[len(index.SQLIndex.Keys)-1]
	colName := ""
	if slot := slices.Index(parent.Attributes, lastKey.Attribute); slot >= 0 {
		colName = parent.Columns[slot].Name
	}
	return sqlstate.New("23514", fmt.Sprintf(`empty WITHOUT OVERLAPS value found in column "%s" in relation "%s"`, colName, parent.Name()))
}

func (c KeyCheck) exclusionPair(
	ctx context.Context,
	previous, current storage.IndexEntry,
) error {
	if previous.Row == current.Row || !c.Index.SQLIndex.NullsNotDistinct && (UniqueHasNull(previous.Keys) || UniqueHasNull(current.Keys)) {
		return nil
	}
	match, err := exclusionKeysMatch(ctx, c.Index.SQLIndex, previous.Keys, current.Keys, c.Input)
	if err != nil || !match {
		return err
	}
	allowed, read, err := c.detailAllowed()
	if err != nil {
		return err
	}
	key, existing := current.Keys, previous.Keys
	if c.Building {
		key, existing = previous.Keys, current.Keys
	}
	return ExclusionDiagnostic(ctx, c.Parent, c.Index, key, existing, c.Schema, c.Output, allowed, c.Building, read)
}

func (c KeyCheck) exclusionRoot(ctx context.Context, root *storage.IndexRoot) error {
	if root == nil {
		return ctx.Err()
	}
	if root.Hash == nil {
		return c.exclusionEntries(ctx, root.Entries)
	}
	var leftKey, rightKey [1]sqltype.Value
	for _, bucket := range root.Hash.Buckets {
		for i, entry := range bucket {
			leftKey[0] = entry.Key
			left := storage.IndexEntry{Row: entry.Row, Version: entry.Version, Keys: leftKey[:]}
			for _, prior := range bucket[:i] {
				rightKey[0] = prior.Key
				right := storage.IndexEntry{Row: prior.Row, Version: prior.Version, Keys: rightKey[:]}
				if err := c.exclusionPair(ctx, right, left); err != nil {
					return err
				}
			}
		}
	}
	return ctx.Err()
}

func (c KeyCheck) exclusionEntries(ctx context.Context, entries []storage.IndexEntry) error {
	for i, current := range entries {
		if c.Index.SQLIndex.IsWithoutOverlaps() {
			if err := ValidateWithoutOverlapsEntry(c.Parent, c.Index, current.Keys); err != nil {
				return err
			}
		}
		start := 0
		if c.Index.SQLIndex.Method == catalog.BtreeMethod {
			start = max(0, i-1)
		}
		for _, previous := range entries[start:i] {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := c.exclusionPair(ctx, previous, current); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}
