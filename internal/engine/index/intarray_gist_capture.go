package index

import (
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/storage"
)

// The executor still checks this root against the selected visible occurrences
// before using any candidate.
func captureIntarrayGiSTIndexLocked(factory CapturedMethodFactory, view catalog.Read, parent, idx *catalog.Relation, root *storage.IndexRoot, source *exec.Source) error {
	d := idx.SQLIndex
	if !d.Ready || !d.Valid || !d.Live || d.Predicate != nil || len(d.Keys) != 1 ||
		d.Keys[0].Derived != nil || d.Keys[0].Class.InputOID() != 1007 ||
		source.Heap.NeedsBirthFilter || len(source.Heap.Repaired) != 0 ||
		root == nil || root.Hash != nil || root.Brin != nil || root.Gin != nil || root.Bloom != nil || root.Membership != nil {
		return nil
	}
	owner := view.CatalogOwner()
	input, ok := view.LookupType(1007)
	if owner == nil || owner.Sepgsql != nil || !ok {
		return nil
	}
	key := d.Keys[0]
	slot := slices.Index(parent.Attributes, key.Attribute)
	if slot < 0 || slot >= len(parent.Columns) || parent.Columns[slot].Usage.Type != input ||
		!ConstructionMatches(root, idx) ||
		extension.IntarrayGiSTSupportKind(view, key.Class, 1) == 0 ||
		extension.IntarrayGiSTSupportKind(view, key.Class, 3) == 0 {
		return nil
	}
	overlap, _ := extension.IntarrayGiSTStrategy(view, key.Class, 3)
	_, equality := extension.IntarrayGiSTStrategy(view, key.Class, 6)
	contains, _ := extension.IntarrayGiSTStrategy(view, key.Class, 7)
	query, _ := extension.IntarrayGiSTStrategy(view, key.Class, 20)
	if overlap == nil && !equality && contains == nil && query == nil {
		return nil
	}
	if factory != nil {
		method, ok := view.AccessMethod(d.MethodIdentity())
		if !ok {
			return ids.ErrCatalogReplaced
		}
		physical, err := factory.InitializeCapturedIndexMethodLocked(view, method)
		if err != nil {
			return err
		}
		if physical != catalog.GistMethod {
			return ids.ErrCatalogReplaced
		}
	}
	source.IntarrayGiSTIndexes = append(source.IntarrayGiSTIndexes, exec.CapturedIntarrayGiSTIndex{
		Address: idx.Address(), Root: root, HeapSlot: slot,
		Overlap: overlap, Equality: equality, Contains: contains, Query: query,
	})
	return nil
}
