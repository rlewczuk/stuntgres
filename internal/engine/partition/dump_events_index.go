package partition

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/dump"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
)

// Delay manual virtual indexes when membership must precede their declarations.
// A valid root must not exist while CREATE TABLE PARTITION OF could synthesize
// a captured child index that the script declares separately. Existing incomplete
// roots also stay absent while ATTACH could consume the wrong physical backing.
func dumpLateIndexTables(view catalog.Read) map[ids.ObjectAddress]bool {
	late := make(map[ids.ObjectAddress]bool)
	for _, idx := range view.Relations() {
		if idx.SQLIndex == nil || idx.SQLIndex.Constraint != nil {
			continue
		}
		table := view.MustRelation(idx.SQLIndex.Parent)
		if table.Partition == nil || late[table.Address()] {
			continue
		}
		if idx.SQLIndex.Valid {
			for _, child := range table.Partition.Children {
				if !DumpNeedsAttach(view, view.MustRelation(child)) {
					late[table.Address()] = true
					break
				}
			}
			continue
		}
		if index.PartitionIndexPreservedInvalid(view, idx) {
			late[table.Address()] = true
			continue
		}
		for _, child := range table.Partition.Children {
			candidate := view.MustRelation(child)
			if !DumpNeedsAttach(view, candidate) {
				continue
			}
			backing := index.PartitionDumpIndexBacking(view, idx.Address(), child)
			if backing == nil || !backing.SQLIndex.Valid {
				late[table.Address()] = true
				break
			}
		}
	}
	return late
}

// indexReplaySets are the per-Dump facts about the captured indexes that the
// DumpEvents phases share. Every map holds only identities and flags, so the
// value travels by value and its maps stay with the DumpEvents call.
type indexReplaySets struct {
	indexIndices map[ids.OID]int // the captured indexes (input)
	// lateTables are partitioned tables whose manual virtual indexes wait for
	// membership; protected are parents with foreign members and an index replay.
	lateTables, protected map[ids.ObjectAddress]bool
	// lateIndexes wait for table membership; autoBackings are the automatic
	// backings of protected parents; deferredCreators follow those backings;
	// explicitAttachments are backings with their own ATTACH PARTITION event.
	lateIndexes, autoBackings, deferredCreators, explicitAttachments map[ids.OID]bool
}

// dumpIndexRelations returns the captured indexes' relations.
func dumpIndexRelations(view catalog.Read, indexIndices map[ids.OID]int) []*catalog.Relation {
	indexes := make([]*catalog.Relation, 0, len(indexIndices))
	for oid := range indexIndices {
		indexes = append(indexes, view.MustRelation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: oid}))
	}
	return indexes
}

// markLateIndexes marks the indexes whose declarations must wait for table
// membership and readies the membership of virtual unique roots.
func (b *dumpEventBuilder) markLateIndexes() {
	for _, idx := range b.indexes {
		oid := idx.Address().ObjectID
		b.sets.lateIndexes[oid] = idx.SQLIndex.Constraint == nil && b.sets.lateTables[idx.SQLIndex.Parent] ||
			preservedReplayBacking(b.view, idx) ||
			index.PartitionPreservedReplayLocal(b.view, idx) ||
			index.PartitionReplayVirtualUniqueRoot(b.view, idx) != nil ||
			index.PartitionReplayDeferredExclusion(b.view, idx)
		if root := index.PartitionReplayVirtualUniqueRoot(b.view, idx); root != nil && !index.PartitionReplayOnlyExclusion(b.view, root) {
			virtualUniqueMembershipReady(b.resolver, b.view, b.graph, dump.Event{OID: oid}, b.view.MustRelation(idx.SQLIndex.Parent), idx)
		}
	}
}

// markProtectedParents marks the partitioned parents of foreign-member index
// replays whose children include a foreign table.
func (b *dumpEventBuilder) markProtectedParents() {
	for _, idx := range b.indexes {
		if !dumpForeignIndexReplay(idx) {
			continue
		}
		parent := b.view.MustRelation(idx.SQLIndex.Parent)
		if parent.Partition != nil {
			for _, child := range parent.Partition.Children {
				if b.view.MustRelation(child).RelationKind == catalog.ForeignRelation {
					b.sets.protected[parent.Address()] = true
				}
			}
		}
	}
}

