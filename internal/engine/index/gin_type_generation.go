package index

import (
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/storage"
)

// This is an owning snapshot transport, not a second binding path. CaptureSnapshot
// has checked both tiers against the predecessor and fenced the physical roots.
// The new wrapper changes binding authority; both dictionaries still own the
// same immutable K/N/V lexemes, postings and row positions.
func (snapshot *Snapshot) transportHstoreGinGeneration(
	view catalog.Read, source SnapshotSource, parent, target *catalog.Relation,
) (*storage.GinRoot, error) {
	old := source.Root.Gin
	changed := false
	for _, column := range old.Columns {
		input, _ := column.Binding.Class.HstoreGinTypes()
		if input != nil && snapshot.imports[input] != nil {
			changed = true
			break
		}
	}
	if !changed {
		return nil, nil
	}
	current, err := BindGinIndex(view, parent, target.SQLIndex)
	if err != nil {
		return nil, err
	}
	for i, next := range current {
		prior := old.Columns[i].Binding
		if prior.Same(next) {
			continue
		}
		oldInput, oldArray := prior.Class.HstoreGinTypes()
		newInput, newArray := next.Class.HstoreGinTypes()
		if !prior.IsHstore() || !next.IsHstore() || oldArray != newArray ||
			newInput == nil || snapshot.imports[oldInput] != newInput ||
			prior.Usage.Type.ID() != next.Usage.Type.ID() ||
			prior.Usage.Type.BaseType() != oldInput || next.Usage.Type.BaseType() != newInput {
			return nil, ids.ErrCatalogReplaced
		}
		class, err := ginPresentationClass(snapshot.sourceCatalog, view, source.Index.SQLIndex.Keys[i].Class)
		if err != nil {
			return nil, err
		}
		comparison := next
		comparison.Class, comparison.Usage.Type = prior.Class, prior.Usage.Type
		if class != next.Class || !comparison.Same(prior) {
			return nil, ids.ErrCatalogReplaced
		}
	}
	next := *old
	next.Columns, next.Pending = slices.Clone(old.Columns), slices.Clone(old.Pending)
	for i, binding := range current {
		next.Columns[i].Binding = binding
		if len(next.Pending) != 0 {
			next.Pending[i].Binding = binding
		}
	}
	return &next, nil
}
