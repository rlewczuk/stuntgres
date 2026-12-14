package catalog

import (
	"errors"
	"iter"

	"stuntgres/internal/engine/ids"
)

// Immutable database, subscription, replication origin, parameter and tablespace
// descriptors are projected into each database's own domain. Preparation uses
// each peer's current root; publication without shared changes allocates nothing.
// The cluster mutex is held throughout.

var errDatabaseIdentityExhausted = errors.New("stuntgres: database identity exhausted")

// RetainDatabasesLocked replaces the database descriptors of next, an
// unpublished state, with the store's published ones. Attachment identity and
// ACLs belong to the destination, not to portable state. Peer database labels
// (including absence) also belong to the destination; only the selected database
// keeps its candidate Reset/Restore association.
func (s *Store) RetainDatabasesLocked(next *State) {
	for address, descriptor := range next.Descriptors() {
		if address.ClassID == ids.DatabaseClassID {
			next.UnbindName(DescriptorNameKey(descriptor))
			next.RemoveDescriptor(address)
		}
	}
	for address, descriptor := range s.State.Descriptors() {
		if address.ClassID == ids.DatabaseClassID {
			next.SetDescriptor(address, descriptor)
			next.BindName(DescriptorNameKey(descriptor), address)
		}
	}
	for key, record := range next.sharedSecurityLabels.All() {
		if key.Object.ClassID == ids.DatabaseClassID && key.Object.ObjectID != s.DatabaseAddress().ObjectID {
			if retained := s.State.SecurityLabel(key); retained != record {
				next.SetSecurityLabel(key, retained)
			}
		}
	}
	for key, record := range s.State.sharedSecurityLabels.All() {
		if key.Object.ClassID == ids.DatabaseClassID && key.Object.ObjectID != s.DatabaseAddress().ObjectID &&
			next.SecurityLabel(key) != record {
			next.SetSecurityLabel(key, record)
		}
	}
}

// InheritTablespacesLocked attaches a new database to the current shared
// builtins. Replacement instead composes its candidate alias/name image with
// current destination OWNER/ACL at the core preparation boundary.
func (s *Store) InheritTablespacesLocked(next *State) {
	for _, builtin := range BuiltinTablespaces {
		address := ids.ObjectAddress{ClassID: ids.TablespaceClassID, ObjectID: builtin.OID}
		if old := next.Get(address); old != nil {
			next.UnbindName(DescriptorNameKey(old))
		}
	}
	for _, builtin := range BuiltinTablespaces {
		address := ids.ObjectAddress{ClassID: ids.TablespaceClassID, ObjectID: builtin.OID}
		descriptor := s.State.Get(address)
		next.SetDescriptor(address, descriptor)
		next.BindName(DescriptorNameKey(descriptor), address)
	}
}

// sharedClass reports whether a addresses a cluster object projected into each
// database's own domain.
func sharedClass(a ids.ObjectAddress) bool {
	return a.ClassID == ids.DatabaseClassID ||
		a.ClassID == ids.SubscriptionClassID ||
		a.ClassID == ids.ReplicationOriginClassID ||
		a.ClassID == ids.ParameterClassID ||
		a.ClassID == ids.TablespaceClassID
}

// A state keeps the entries of the shared classes in one more persistent map,
// so publication compares them without visiting every descriptor.
// SetDescriptor, RemoveDescriptor and Candidate.State keep it equal to the
// matching descriptor entries; copies share it like the descriptor map.
func (s *State) updateShared(a ids.ObjectAddress, d Descriptor) {
	if !sharedClass(a) {
		return
	}
	if d == nil {
		s.derived.shared = s.derived.shared.Delete(a)
	} else if current, found := s.derived.shared.Get(a); !found || current != d {
		s.derived.shared = s.derived.shared.Set(a, d)
	}
}

// SharedRoot carries a prepared catalog and its shared revision frontier.
type SharedRoot struct {
	State        *State
	NextRevision ids.DefinitionRevision
}

// SharedProjection contains prepared roots, one per affected store.
// A nil projection installs nothing.
type SharedProjection map[*Store]SharedRoot