// protectedBackingEdges chains the ordinary index declarations of protected
// parents and the automatic backings of their attached children, and orders
// equivalent detached indexes after those backings.
func (b *dumpEventBuilder) protectedBackingEdges() error {
	for address := range b.sets.protected {
		parent := b.view.MustRelation(address)
		parents := index.PartitionIndexDeclarationOrder(b.view, parent)
		var previous dump.Event
		for _, idx := range parents {
			if dumpOrdinaryIndexReplay(idx) {
				event := dump.Event{OID: idx.Address().ObjectID}
				if previous != (dump.Event{}) {
					b.graph.Add(event, previous)
				}
				previous = event
			}
		}
		for _, address := range parent.Partition.Children {
			child := b.view.MustRelation(address)
			if child.RelationKind == catalog.ForeignRelation || !DumpNeedsAttach(b.view, child) ||
				!child.Membership.DefaultBound && b.sets.lateTables[parent.Address()] {
				continue
			}
			required := make([]*catalog.Relation, 0, len(parents))
			previous = dump.Event{}
			for _, idx := range parents {
				if !dumpOrdinaryIndexReplay(idx) || !child.Membership.DefaultBound && b.sets.lateIndexes[idx.Address().ObjectID] {
					continue
				}
				backing := index.PartitionDumpIndexBacking(b.view, idx.Address(), child.Address())
				if backing == nil || !backing.SQLIndex.Ready || !backing.SQLIndex.Live {
					return fmt.Errorf("stuntgres: missing automatic replay index backing")
				}
				if err := index.ValidatePartitionIndex(b.view, backing, child); err != nil {
					return err
				}
				event := dump.Event{OID: backing.Address().ObjectID}
				b.sets.autoBackings[event.OID], b.sets.deferredCreators[event.OID] = true, true
				if previous != (dump.Event{}) {
					b.graph.Add(event, previous)
				}
				previous = event
				required = append(required, backing)
			}
			// Actual replay OIDs follow these declarations, not source OIDs:
			// each parent consumes its captured backing before detached rivals.
			for _, candidate := range b.view.Relations() {
				if !dumpOrdinaryIndexReplay(candidate) || candidate.SQLIndex.Parent != child.Address() ||
					!candidate.SQLIndex.Ready || !candidate.SQLIndex.Live || b.sets.autoBackings[candidate.Address().ObjectID] {
					continue
				}
				for _, backing := range required {
					match, err := index.PartitionIndexEquivalent(b.ctx, b.view, child, backing.SQLIndex, candidate.SQLIndex)
					if err != nil {
						return err
					}
					if match {
						b.sets.deferredCreators[candidate.Address().ObjectID] = true
						b.graph.Add(dump.Event{OID: candidate.Address().ObjectID}, previous)
						break
					}
				}
			}
		}
	}
	return nil
}

// lateIndexMembershipEdges orders the late partitioned indexes after the
// memberships of the children they need.
func (b *dumpEventBuilder) lateIndexMembershipEdges() {
	for _, idx := range b.indexes {
		oid := idx.Address().ObjectID
		if !b.sets.lateIndexes[oid] {
			continue
		}
		table := b.view.MustRelation(idx.SQLIndex.Parent)
		// ONLY's gap-before/covered-after policy below owns these edges.
		// Recursive all-memberships-before would create the reverse edge for
		// complete-invalid ONLY roots and immediately close a two-node cycle.
		if table.Partition == nil || index.PartitionReplayOnlyExclusion(b.view, idx) {
			continue
		}
		for _, child := range table.Partition.Children {
			candidate := b.view.MustRelation(child)
			if b.sets.protected[table.Address()] && dumpOrdinaryIndexReplay(idx) &&
				(candidate.RelationKind == catalog.ForeignRelation || candidate.Membership.DefaultBound) {
				continue
			}
			backing := index.PartitionDumpIndexBacking(b.view, idx.Address(), child)
			if idx.SQLIndex.Valid || index.PartitionIndexPreservedInvalid(b.view, idx) || backing == nil || !backing.SQLIndex.Valid {
				b.graph.Add(dump.Event{OID: oid}, b.membershipEvent(candidate))
			}
		}
	}
}

