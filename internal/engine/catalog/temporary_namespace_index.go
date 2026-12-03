package catalog

import (
	"iter"

	"stuntgres/internal/engine/ids"
)

// A state keeps its temporary namespaces, the *Namespace descriptors with a
// session Temporary token, in one more persistent map, so session end finds a
// session's namespaces without visiting every descriptor. SetDescriptor,
// RemoveDescriptor and Candidate.State keep the map equal to the matching
// descriptor entries; copies share it like the descriptor map.

func temporaryNamespace(d Descriptor) (*Namespace, bool) {
	n, ok := d.(*Namespace)
	return n, ok && n.Temporary != (ids.SessionToken{})
}

// TemporaryNamespaces iterates, in unspecified order, the namespaces that
// belong to a session.
func (r Read) TemporaryNamespaces() iter.Seq2[ids.ObjectAddress, *Namespace] {
	if r.state == nil {
		return func(func(ids.ObjectAddress, *Namespace) bool) {}
	}
	return r.state.derived.temporaryNamespaces.All()
}
