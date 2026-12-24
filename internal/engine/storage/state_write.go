package storage

import (
	"maps"
	"slices"

	"stuntgres/internal/engine/ids"
)

// The maps of a Store are published: a reader may capture one under Engine.mu
// and read it after the release, so a map that was installed in a Store never
// changes. These methods are the only writers of the four fields. A setter for
// some entries copies the map, changes the copy and installs it; it copies
// once per call and not at all without a change. A Replace method installs the
// supplied map, which the caller must not change afterwards. The test
// lockcheck.TestPublishedMapsAreNotChangedInPlace rejects every other write.
//
// Engine callers hold the owning Engine.mu, including bootstrap and isolated
// replacement engines. Standalone storage fixtures instead have exclusive
// ownership of their Store. Reads remain direct. Installs retain the supplied
// pointers. These methods do not lock, validate or call back into the engine.

// installed returns a copy of m with the entries of changes.
func installed[V any](m, changes map[ids.ObjectAddress]V) map[ids.ObjectAddress]V {
	if len(changes) == 0 {
		return m
	}
	next := maps.Clone(m)
	if next == nil {
		next = make(map[ids.ObjectAddress]V, len(changes))
	}
	maps.Copy(next, changes)
	return next
}

// removed returns a copy of m without a, or m when it has no a.
func removed[V any](m map[ids.ObjectAddress]V, a ids.ObjectAddress) map[ids.ObjectAddress]V {
	if _, ok := m[a]; !ok {
		return m
	}
	next := maps.Clone(m)
	delete(next, a)
	return next
}

// InstallRelationLocked stores relation at a.
func (s *Store) InstallRelationLocked(a ids.ObjectAddress, relation *Relation) {
	s.InstallRelationsLocked(map[ids.ObjectAddress]*Relation{a: relation})
}

// InstallRelationsLocked stores every relation of relations at its address.
func (s *Store) InstallRelationsLocked(relations map[ids.ObjectAddress]*Relation) {
	s.Relations = installed(s.Relations, relations)
}

// RemoveRelationLocked removes the relation at a.
func (s *Store) RemoveRelationLocked(a ids.ObjectAddress) { s.Relations = removed(s.Relations, a) }

// ReplaceRelationsLocked installs the supplied relation map.
func (s *Store) ReplaceRelationsLocked(relations map[ids.ObjectAddress]*Relation) {
	s.Relations = relations
}

// InstallRelationMetadataLocked stores metadata at a.
func (s *Store) InstallRelationMetadataLocked(a ids.ObjectAddress, metadata *RelationMetadata) {
	s.RelationMetadata = installed(s.RelationMetadata, map[ids.ObjectAddress]*RelationMetadata{a: metadata})
}

// ReplaceRelationMetadataLocked installs the supplied metadata map.
func (s *Store) ReplaceRelationMetadataLocked(metadata map[ids.ObjectAddress]*RelationMetadata) {
	s.RelationMetadata = metadata
}

// InstallSequenceLocked stores generator at a.
func (s *Store) InstallSequenceLocked(a ids.ObjectAddress, generator *SequenceGenerator) {
	s.Sequences = installed(s.Sequences, map[ids.ObjectAddress]*SequenceGenerator{a: generator})
}

// UpdateSequencesLocked removes the generators at removals and then stores
// every generator of generators at its address.
func (s *Store) UpdateSequencesLocked(removals []ids.ObjectAddress, generators map[ids.ObjectAddress]*SequenceGenerator) {
	present := func(a ids.ObjectAddress) bool { _, ok := s.Sequences[a]; return ok }
	if len(generators) == 0 && !slices.ContainsFunc(removals, present) {
		return
	}
	next := maps.Clone(s.Sequences)
	for _, a := range removals {
		delete(next, a)
	}
	s.Sequences = installed(next, generators)
}

// ReplaceSequencesLocked installs the supplied generator map.
func (s *Store) ReplaceSequencesLocked(sequences map[ids.ObjectAddress]*SequenceGenerator) {
	s.Sequences = sequences
}

// InstallIndexRootLocked stores root at a.
func (s *Store) InstallIndexRootLocked(a ids.ObjectAddress, root *IndexRoot) {
	s.InstallIndexRootsLocked(map[ids.ObjectAddress]*IndexRoot{a: root})
}

// InstallIndexRootsLocked stores every root of roots at its address.
func (s *Store) InstallIndexRootsLocked(roots map[ids.ObjectAddress]*IndexRoot) {
	s.IndexRoots = installed(s.IndexRoots, roots)
}

// RemoveIndexRootLocked removes the root at a.
func (s *Store) RemoveIndexRootLocked(a ids.ObjectAddress) { s.IndexRoots = removed(s.IndexRoots, a) }

// ReplaceIndexRootsLocked installs the supplied index-root map.
func (s *Store) ReplaceIndexRootsLocked(roots map[ids.ObjectAddress]*IndexRoot) { s.IndexRoots = roots }