// Standalone partitioned indexes replayed with ONLY are not usable by an
// inline REFERENCES until the explicit attachments make the captured index
// valid. Constraint indexes and automatic backings need no extra SQL event.
func (b *dumpEventBuilder) foreignKeyIndexValidityEdges() {
	var consumers map[ids.ObjectAddress][]dump.Event
	for i := range b.tables {
		child := b.tables[i].Descriptor
		if child.Partition == nil {
			continue
		}
		for _, key := range child.Constraints.ForeignKeys {
			if key.ParentOID != 0 {
				continue
			}
			support := b.view.MustRelation(key.Index)
			if support.SQLIndex.Constraint != nil {
				continue
			}
			if consumers == nil {
				consumers = make(map[ids.ObjectAddress][]dump.Event)
			}
			consumers[key.Index] = append(consumers[key.Index], dump.Event{OID: child.Address().ObjectID})
		}
	}
	if len(consumers) == 0 {
		return
	}
	for _, backing := range b.view.Relations() {
		if backing.SQLIndex == nil {
			continue
		}
		parent := backing.SQLIndex.PartitionParent
		if events := consumers[parent]; len(events) != 0 {
			table := b.view.MustRelation(backing.SQLIndex.Parent)
			if b.explicitIndexAttachment(backing, b.view.MustRelation(parent), table) {
				ready := dump.Event{OID: backing.Address().ObjectID, Phase: dump.IndexAttachment}
				for _, consumer := range events {
					b.graph.Add(consumer, ready)
				}
			}
		}
	}
}

// markLateDeclarations returns the declarations that must follow late
// indexes, delayed memberships or late predecessors.
func (b *dumpEventBuilder) markLateDeclarations() map[ids.OID]bool {
	lateDeclarations := make(map[ids.OID]bool)
	for _, event := range b.declarations {
		lateDeclarations[event.OID] = b.sets.lateIndexes[event.OID] || b.sets.deferredCreators[event.OID]
		if _, exists := b.sets.indexIndices[event.OID]; exists {
			idx := b.view.MustRelation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: event.OID})
			if index.PartitionReplayOnlyExclusion(b.view, idx) {
				lateDeclarations[event.OID] = true
			}
		}
		if descriptor, ok := b.view.Relation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: event.OID}); ok &&
			descriptor.Membership != nil &&
			!DumpNeedsAttach(b.view, descriptor) {
			parent := b.view.MustRelation(descriptor.Membership.Parent)
			// PARTITION OF installs membership during the declaration.
			if len(descriptor.ColumnMeta.Identities) != 0 && DumpNeedsAttach(b.view, parent) {
				b.graph.Add(event, b.membershipEvent(parent))
				lateDeclarations[event.OID] = true
			}
			if freshReplayDelaysMembership(b.view, parent) {
				lateDeclarations[event.OID] = true
			}
			for _, idx := range index.PartitionIndexDeclarationOrder(b.view, parent) {
				if root := index.PartitionReplayVirtualUniqueRoot(b.view, idx); root != nil &&
					index.PartitionReplayOnlyExclusion(b.view, root) &&
					index.PartitionDumpIndexBacking(b.view, idx.Address(), descriptor.Address()) != nil {
					lateDeclarations[event.OID] = true
				}
			}
		}
		for _, predecessor := range b.graph[event] {
			if predecessor.Phase == dump.Declaration {
				lateDeclarations[event.OID] = lateDeclarations[event.OID] || lateDeclarations[predecessor.OID]
			} else if predecessor.Phase == dump.IndexAttachment {
				lateDeclarations[event.OID] = true
			}
		}
	}
	return lateDeclarations
}
