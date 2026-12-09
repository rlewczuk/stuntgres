package catalog

import (
	"iter"

	"stuntgres/internal/engine/ids"
	"stuntgres/internal/util"
)

// Write access to an unpublished catalog state.
//
// These methods, the constructors and CloneState are the only code that
// changes the descriptor and name maps. Callers write only to states they are
// still building: the bootstrap seed, a clone, a stage candidate or a
// replacement before publication. A published state is never written again;
// the engine's publication swaps the whole state under its mutex.

// SetDescriptor stores d at a.
func (s *State) SetDescriptor(a ids.ObjectAddress, d Descriptor) {
	old, _ := s.findDescriptor(a)
	s.replaceDescriptor(a, old, d)
}

// addSeedDescriptor stores d at a, which the seed's bulk load has not filled
// yet, without SetDescriptor's lookup of the descriptor it replaces. A second
// install at one address panics. Outside a bulk load it is SetDescriptor.
func (s *State) addSeedDescriptor(a ids.ObjectAddress, d Descriptor) {
	if s.bulk == nil {
		s.SetDescriptor(a, d)
		return
	}
	n := s.descriptorCount()
	s.replaceDescriptor(a, nil, d)
	if s.descriptorCount() == n {
		panic("stuntgres: builtin seed installs one catalog address twice")
	}
}

// replaceDescriptor stores d at a, where old is the descriptor a held or nil.
func (s *State) replaceDescriptor(a ids.ObjectAddress, old, d Descriptor) {
	s.updateCastIndex(old, d)
	s.putDescriptor(a, d)
	s.updateRelations(a, old, d)
	s.updateUnseeded(a, d)
	s.updateDerivedIndexes(a, old, d)
	s.raiseOIDCeiling(a, d)
}

// updateDerivedIndexes maintains the derived indexes after the descriptor at a
// changed from old to next (either may be nil). The descriptor map already
// holds next: the default operator class index sorts by descriptor names.
func (s *State) updateDerivedIndexes(a ids.ObjectAddress, old, next Descriptor) {
	x := &s.derived
	s.updateDefaultClasses(old, next)
	x.eventTriggers = reindex(x.eventTriggers, old, next, ofKind[*EventTrigger])
	x.subscriptions = reindex(x.subscriptions, old, next, ofKind[*Subscription])
	x.replicationOrigins = reindex(x.replicationOrigins, old, next, ofKind[*ReplicationOrigin])
	x.publications = reindex(x.publications, old, next, ofKind[*Publication])
	x.publicationRelations = reindex(x.publicationRelations, old, next, ofKind[*PublicationRelation])
	x.publicationNamespaces = reindex(x.publicationNamespaces, old, next, ofKind[*PublicationNamespace])
	s.updateForeignKeyActionOwners(old, next)
	s.updateExtensionMembers(a, old, next)
	x.temporaryNamespaces = reindex(x.temporaryNamespaces, old, next, temporaryNamespace)
	s.updateShared(a, next)
}

// reindex returns the kind index m after the descriptor at one address changed
// from old to next (either may be nil). selected picks the descriptors m holds.
// Old's entry leaves unless next is selected at the same address; next's entry
// is set unless m already holds exactly next, which keeps m's version.
func reindex[T interface {
	comparable
	Descriptor
}](m util.PersistentMap[ids.ObjectAddress, T], old, next Descriptor, selected func(Descriptor) (T, bool)) util.PersistentMap[ids.ObjectAddress, T] {
	a, was := selected(old)
	b, is := selected(next)
	if was && (!is || a.Address() != b.Address()) {
		m = m.Delete(a.Address())
	}
	if is {
		if current, found := m.Get(b.Address()); !found || current != b {
			m = m.Set(b.Address(), b)
		}
	}
	return m
}

// ofKind selects the descriptors of kind T for reindex.
func ofKind[T Descriptor](d Descriptor) (T, bool) {
	t, ok := d.(T)
	return t, ok
}

// RemoveDescriptor deletes the descriptor at a.
func (s *State) RemoveDescriptor(a ids.ObjectAddress) {
	old, _ := s.findDescriptor(a)
	s.updateCastIndex(old, nil)
	s.updateRelations(a, old, nil)
	s.updateUnseeded(a, nil)
	s.updateDerivedIndexes(a, old, nil)
	s.dropDescriptor(a)
}

// BindName binds k to a.
func (s *State) BindName(k ids.NameKey, a ids.ObjectAddress) { s.putName(k, a) }

// UnbindName removes the binding of k.
func (s *State) UnbindName(k ids.NameKey) { s.dropName(k) }

// ResetDescriptors gives s an empty descriptor map. Names stay as they are.
func (s *State) ResetDescriptors() {
	s.mustNotBulkLoad()
	s.descriptors = util.PersistentMap[ids.ObjectAddress, Descriptor]{}
	s.relations = util.PersistentMap[ids.ObjectAddress, *Relation]{}
	s.indexes = util.PersistentMap[ids.ObjectAddress, *Relation]{}
	s.unseeded, s.unseededAll = util.PersistentMap[ids.ObjectAddress, Descriptor]{}, false
	s.procedureNames = nil
	s.castPairs = nil
	s.derived = derivedIndexes{}
	s.oidCeiling = 0
}

// ResetMaps gives s empty descriptor and name maps and iterates the previous
// descriptors, which s no longer uses. Writers that refill s use a bulk load.
func (s *State) ResetMaps() iter.Seq2[ids.ObjectAddress, Descriptor] {
	s.mustNotBulkLoad()
	previous := s.descriptors
	s.descriptors = util.PersistentMap[ids.ObjectAddress, Descriptor]{}
	s.relations = util.PersistentMap[ids.ObjectAddress, *Relation]{}
	s.indexes = util.PersistentMap[ids.ObjectAddress, *Relation]{}
	s.unseeded, s.unseededAll = util.PersistentMap[ids.ObjectAddress, Descriptor]{}, false
	s.names = util.PersistentMap[ids.NameKey, ids.ObjectAddress]{}
	s.procedureNames = nil
	s.castPairs = nil
	s.derived = derivedIndexes{}
	s.oidCeiling = 0
	return previous.All()
}
