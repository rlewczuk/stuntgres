package index

import (
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
)

// OverlayCapture is one ready index a transaction overlay must rebuild or
// presentation-transport, with a detached capture of its physical baseline.
type OverlayCapture struct {
	Index, Parent                    *catalog.Relation
	Store                            storage.Relation
	PresentationSource, SourceParent *catalog.Relation
	PresentationRoot                 *storage.IndexRoot
	GinPredecessor                   storage.Relation
	GinSource, GinCommittedSource    *storage.IndexRoot
}

// SelectOverlayCapturesLocked selects the indexes of view that a staged
// catalog change makes the overlay rebuild, in view order: those whose own or
// parent descriptor changed, whose rebuild is staged or whose parent heap c
// replaced. Unready indexes are forgotten in c;
// virtual (partitioned) indexes are skipped, and staged or transported candidates
// that still match their store are kept. Each capture adds a committed storage
// read fence to c.
// owner is the transaction's journal before this statement. The caller holds
// Engine.mu; this takes no lock and returns catalog.Conflict for a missing
// parent or store, or a candidate that no longer matches.
func SelectOverlayCapturesLocked(
	published *storage.Store,
	view catalog.Read,
	staged *catalog.Candidate,
	stage Stage,
	owner, c *session.Journal,
) ([]OverlayCapture, error) {
	var captures []OverlayCapture
	for a, idx := range view.Indexes() {
		if idx.SQLIndex == nil {
			continue
		}
		parent, ok := view.Relation(idx.SQLIndex.Parent)
		if !ok {
			return nil, catalog.Conflict{}
		}
		old, existed := staged.Base.Relation(parent.Address())
		shape, replaced := c.Storage[parent.Address()]
		storageChanged := replaced && shape.Shape.Replacement != session.PrivateStorage(published, owner, parent.Address())
		if !storageChanged && staged.Get(a) == nil && stage.Rebuilds[a] == nil && (!existed || slices.Equal(old.Attributes, parent.Attributes)) {
			continue
		}
		if !idx.SQLIndex.Ready {
			JournalOf(c.Indexes).Forget(a)
			continue
		}
		// Virtual indexes own ancestry/validity metadata, never heap captures or
		// installation roots. Their exact descriptor fences were captured above.
		if parent.Partition != nil {
			continue
		}
		// Unchanged key semantics permit root reuse only on the same storage
		// incarnation; a replacement heap needs its own physical baseline.
		if previous, ok := staged.Base.Relation(a); !storageChanged &&
			ok &&
			previous.SQLIndex != nil &&
			previous.SQLIndex.Ready &&
			stage.Rebuilds[a] == nil &&
			existed &&
			slices.Equal(old.Attributes, parent.Attributes) &&
			SameIndexKeySemantics(previous, idx) {
			continue
		}
		if previous, ok := staged.Base.Relation(a); !storageChanged &&
			ok &&
			previous.SQLIndex != nil &&
			previous.SQLIndex.Ready &&
			stage.Rebuilds[a] == nil &&
			existed &&
			slices.Equal(old.Attributes, parent.Attributes) &&
			ginPresentationIndexSemantics(previous, idx) {
			store := session.PrivateStorage(published, c, parent.Address())
			root := EffectiveRoot(published.IndexRoots, owner, a)
			if store == nil || root == nil {
				return nil, catalog.Conflict{}
			}
			if owner != nil {
				journal := JournalIndexesOrZero(owner)
				if private := journal.UniqueRoots[a]; private != nil {
					candidate, exists := journal.Candidates[a]
					if !exists || candidate.Root != private || !candidate.MatchesIndex(previous, store) {
						return nil, catalog.Conflict{}
					}
				}
			}
			snapshot := *store
			snapshot.IndexSource = store.IndexIdentity()
			captures = append(
				captures,
				OverlayCapture{Index: idx, Parent: parent, Store: snapshot, PresentationSource: previous, SourceParent: old, PresentationRoot: root},
			)
			c.AddFence(session.NewStorageReadFence(parent.Address(), published.Relations[parent.Address()]))
			continue
		}
		if previous, ok := staged.Base.Relation(a); ok &&
			previous.SQLIndex != nil &&
			previous.SQLIndex.Ready &&
			!previous.SQLIndex.Valid &&
			!idx.SQLIndex.Valid &&
			stage.Rebuilds[a] == nil &&
			SameIndexKeySemantics(previous, idx) {
			if _, produced := stage.Candidates[a]; !produced {
				// A generic parent heap replacement is not repair authority for
				// an existing ready-invalid index or its retained phase root.
				continue
			}
		}
		store := session.PrivateStorage(published, c, parent.Address())
		if store == nil {
			return nil, catalog.Conflict{}
		}
		if _, produced := stage.Candidates[a]; produced {
			candidate, exists := JournalIndexesOrZero(c).Candidates[a]
			if !exists || !candidate.MatchesIndex(idx, store) {
				return nil, catalog.Conflict{}
			}
			continue
		}
		if _, transported := stage.Layouts[a]; transported {
			if candidate, exists := JournalIndexesOrZero(c).Candidates[a]; exists && candidate.MatchesIndex(idx, store) && stage.Rebuilds[a] == nil {
				continue
			}
		}
		snapshot := *store
		snapshot.IndexSource = store.IndexIdentity()
		capture := OverlayCapture{Index: idx, Parent: parent, Store: snapshot}
		if storageChanged && shape.MaterializedConcurrent && idx.SQLIndex.Method == catalog.GinMethod {
			previous := session.PrivateStorage(published, owner, parent.Address())
			if previous == nil {
				return nil, catalog.Conflict{}
			}
			capture.GinPredecessor = *previous
			capture.GinSource = EffectiveRoot(published.IndexRoots, owner, a)
			capture.GinCommittedSource = published.IndexRoots[a]
		}
		captures = append(captures, capture)
		c.AddFence(session.NewStorageReadFence(parent.Address(), published.Relations[parent.Address()]))
	}
	return captures, nil
}
