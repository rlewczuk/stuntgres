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
	if old != nil && old != next {
		switch d := old.(type) {
		case *EventTrigger:
			if d != nil {
				x.eventTriggers = x.eventTriggers.Delete(d.Address())
			}
		case *Subscription:
			if d != nil {
				x.subscriptions = x.subscriptions.Delete(d.Address())
			}
		case *ReplicationOrigin:
			if d != nil {
				x.replicationOrigins = x.replicationOrigins.Delete(d.Address())
			}
		case *Publication:
			if d != nil {
				x.publications = x.publications.Delete(d.Address())
			}
		case *PublicationRelation:
			if d != nil {
				x.publicationRelations = x.publicationRelations.Delete(d.Address())
			}
		case *PublicationNamespace:
			if d != nil {
				x.publicationNamespaces = x.publicationNamespaces.Delete(d.Address())
			}
		case *Extension:
			if d != nil {
				x.extensions = x.extensions.Delete(a)
			}
		case *ForeignObject:
			if d != nil {
				x.foreignObjects = x.foreignObjects.Delete(a)
			}
		case *Namespace:
			if d != nil {
				x.namespaces = x.namespaces.Delete(a)
				if d.Temporary != (ids.SessionToken{}) {
					x.temporaryNamespaces = x.temporaryNamespaces.Delete(d.Address())
				}
			}
		case *Language:
			if d != nil {
				x.languages = x.languages.Delete(a)
			}
		case *Transform:
			if d != nil {
				x.transforms = x.transforms.Delete(a)
			}
		case *Statistics:
			if d != nil {
				x.statistics = x.statistics.Delete(a)
			}
		case *LargeObject:
			if d != nil {
				x.largeObjects = x.largeObjects.Delete(a)
			}
		case *Database:
			if d != nil {
				x.databases = x.databases.Delete(a)
			}
		case *Tablespace:
			if d != nil {
				x.tablespaces = x.tablespaces.Delete(a)
			}
		case *Parameter:
			if d != nil {
				x.parameters = x.parameters.Delete(a)
			}
		}
	}
	if next != nil && old != next {
		switch d := next.(type) {
		case *EventTrigger:
			if d != nil {
				x.eventTriggers = x.eventTriggers.Set(d.Address(), d)
			}
		case *Subscription:
			if d != nil {
				x.subscriptions = x.subscriptions.Set(d.Address(), d)
			}
		case *ReplicationOrigin:
			if d != nil {
				x.replicationOrigins = x.replicationOrigins.Set(d.Address(), d)
			}
		case *Publication:
			if d != nil {
				x.publications = x.publications.Set(d.Address(), d)
			}
		case *PublicationRelation:
			if d != nil {
				x.publicationRelations = x.publicationRelations.Set(d.Address(), d)
			}
		case *PublicationNamespace:
			if d != nil {
				x.publicationNamespaces = x.publicationNamespaces.Set(d.Address(), d)
			}
		case *Extension:
			if d != nil {
				x.extensions = x.extensions.Set(a, d)
			}
		case *ForeignObject:
			if d != nil {
				x.foreignObjects = x.foreignObjects.Set(a, d)
			}
		case *Namespace:
			if d != nil {
				x.namespaces = x.namespaces.Set(a, d)
				if d.Temporary != (ids.SessionToken{}) {
					x.temporaryNamespaces = x.temporaryNamespaces.Set(d.Address(), d)
				}
			}
		case *Language:
			if d != nil {
				x.languages = x.languages.Set(a, d)
			}
		case *Transform:
			if d != nil {
				x.transforms = x.transforms.Set(a, d)
			}
		case *Statistics:
			if d != nil {
				x.statistics = x.statistics.Set(a, d)
			}
		case *LargeObject:
			if d != nil {
				x.largeObjects = x.largeObjects.Set(a, d)
			}
		case *Database:
			if d != nil {
				x.databases = x.databases.Set(a, d)
			}
		case *Tablespace:
			if d != nil {
				x.tablespaces = x.tablespaces.Set(a, d)
			}
		case *Parameter:
			if d != nil {
				x.parameters = x.parameters.Set(a, d)
			}
		}
	}
	s.updateForeignKeyActionOwners(old, next)
	s.updateExtensionMembers(a, old, next)
	s.updateShared(a, next)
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
