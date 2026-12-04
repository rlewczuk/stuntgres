package stored

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
)

// ScalarRoutinePublish is the completed, publication-only mapping proof.
// Its reads, descriptors and all returned backing are immutable and borrowed.
// Only RefreshStoredScalarRoutine can mint a nonempty proof.
type ScalarRoutinePublish struct {
	source, completed catalog.Read
	descriptors       []catalog.Descriptor
	before, after     *catalog.Procedure // Exact checked operation, never current lookup authority.
}

func (p *ScalarRoutinePublish) Descriptors() []catalog.Descriptor {
	if p == nil {
		return nil
	}
	return p.descriptors
}

// VisitDomainRecipeUpdates reports only exact mapped domain wrappers installed
// in the same owner's stage with the checked routine successor. The caller must
// still fence the actual entry and published descriptors.
func (p *ScalarRoutinePublish) VisitDomainRecipeUpdates(stage *catalog.Candidate, visit func(before, after *catalog.Type, routine *catalog.Procedure)) {
	if p == nil || p.after == nil || p.source.CatalogOwner() != stage.Base.CatalogOwner() || p.source.Epoch() != stage.Base.Epoch() ||
		stage.Base.Get(p.before.Address()) != p.before || stage.Get(p.after.Address()) != p.after {
		return
	}
	for _, descriptor := range p.descriptors {
		next, ok := descriptor.(*catalog.Type)
		if !ok || !next.SQLType.IsDomain() {
			continue
		}
		address := next.Address()
		if p.completed.Get(address) != next || stage.Get(address) != next {
			continue
		}
		old, ok := p.source.Type(address)
		if ok && old.SQLType == next.SQLType && old.Revision() < next.Revision() {
			visit(old, next, p.after)
		}
	}
}

// IndexSource authenticates an exact mapper output, never a same-address copy.
// Physical-root retention is separately owned by index and must authenticate
// the actual source root and row storage before consuming this proof.
func (p *ScalarRoutinePublish) IndexSource(index *catalog.Relation) (catalog.Read, catalog.Read, *catalog.Relation, error) {
	if p == nil || index == nil || index.SQLIndex == nil || p.source.State() == nil || p.completed.State() == nil || p.completed.Get(index.Address()) != index {
		return catalog.Read{}, catalog.Read{}, nil, ids.ErrCatalogReplaced
	}
	for _, descriptor := range p.descriptors {
		if descriptor != index {
			continue
		}
		old, ok := p.source.Relation(index.Address())
		if !ok || old.SQLIndex == nil {
			break
		}
		provider := p.source.CatalogOwner().Provider(index.Address().ClassID)
		if provider == nil {
			break
		}
		if err := provider.Validate(p.source, old); err != nil {
			return catalog.Read{}, catalog.Read{}, nil, err
		}
		if err := provider.Validate(p.completed, index); err != nil {
			return catalog.Read{}, catalog.Read{}, nil, err
		}
		return p.source, p.completed, old, nil
	}
	return catalog.Read{}, catalog.Read{}, nil, ids.ErrCatalogReplaced
}

// ScalarRelationSuccessor validates only the exact mapper-minted chain from an
// accepted relation to the current descriptor. It grants no executable refresh
// authority and does not validate unrelated analysis or folded providers.
func ScalarRelationSuccessor(read catalog.Read, original, current *catalog.Relation) bool {
	if original == nil || current == nil || read.CatalogOwner() == nil || original.Address() != current.Address() || read.Get(current.Address()) != current {
		return false
	}
	for current != original {
		publication, ok := current.ScalarPublish.(*ScalarRoutinePublish)
		if !ok || publication == nil || publication.source.CatalogOwner() != read.CatalogOwner() || publication.source.Epoch() != read.Epoch() ||
			publication.completed.Get(current.Address()) != current {
			return false
		}
		found := false
		for _, descriptor := range publication.descriptors {
			found = found || descriptor == current
		}
		if !found {
			return false
		}
		source, ok := publication.source.Relation(current.Address())
		if !ok || source == current || source.Revision() >= current.Revision() {
			return false
		}
		current = source
	}
	return true
}