// ProjectSharedLocked prepares all roots before any installation. stores yields
// every attached store, including s; next is s's unpublished root.
func (s *Store) ProjectSharedLocked(next *State, stores iter.Seq[*Store]) SharedProjection {
	next.mustNotBulkLoad()
	s.State.mustNotBulkLoad()
	if next.descriptors == s.State.descriptors && next.ParameterIncarnation() == s.State.ParameterIncarnation() && next.sharedLabelsEqual(s.State) {
		return nil
	}
	// The shared maps hold only database, subscription, origin, parameter and
	// tablespace entries, so a local-only publication visits none of the others.
	if next.sharedLabelsEqual(s.State) &&
		next.ParameterIncarnation() == s.State.ParameterIncarnation() &&
		next.derived.shared.Len() == s.State.derived.shared.Len() &&
		next.derived.shared.Every(func(address ids.ObjectAddress, descriptor Descriptor) bool {
			current, _ := s.State.derived.shared.Get(address)
			return current == descriptor
		}) {
		return nil
	}
	var changed []Descriptor
	var frontier ids.DefinitionRevision
	var removed []Descriptor
	for address, descriptor := range next.derived.shared.All() {
		if current, _ := s.State.derived.shared.Get(address); current != descriptor {
			changed = append(changed, descriptor)
			frontier, _ = AdvanceRevisionFrontier(frontier, descriptor)
		}
	}
	for address, descriptor := range s.State.derived.shared.All() {
		if _, found := next.derived.shared.Get(address); !found {
			removed = append(removed, descriptor)
		}
	}
	var roots SharedProjection
	for target := range stores {
		root := next
		if target != s {
			root = CloneState(target.State)
			root.projectSharedLabels(next)
		}
		root.SetParameterIncarnation(next.ParameterIncarnation())
		for _, descriptor := range removed {
			root.UnbindName(DescriptorNameKey(descriptor))
			root.RemoveDescriptor(descriptor.Address())
		}
		for _, descriptor := range changed {
			if old := root.Get(descriptor.Address()); old != nil {
				root.UnbindName(DescriptorNameKey(old))
			}
		}
		// A single transaction can exchange live names through an intermediate
		// spelling. Vacate every old key before installing any replacement.
		for _, descriptor := range changed {
			root.SetDescriptor(descriptor.Address(), descriptor)
			root.BindName(DescriptorNameKey(descriptor), descriptor.Address())
		}
		if roots == nil {
			roots = SharedProjection{}
		}
		roots[target] = SharedRoot{State: root, NextRevision: max(target.NextRevision(), frontier)}
	}
	return roots
}

// SharedOnlyState prepares an empty local incarnation retaining the exact
// immutable shared descriptors, labels and parameter authority. It visits only
// the existing shared index, never unrelated local definitions or backing.
func SharedOnlyState(source *State, epoch ids.CatalogEpoch) *State {
	next := NewState(epoch)
	next.SetParameterIncarnation(source.ParameterIncarnation())
	for address, descriptor := range source.derived.shared.All() {
		next.SetDescriptor(address, descriptor)
		next.BindName(DescriptorNameKey(descriptor), address)
	}
	next.projectSharedLabels(source)
	return next
}

// InstallLocked publishes every prepared root.
func (p SharedProjection) InstallLocked() {
	for target, root := range p {
		target.PublishLocked(root.State)
		target.InstallRevisionFrontierLocked(root.NextRevision)
	}
}

// DatabaseOIDLocked reserves a database OID at or past start and beyond the
// allocation frontiers of target and others, which include transaction-private
// allocations not yet in a published root. Imported definitions may lie beyond
// those frontiers, so it inspects the published roots too. No frontier
// changes: the caller advances start only when the database is published.
func DatabaseOIDLocked(start ids.OID, target *Store, others iter.Seq[*Store]) (ids.OID, error) {
	oid := start
	advance := func(s *Store) bool {
		if s.nextOID == 0 {
			return false
		}
		oid = max(oid, s.nextOID)
		return true
	}
	if oid == 0 || !advance(target) {
		return 0, errDatabaseIdentityExhausted
	}
	for s := range others {
		if !advance(s) {
			return 0, errDatabaseIdentityExhausted
		}
	}
	used := func(s *Store) bool {
		for address, descriptor := range s.State.Descriptors() {
			if (address.ClassID != ids.LargeObjectClassID && address.ClassID != ids.ReplicationOriginClassID && address.ObjectID == oid) ||
				DefinitionOIDUsed(descriptor, oid) {
				return true
			}
		}
		for _, record := range s.State.DefaultACLs() {
			if record != nil && record.OID == oid {
				return true
			}
		}
		return false
	}
	for oid != ^ids.OID(0) {
		reserved := used(target)
		for s := range others {
			if reserved {
				break
			}
			reserved = used(s)
		}
		if !reserved {
			return oid, nil
		}
		oid++
	}
	return 0, errDatabaseIdentityExhausted
}
