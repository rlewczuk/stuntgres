package partition

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/dump"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
)

// membershipEvent is the event that makes table a member of its partitioned
// parent: its attachment, or its declaration.
func (b *dumpEventBuilder) membershipEvent(table *catalog.Relation) dump.Event {
	if DumpNeedsAttach(b.view, table) {
		return dump.Event{OID: table.Address().ObjectID, Phase: dump.TableAttachment}
	}
	return dump.Event{OID: table.Address().ObjectID}
}

// foreignMembershipEdges orders the membership of foreign partitions in the
// same graph as ordinary members.
//
// Foreign members participate in the same membership/completion graph,
// without physical row or validation events. Their complete logical
// definition is installed by CREATE FOREIGN TABLE and its following SQL.
func (b *dumpEventBuilder) foreignMembershipEdges() {
	for _, declaration := range b.declarations {
		d, ok := b.view.Relation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: declaration.OID})
		if !ok || d.RelationKind != catalog.ForeignRelation || d.Membership == nil {
			continue
		}
		event := b.membershipEvent(d)
		if event.Phase == dump.TableAttachment {
			b.graph[event] = []dump.Event{declaration, {OID: d.Membership.Parent.ObjectID}}
			b.graph[dump.Event{OID: declaration.OID, Phase: dump.TableCompletion}] = []dump.Event{event}
		}
		b.attachmentTopology(event, d, true)
	}
}

// attachmentEdges initializes the provisional membership dependencies.
func (b *dumpEventBuilder) attachmentEdges() {
	for _, t := range b.tables {
		d := t.Descriptor
		event := b.membershipEvent(d)
		if event.Phase != dump.TableAttachment {
			continue
		}
		b.graph[event] = []dump.Event{{OID: d.Address().ObjectID}, {OID: d.Membership.Parent.ObjectID}}
		b.attachmentTopology(event, d, false)
	}
}

// ATTACH inherits identity only on the immediate member. Rebuild plain
// children first and delay inheriting children until the branch is attached.
// Both the provisional graph and the final row-aware graph need these edges.
func (b *dumpEventBuilder) attachmentTopology(event dump.Event, d *catalog.Relation, final bool) {
	parent := b.view.MustRelation(d.Membership.Parent)
	if len(d.ColumnMeta.Identities) != 0 {
		b.graph.Add(event, b.membershipEvent(parent))
	}
	if d.Partition != nil {
		if final && len(d.ColumnMeta.Identities) == 0 && !replayTopologyReady(b.view, d) {
			b.graph.Add(event, dump.Event{OID: event.OID, Phase: dump.TableCompletion})
		} else {
			for _, address := range d.Partition.Children {
				child := b.view.MustRelation(address)
				if len(child.ColumnMeta.Identities) == 0 {
					b.graph.Add(event, b.membershipEvent(child))
				}
			}
		}
	}
	if d.Membership.DefaultBound {
		for _, address := range parent.Partition.Children {
			child := b.view.MustRelation(address)
			if address != d.Address() && !dumpDefaultBefore(b.view, d, child) {
				b.graph.Add(event, b.membershipEvent(child))
			}
		}
	}
}

// indexAttachmentEdges orders table completion after its indexes and
// schedules the explicit attachment of captured partition index backings.
func (b *dumpEventBuilder) indexAttachmentEdges() error {
	for _, idx := range b.indexes {
		table := b.view.MustRelation(idx.SQLIndex.Parent)
		b.graph.Add(dump.Event{OID: table.Address().ObjectID, Phase: dump.TableCompletion}, dump.Event{OID: idx.Address().ObjectID})
	}
	for _, idx := range b.view.Relations() {
		if idx.SQLIndex == nil || idx.SQLIndex.PartitionParent == (ids.ObjectAddress{}) {
			continue
		}
		parent := b.view.MustRelation(idx.SQLIndex.PartitionParent)
		table := b.view.MustRelation(idx.SQLIndex.Parent)
		if !b.explicitIndexAttachment(idx, parent, table) {
			continue // Ordinary ATTACH links this captured backing itself.
		}
		event := dump.Event{OID: idx.Address().ObjectID, Phase: dump.IndexAttachment}
		b.sets.explicitAttachments[idx.Address().ObjectID] = true
		b.graph[event] = []dump.Event{b.membershipEvent(table)}
		for _, address := range []ids.ObjectAddress{idx.Address(), parent.Address()} {
			source, exists, err := b.names.ready(address)
			if err != nil {
				return err
			}
			if exists {
				b.graph.Add(event, source)
			}
		}
		if table.Partition != nil {
			b.graph.Add(event, dump.Event{OID: table.Address().ObjectID, Phase: dump.TableCompletion})
		}
		b.graph.Add(dump.Event{OID: parent.SQLIndex.Parent.ObjectID, Phase: dump.TableCompletion}, event)
	}
	return nil
}

