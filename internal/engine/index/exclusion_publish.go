package index

import (
	"context"
	"fmt"
	"slices"
	"stuntgres/internal/engine/access"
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

func ValidateExclusionPair(
	ctx context.Context,
	parent, index *catalog.Relation,
	previous, current storage.IndexEntry,
	schema string,
	output sqltype.OutputEnvironment,
	view *access.View,
	env access.Environment,
	building bool,
	input sqltype.InputEnvironment,
) error {
	if previous.Row == current.Row || !index.SQLIndex.NullsNotDistinct && (UniqueHasNull(previous.Keys) || UniqueHasNull(current.Keys)) {
		return nil
	}
	match, err := exclusionKeysMatch(ctx, index.SQLIndex, previous.Keys, current.Keys, input)
	if err != nil || !match {
		return err
	}
	allowed := env == nil // Trusted publication has no SQL principal.
	var catalog catalog.Read
	if view != nil {
		catalog = view.Catalog
		if env != nil {
			ref := catalog.CatalogOwner().Domain.Ref(catalog.Epoch(), parent.Address())
			allowed, err = UniqueKeyDetailAllowed(*view, env, ref, index.SQLIndex.Keys)
			if err != nil {
				return err
			}
		}
	}
	key, existing := current.Keys, previous.Keys
	if building {
		key, existing = previous.Keys, current.Keys
	}
	return ExclusionDiagnostic(ctx, parent, index, key, existing, schema, output, allowed, building, catalog)
}
func ValidateExclusionRoot(
	ctx context.Context,
	parent, index *catalog.Relation,
	root *storage.IndexRoot,
	schema string,
	output sqltype.OutputEnvironment,
	view *access.View,
	env access.Environment,
	building bool,
	input sqltype.InputEnvironment,
) error {
	if root == nil {
		return ctx.Err()
	}
	if root.Hash == nil {
		return validateExclusionEntries(ctx, parent, index, root.Entries, schema, output, view, env, building, input)
	}
	var leftKey, rightKey [1]sqltype.Value
	for _, bucket := range root.Hash.Buckets {
		for i, entry := range bucket {
			leftKey[0] = entry.Key
			left := storage.IndexEntry{Row: entry.Row, Version: entry.Version, Keys: leftKey[:]}
			for _, prior := range bucket[:i] {
				rightKey[0] = prior.Key
				right := storage.IndexEntry{Row: prior.Row, Version: prior.Version, Keys: rightKey[:]}
				if err := ValidateExclusionPair(ctx, parent, index, right, left, schema, output, view, env, building, input); err != nil {
					return err
				}
			}
		}
	}
	return ctx.Err()
}

func validateExclusionEntries(
	ctx context.Context,
	parent, index *catalog.Relation,
	entries []storage.IndexEntry,
	schema string,
	output sqltype.OutputEnvironment,
	view *access.View,
	env access.Environment,
	building bool,
	input sqltype.InputEnvironment,
) error {
	for i, current := range entries {
		if index.SQLIndex.IsWithoutOverlaps() {
			if err := ValidateWithoutOverlapsEntry(parent, index, current.Keys); err != nil {
				return err
			}
		}
		start := 0
		if index.SQLIndex.Method == catalog.BtreeMethod {
			start = max(0, i-1)
		}
		for _, previous := range entries[start:i] {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := ValidateExclusionPair(ctx, parent, index, previous, current, schema, output, view, env, building, input); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}
