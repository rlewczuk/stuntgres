package index

import (
	"slices"
	"stuntgres/internal/engine/catalog"
)

// BrinBuildWidth returns detached build intent, never changing catalog options.
func BrinBuildWidth(descriptor *catalog.Relation, width int) *catalog.Relation {
	copy := *descriptor
	copy.StorageOptions.Base = slices.Clone(descriptor.StorageOptions.Base)
	for i := range copy.StorageOptions.Base {
		if copy.StorageOptions.Base[i].Name == "pages_per_range" {
			copy.StorageOptions.Base[i].Integer = int64(width)
			return &copy
		}
	}
	copy.StorageOptions.Base = append(copy.StorageOptions.Base, catalog.RelationOption{Name: "pages_per_range", Kind: catalog.RelationOptionInteger, Integer: int64(width)})
	return &copy
}