func (b *dumpEventBuilder) explicitIndexAttachment(idx, parent, table *catalog.Relation) bool {
	return index.PartitionReplayExplicitExclusion(b.view, idx) ||
		!b.sets.autoBackings[idx.Address().ObjectID] && parent.SQLIndex.Constraint == nil &&
			(!DumpNeedsAttach(b.view, table) || b.sets.lateIndexes[parent.Address().ObjectID])
}

// foreignBackingEdges reconstructs ordinary backings before foreign
// membership can inhibit validity.
func (b *dumpEventBuilder) foreignBackingEdges() error {
	for _, idx := range b.indexes {
		oid := idx.Address().ObjectID
		if !b.sets.protected[idx.SQLIndex.Parent] || !dumpOrdinaryIndexReplay(idx) {
			continue
		}
		parent := b.view.MustRelation(idx.SQLIndex.Parent)
		if parent.Partition == nil {
			continue
		}
		for _, address := range parent.Partition.Children {
			foreign := b.view.MustRelation(address)
			if foreign.RelationKind != catalog.ForeignRelation {
				continue
			}
			event := b.membershipEvent(foreign)
			b.graph.Add(event, dump.Event{OID: oid})
			for _, child := range parent.Partition.Children {
				table := b.view.MustRelation(child)
				if table.RelationKind == catalog.ForeignRelation {
					continue
				}
				backing := index.PartitionDumpIndexBacking(b.view, idx.Address(), child)
				if backing == nil || !backing.SQLIndex.Valid {
					return fmt.Errorf("stuntgres: missing foreign replay index backing")
				}
				if err := index.ValidatePartitionIndex(b.view, backing, table); err != nil {
					return err
				}
				dependency := dump.Event{OID: backing.Address().ObjectID, Phase: dump.IndexAttachment}
				if b.sets.autoBackings[backing.Address().ObjectID] {
					// When membership must follow the foreign member, capture the
					// backing first and let ATTACH adopt it later.
					if table.Membership.DefaultBound || dumpIdentityBefore(foreign, table) {
						dependency = dump.Event{OID: backing.Address().ObjectID}
						// An identity branch must attach before its inheriting children.
						if table.Partition != nil && len(table.ColumnMeta.Identities) == 0 {
							b.graph.Add(b.membershipEvent(table), dump.Event{OID: table.Address().ObjectID, Phase: dump.TableCompletion})
						}
					} else {
						dependency = b.membershipEvent(table)
					}
				} else if !b.sets.explicitAttachments[backing.Address().ObjectID] {
					return fmt.Errorf("stuntgres: missing foreign replay index attachment")
				}
				b.graph.Add(event, dependency)
			}
		}
	}
	return nil
}

// onlyTopologyEdges applies ONLY topology edges after membership events have
// their final predecessors; earlier attachment graph initialization is
// provisional.
func (b *dumpEventBuilder) onlyTopologyEdges() {
	for _, idx := range b.indexes {
		if !index.PartitionReplayOnlyExclusion(b.view, idx) {
			continue
		}
		table := b.view.MustRelation(idx.SQLIndex.Parent)
		for _, address := range table.Partition.Children {
			child := b.membershipEvent(b.view.MustRelation(address))
			declaration := dump.Event{OID: idx.Address().ObjectID}
			backing := index.PartitionDumpIndexBacking(b.view, idx.Address(), address)
			if backing == nil || index.PartitionReplayExplicitExclusion(b.view, backing) {
				b.graph.Add(declaration, child)
			} else {
				b.graph.Add(child, declaration)
			}
		}
	}
}
