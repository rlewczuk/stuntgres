package core

import (
	"context"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/sqltype"
)

// Imported row headers are private, but their predecessor values remain
// borrowed. The destination owns only changed row and nested value backing.
func reownReplayTreeRows(ctx context.Context, view catalog.Read, relations map[ids.ObjectAddress]*storage.Relation, mapping map[ids.ObjectAddress]ids.ObjectAddress, remap *catalog.RoutineRemap) error {
	var reown func(*sqltype.NodeTreePayload, sqltype.StructuralTree) (*sqltype.NodeTreePayload, sqltype.StructuralTree, error)
	for address, store := range relations {
		if err := ctx.Err(); err != nil {
			return err
		}
		d, ok := view.Relation(address)
		if !ok {
			return ids.ErrCatalogReplaced
		}
		var selected []int
		for i, column := range d.Columns {
			if typedef.DomainReplayTreeType(column.Usage.Type) {
				selected = append(selected, i)
			}
		}
		if len(selected) == 0 {
			continue
		}
		if reown == nil {
			reown = stored.ReplayTreeReowner(ctx, view, mapping, remap)
		}
		var versions []storage.RowVersion
		for i, row := range store.Versions {
			var values []sqltype.Value
			for _, j := range selected {
				if j >= len(row.Values) {
					continue // A retained predecessor can predate the column.
				}
				before := row.Values[j]
				value, err := typedef.ReownDomainReplayTree(ctx, before, reown)
				if err != nil {
					return err
				}
				if value != before {
					if values == nil {
						values = slices.Clone(row.Values)
					}
					values[j] = value
				}
			}
			if values != nil {
				if versions == nil {
					versions = slices.Clone(store.Versions)
				}
				versions[i].Values = values
				versions[i].IndexOutputs = nil
			}
		}
		if versions != nil {
			copy := *store
			copy.Versions = versions
			relations[address] = &copy
		}
	}
	return ctx.Err()
}
