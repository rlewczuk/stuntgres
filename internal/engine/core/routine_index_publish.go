package core

import (
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/stored"
)

// StageStoredRoutineConsumers installs all checked outputs of an opaque scalar
// publication with Engine.mu held. The engine, not the routine mapper, owns the
// stage and the actual committed/private roots and row storage.
func (h DDLHost) StageStoredRoutineConsumers(publication *stored.ScalarRoutinePublish) error {
	e, stage := h.E, h.CatalogStage
	if e == nil || stage == nil || stage.Owner != e || stage.Base.CatalogOwner() != &e.Catalog.Owner || stage.Base.Epoch() != e.Catalog.State.Epoch() {
		return ids.ErrCatalogReplaced
	}
	for _, descriptor := range publication.Descriptors() {
		if err := stage.Replace(descriptor); err != nil {
			return err
		}
	}
	publication.VisitDomainRecipeUpdates(&stage.Candidate, stage.recordStoredDomainRecipeUpdate)
	target := h.StageRead()
	changes := OperationCatalog(h.Op)
	var journal index.Journal
	if changes != nil {
		journal = index.JournalIndexesOrZero(changes)
	}
	for _, descriptor := range publication.Descriptors() {
		idx, ok := descriptor.(*catalog.Relation)
		if !ok || idx.SQLIndex == nil || !idx.SQLIndex.Ready || !idx.SQLIndex.Live {
			continue
		}
		parent, ok := target.Relation(idx.SQLIndex.Parent)
		if !ok {
			return ids.ErrCatalogReplaced
		}
		if parent.Partition != nil {
			continue
		}
		previous := journal.Candidates[idx.Address()]
		privateRoot := journal.UniqueRoots[idx.Address()]
		if staged, exists := stage.IndexesOrZero().Candidates[idx.Address()]; exists {
			previous, privateRoot = staged, staged.Root
		}
		input := index.RoutineRootInput{
			Publish: publication, Target: target, Index: idx, Committed: e.Catalog.Current(), CommittedRoots: e.Storage.IndexRoots, CommittedStores: e.Storage.Relations,
			Store: e.PrivateStorageLocked(changes, parent.Address()), Previous: previous, PrivateRoot: privateRoot, Rebuilds: stage.IndexesOrZero().Rebuilds,
		}
		if changes != nil {
			input.OriginalIndex, input.OriginalParent = changes.Originals[idx.Address()], changes.Originals[parent.Address()]
		}
		candidate, err := index.PreserveRoutineRoot(input)
		if err != nil {
			return err
		}
		stage.recordIndexCandidate(idx.Address(), candidate)
	}
	return nil
}

// A domain recipe proof belongs to this stage, never to the type wrapper or
// transaction journal. The key is the exact mapper-minted result.
type routineDomainRecipeUpdate struct {
	previous  *catalog.Type
	successor *catalog.Procedure
	epoch     ids.CatalogEpoch
}

func (s *CatalogStage) isStoredDomainRecipeUpdate(current *catalog.State, installed func(ids.ObjectAddress) catalog.Descriptor, typ *catalog.Type) bool {
	proof, ok := s.routineDomainRecipes[typ]
	return ok && proof.epoch == current.Epoch() && current.Get(typ.Address()) == proof.previous &&
		installed(typ.Address()) == typ && installed(proof.successor.Address()) == proof.successor
}

func (s *CatalogStage) recordStoredDomainRecipeUpdate(before, after *catalog.Type, routine *catalog.Procedure) {
	if s.routineDomainRecipes == nil {
		s.routineDomainRecipes = make(map[*catalog.Type]routineDomainRecipeUpdate)
	}
	s.routineDomainRecipes[after] = routineDomainRecipeUpdate{previous: before, successor: routine, epoch: s.Base.Epoch()}

	// Newly selected defaults or coercions consume ordinary definition
	// providers. Already-staged providers have their own predecessor fences.
	observe := func(ref ids.ObjectRef) {
		address := ref.Address
		address.SubID = 0
		if s.Get(address) == nil {
			if source := s.Base.Get(address); source != nil && !slices.Contains(s.definitionSources, source) {
				s.definitionSources = append(s.definitionSources, source)
			}
		}
	}
	for i, check := range after.DomainChecks {
		for _, dependency := range check.Dependencies {
			if !slices.Contains(before.DomainChecks[i].Dependencies, dependency) {
				observe(dependency.Ref)
			}
		}
	}
	if definition := after.DomainDefault; definition != nil && definition != before.DomainDefault {
		for _, ref := range definition.Dependencies {
			if !slices.Contains(before.DomainDefault.Dependencies, ref) {
				observe(ref)
			}
		}
	}
}
