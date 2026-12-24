package extension

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
)

// AuthorityObservation is what one extension script observed when its stage was
// authorized: the revision of the published role record, and the namespace and
// database rows.
type AuthorityObservation struct {
	// Roles is not the revision the stage itself read, which can be the pending
	// one of the statement or its transaction: Current compares it with the
	// published record.
	Roles               uint64
	NamespaceAddress    ids.ObjectAddress
	Namespace, Database catalog.Descriptor
}

// Current reports whether a script's observation still holds against the
// published state and role revision; names are the journal's captured names.
// Extension scripts insert the database-wide row before their members.
// Preserve that public uniqueness diagnostic when a competing installation
// wins after this script's private snapshot; unrelated catalog fences retain
// the central publication-conflict contract. The name check does not depend
// on the observation, so repeating it per fence keeps the first error.
func (o AuthorityObservation) Current(names map[ids.NameKey]ids.ObjectAddress, state *catalog.State, roles uint64) error {
	for key, original := range names {
		if key.ClassID == ids.ExtensionClassID && original == (ids.ObjectAddress{}) && state.NameAddress(key) != original {
			return nameConflict(key.Name)
		}
	}
	if roles != o.Roles ||
		o.NamespaceAddress.ClassID != ids.NamespaceClassID ||
		o.NamespaceAddress.ObjectID == 0 ||
		o.NamespaceAddress.SubID != 0 ||
		o.Database == nil ||
		state.Get(o.NamespaceAddress) != o.Namespace ||
		state.Get(o.Database.Address()) != o.Database {
		return catalog.Conflict{}
	}
	return nil
}
