package catalog

import (
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/util"
)

// updateDerivedEntry returns m with value stored at key when present, or key
// removed from m otherwise. A typed-nil value is a no-op: the derived indexes
// never hold nil descriptors.
func updateDerivedEntry[T comparable](m util.PersistentMap[ids.ObjectAddress, T], key ids.ObjectAddress, value T, present bool) util.PersistentMap[ids.ObjectAddress, T] {
	var zero T
	if value == zero {
		return m
	}
	if present {
		return m.Set(key, value)
	}
	return m.Delete(key)
}

// descriptorAddress returns d's address, or the zero address for a typed-nil
// d, so address-keyed derived indexes can compute their key before the
// typed-nil no-op.
func descriptorAddress[T any, P interface {
	*T
	Address() ids.ObjectAddress
}](d P) ids.ObjectAddress {
	if d == nil {
		return ids.ObjectAddress{}
	}
	return d.Address()
}

// updateDerivedDescriptor installs (present true) or removes (present false) d
// in the derived index for its concrete descriptor kind.
func (x *derivedIndexes) updateDerivedDescriptor(a ids.ObjectAddress, d Descriptor, present bool) {
	switch d := d.(type) {
	case *EventTrigger:
		x.eventTriggers = updateDerivedEntry(x.eventTriggers, descriptorAddress(d), d, present)
	case *Subscription:
		x.subscriptions = updateDerivedEntry(x.subscriptions, descriptorAddress(d), d, present)
	case *ReplicationOrigin:
		x.replicationOrigins = updateDerivedEntry(x.replicationOrigins, descriptorAddress(d), d, present)
	case *Publication:
		x.publications = updateDerivedEntry(x.publications, descriptorAddress(d), d, present)
	case *PublicationRelation:
		x.publicationRelations = updateDerivedEntry(x.publicationRelations, descriptorAddress(d), d, present)
	case *PublicationNamespace:
		x.publicationNamespaces = updateDerivedEntry(x.publicationNamespaces, descriptorAddress(d), d, present)
	case *Extension:
		x.extensions = updateDerivedEntry(x.extensions, a, d, present)
	case *ForeignObject:
		x.foreignObjects = updateDerivedEntry(x.foreignObjects, a, d, present)
	case *Namespace:
		if d != nil {
			x.namespaces = updateDerivedEntry(x.namespaces, a, d, present)
			if d.Temporary != (ids.SessionToken{}) {
				x.temporaryNamespaces = updateDerivedEntry(x.temporaryNamespaces, d.Address(), d, present)
			}
		}
	case *Language:
		x.languages = updateDerivedEntry(x.languages, a, d, present)
	case *Transform:
		x.transforms = updateDerivedEntry(x.transforms, a, d, present)
	case *Statistics:
		x.statistics = updateDerivedEntry(x.statistics, a, d, present)
	case *LargeObject:
		x.largeObjects = updateDerivedEntry(x.largeObjects, a, d, present)
	case *Database:
		x.databases = updateDerivedEntry(x.databases, a, d, present)
	case *Tablespace:
		x.tablespaces = updateDerivedEntry(x.tablespaces, a, d, present)
	case *Parameter:
		x.parameters = updateDerivedEntry(x.parameters, a, d, present)
	}
}
