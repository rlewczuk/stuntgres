package catalog

import (
	"iter"

	"stuntgres/internal/engine/ids"
)

// A state keeps its relations in a second persistent map: exactly the
// descriptor entries whose value is a *Relation. Walks that only look for
// relations (inheritance children, a table's indexes) visit those few entries
// instead of every built-in routine, operator and type.
//
// Membership depends only on the stored value's type, which an in-place edit
// of a descriptor cannot change. SetDescriptor, RemoveDescriptor and
// Candidate.State keep the map equal to the relation entries of the
// descriptor map; copies share it like the descriptor map. During a bulk load
// the relations live in a Go map beside the bulk descriptors.
//
// A third map holds the indexes of stored relations. The declared indexes of
// the system catalogs are not in it: they have no storage, so the index walks
// of storage, publication and DDL need not meet them.

// walkedIndex returns d if Indexes lists it, else nil.
func walkedIndex(d Descriptor) *Relation {
	r, ok := d.(*Relation)
	if !ok || r.SQLIndex == nil && r.RelationKind != IndexRelation || IsCatalogIndex(r) {
		return nil
	}
	return r
}

// updateRelations records that the entry at a changes from old to next.
func (s *State) updateRelations(a ids.ObjectAddress, old, next Descriptor) {
	r, is := next.(*Relation)
	if _, was := old.(*Relation); !is && !was {
		return
	}
	index, wasIndex := walkedIndex(next), walkedIndex(old) != nil
	if s.bulk != nil {
		if index != nil {
			if s.bulk.indexes == nil {
				s.bulk.indexes = make(map[ids.ObjectAddress]*Relation)
			}
			s.bulk.indexes[a] = index
		} else if wasIndex {
			delete(s.bulk.indexes, a)
		}
		if is {
			s.bulk.relations[a] = r
		} else {
			delete(s.bulk.relations, a)
		}
		return
	}
	if index != nil {
		s.indexes = s.indexes.Set(a, index)
	} else if wasIndex {
		s.indexes = s.indexes.Delete(a)
	}
	if is {
		s.relations = s.relations.Set(a, r)
	} else {
		s.relations = s.relations.Delete(a)
	}
}

// Relations iterates every *Relation descriptor in unspecified order. Like
// Descriptors it visits the entries present when it is called, each once,
// even when the loop body writes to s (outside a bulk load), and it returns
// one closure that callers range over without allocating.
func (s *State) Relations() iter.Seq2[ids.ObjectAddress, *Relation] {
	bulk, version := s.bulk, s.relations
	return func(yield func(ids.ObjectAddress, *Relation) bool) {
		if bulk != nil {
			for a, r := range bulk.relations {
				if !yield(a, r) {
					return
				}
			}
			return
		}
		for a, r := range version.All() {
			if !yield(a, r) {
				return
			}
		}
	}
}

// Indexes is Relations for the indexes of stored relations: every index
// descriptor except the declared indexes of the system catalogs.
func (s *State) Indexes() iter.Seq2[ids.ObjectAddress, *Relation] {
	bulk, version := s.bulk, s.indexes
	return func(yield func(ids.ObjectAddress, *Relation) bool) {
		if bulk != nil {
			for a, r := range bulk.indexes {
				if !yield(a, r) {
					return
				}
			}
			return
		}
		for a, r := range version.All() {
			if !yield(a, r) {
				return
			}
		}
	}
}
