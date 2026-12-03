package core

import (
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
)

// Caller holds engine.mu, the same installation/capture mutex. Every fence is
// required: a storage pointer alone can retain newer vectors and end roots.
// Historical, private and rewritten views always use the ordinary scan.
func (e *Engine) capturePartialMaskLocked(scope *StatementScope, leaf exec.Leaf, view *visibility.View, mark plan.RowMark) *storage.IndexRoot {
	candidate := leaf.PartialCandidate
	if candidate == nil || view == nil || scope.PendingCatalog() != nil || scope.Owner.Isolation.Stable() || scope.QueryLockContext != nil || mark.Mode != 0 {
		return nil
	}
	data := view.Data()
	if data == nil ||
		data.Catalog.State() != e.Catalog.State ||
		data.Catalog.CatalogOwner() != &e.Catalog.Owner ||
		leaf.Ref.Domain() != e.Catalog.Domain ||
		leaf.Ref.Epoch != e.Catalog.State.Epoch() {
		return nil
	}
	parent := leaf.Ref.Address
	if len(data.Own[parent]) != 0 || data.Deleted[parent] != nil || len(data.RewrittenFrontiers) != 0 || data.FrontierAt(parent) != e.Visibility.CommitSeq() {
		return nil
	}
	store := e.Storage.Relations[parent]
	if store == nil ||
		data.GenerationAt(parent) != store ||
		leaf.Storage != store ||
		len(data.Committed[parent]) != len(store.Versions) ||
		data.Ends[parent] != store.Ends {
		return nil
	}
	prefix := data.Committed[parent]
	if len(prefix) != 0 && &prefix[0] != &store.Versions[0] {
		return nil
	}
	current, ok := e.Catalog.State.Relation(parent)
	if !ok || !index.SameRelationRowShape(current, leaf.Relation) {
		return nil
	}
	// A ready-invalid root can omit commits admitted before Ready.
	if d := candidate.SQLIndex; e.Catalog.State.Get(candidate.Address()) != candidate ||
		d.Parent != parent || !d.Ready || !d.Valid || !d.Live {
		return nil
	}
	root := e.Storage.IndexRoots[candidate.Address()]
	if root == nil || root.Membership == nil {
		return nil
	}
	return root
}
