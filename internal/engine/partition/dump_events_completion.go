package partition

import (
	"stuntgres/internal/engine/dump"
	"stuntgres/internal/engine/index"
)

// completionEdges schedules, per table, its late rows and checks, its
// completion and its membership with every predecessor the membership needs.
func (b *dumpEventBuilder) completionEdges(invalidTail dump.Event) {
	for _, declaration := range b.declarations {
		src, ok := b.sources[declaration.OID]
		if !ok {
			continue
		}
		b.scheduleLateReplayEdges(declaration, src, invalidTail)
		complete := b.scheduleTableCompletion(declaration, src)
		if DumpNeedsAttach(b.view, src.table.Descriptor) {
			b.scheduleAttachedMembership(declaration, src, invalidTail)
		}
		if src.table.Descriptor.Partition != nil {
			for _, child := range src.table.Descriptor.Partition.Children {
				d := b.view.MustRelation(child)
				b.graph.Add(complete, b.membershipEvent(d))
				b.graph.Add(complete, dump.Event{OID: child.ObjectID, Phase: dump.TableCompletion})
			}
		}
	}
}

func (b *dumpEventBuilder) scheduleLateReplayEdges(declaration dump.Event, src tableReplay, invalidTail dump.Event) {
	oid := declaration.OID
	t := src.table
	if src.lateRows {
		event := dump.Event{OID: oid, Phase: dump.Rows}
		b.graph[event] = append([]dump.Event{invalidTail, declaration}, src.rows...)
		if src.rowAfterMembership {
			b.graph.Add(event, b.membershipEvent(t.Descriptor))
		}
	}
	if t.HasInvalidConstraints() && src.lateChecks {
		event := dump.Event{OID: oid, Phase: dump.InvalidConstraints}
		b.graph[event] = append([]dump.Event{{OID: oid, Phase: dump.Rows}, declaration}, src.checks...)
		if src.checkAfterMembership {
			b.graph.Add(event, b.membershipEvent(t.Descriptor))
		}
	}
}

func (b *dumpEventBuilder) scheduleTableCompletion(declaration dump.Event, src tableReplay) dump.Event {
	oid := declaration.OID
	t := src.table
	complete := dump.Event{OID: oid, Phase: dump.TableCompletion}
	b.graph[complete] = []dump.Event{{OID: oid, Phase: dump.Rows}}
	if t.HasInvalidConstraints() {
		b.graph.Add(complete, dump.Event{OID: oid, Phase: dump.InvalidConstraints})
	}
	if src.deferred {
		b.graph.Add(complete, dump.Event{OID: oid, Phase: dump.Defaults})
	}
	return complete
}

func (b *dumpEventBuilder) scheduleAttachedMembership(declaration dump.Event, src tableReplay, invalidTail dump.Event) {
	oid := declaration.OID
	t := src.table
	event := b.membershipEvent(t.Descriptor)
	b.graph[event] = []dump.Event{declaration, invalidTail, {OID: t.Descriptor.Membership.Parent.ObjectID}}
	if !src.rowAfterMembership {
		b.graph.Add(event, dump.Event{OID: oid, Phase: dump.Rows})
	}
	if t.HasInvalidConstraints() && !src.checkAfterMembership {
		b.graph.Add(event, dump.Event{OID: oid, Phase: dump.InvalidConstraints})
	}
	b.attachmentTopology(event, t.Descriptor, true)
	b.scheduleAttachedIndexDependencies(event, src)
	b.scheduleAttachedNameDependencies(event, src)
}

func (b *dumpEventBuilder) scheduleAttachedIndexDependencies(event dump.Event, src tableReplay) {
	view := b.view
	t := src.table
	parent := view.MustRelation(t.Descriptor.Membership.Parent)
	for _, idx := range b.indexes {
		indexOID := idx.Address().ObjectID
		backing := index.PartitionDumpIndexBacking(view, idx.Address(), t.Descriptor.Address())
		before := !b.sets.lateIndexes[indexOID] || backing != nil && b.sets.autoBackings[backing.Address().ObjectID] ||
			!idx.SQLIndex.Valid && !index.PartitionIndexPreservedInvalid(view, idx) && backing != nil && backing.SQLIndex.Valid
		if index.PartitionReplayOnlyExclusion(view, idx) && backing == nil {
			before = false
		}
		if idx.SQLIndex.Parent == t.Descriptor.Address() &&
			!preservedReplayBacking(view, idx) &&
			!index.PartitionPreservedReplayLocal(view, idx) &&
			index.PartitionReplayVirtualUniqueRoot(view, idx) == nil ||
			idx.SQLIndex.Parent == parent.Address() && before {
			b.graph.Add(event, dump.Event{OID: indexOID})
		}
	}
}

func (b *dumpEventBuilder) scheduleAttachedNameDependencies(event dump.Event, src tableReplay) {
	view := b.view
	t := src.table
	for _, constraint := range t.Descriptor.Constraints.Unique {
		idx := view.MustRelation(constraint.Index)
		// This local provider does not exist until after the preserving
		// reattachment. Its terminal name remains a consumer predecessor,
		// but cannot be a prerequisite of the initial table membership.
		if index.PartitionPreservedReplayLocal(view, idx) || index.PartitionReplayVirtualUniqueRoot(view, idx) != nil {
			continue
		}
		if _, exists := b.names.replay.Temporary[constraint.Index]; exists {
			b.graph.Add(event, dump.Event{OID: constraint.Index.ObjectID, Phase: dump.Rename})
		}
	}
	for _, constraint := range t.Descriptor.Constraints.Exclusion {
		idx := view.MustRelation(constraint.Index)
		if !constraint.NoInherit || index.PartitionReplayVirtualUniqueRoot(view, idx) != nil {
			continue
		}
		if _, exists := b.names.replay.Temporary[constraint.Index]; exists {
			b.graph.Add(event, dump.Event{OID: constraint.Index.ObjectID, Phase: dump.Rename})
		}
	}
}
