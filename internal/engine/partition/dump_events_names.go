package partition

import (
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/dump"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
)

// replayNames is the name-ready schedule of one Dump: which declarations and
// final renames are late, and the terminal rename of each virtual unique root
// and fresh exclusion origin.
type replayNames struct {
	r      dump.Resolver
	view   catalog.Read
	replay *ConstraintReplay
	// ready is the event after which the object at address is reachable by its
	// captured name.
	ready                       func(address ids.ObjectAddress) (dump.Event, bool, error)
	lateDeclarations, lateNames map[ids.OID]bool
	virtual, fresh              map[ids.ObjectAddress]dump.Event
}

// newReplayNames starts the name-ready schedule of one Dump.
func (b *dumpEventBuilder) newReplayNames(replay *ConstraintReplay, lateDeclarations map[ids.OID]bool) replayNames {
	virtual := make(map[ids.ObjectAddress]dump.Event)
	return replayNames{
		r:                b.resolver,
		view:             b.view,
		replay:           replay,
		lateDeclarations: lateDeclarations,
		lateNames:        make(map[ids.OID]bool),
		virtual:          virtual,
		fresh:            make(map[ids.ObjectAddress]dump.Event),
		ready: func(address ids.ObjectAddress) (dump.Event, bool, error) {
			address.SubID = 0
			if _, exists := replay.Temporary[address]; exists {
				idx := b.view.MustRelation(address)
				if root := index.PartitionReplayVirtualUniqueRoot(b.view, idx); root != nil && !index.PartitionReplayOnlyExclusion(b.view, root) {
					return virtual[root.Address()], true, nil
				}
				return dump.Event{OID: address.ObjectID, Phase: dump.Rename}, true, nil
			}
			oid, err := b.resolver.Predecessor(b.view, address, ids.ObjectAddress{})
			return dump.Event{OID: oid}, oid != 0, err
		},
	}
}

// chainEarlyDeclarations chains the early non-operator declarations and
// returns the last of them (zero when there is none).
//
// Retain the existing nonoperator definition chain. Operator declarations
// interleave through real prerequisites: chaining an unrelated type after
// an operator could make it wait for links whose endpoint needs that type.
func (b *dumpEventBuilder) chainEarlyDeclarations(lateDeclarations map[ids.OID]bool) dump.Event {
	var earlyTail dump.Event
	for _, event := range b.declarations {
		if event.Phase != dump.Declaration {
			continue
		}
		if _, operator := b.view.Operator(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: event.OID}); operator {
			continue
		}
		if lateDeclarations[event.OID] {
			continue
		}
		if earlyTail != (dump.Event{}) {
			b.graph.Add(event, earlyTail)
		}
		earlyTail = event
	}
	return earlyTail
}

// chainRenames schedules the final renames of the constraint replay after the
// early declarations, in captured order, marks the late names and returns the
// last early rename.
func (b *dumpEventBuilder) chainRenames(
	renameOrder []*catalog.Relation,
	earlyTail dump.Event,
) (dump.Event, error) {
	r, view := b.names.r, b.names.view
	ready := earlyTail
	for _, idx := range renameOrder {
		provider, err := r.Predecessor(view, idx.Address(), ids.ObjectAddress{})
		if err != nil {
			return dump.Event{}, err
		}
		event := dump.Event{OID: idx.Address().ObjectID, Phase: dump.Rename}
		creator := constraintCreator(r, view, idx)
		b.graph[event] = []dump.Event{earlyTail, creator}
		b.names.lateNames[idx.Address().ObjectID] = b.names.lateDeclarations[provider] || creator.Phase != dump.Declaration
		if origin := index.PartitionReplayFreshOrigin(view, idx); origin != nil {
			if previous := b.names.fresh[origin.Address()]; previous != (dump.Event{}) {
				b.graph.Add(event, previous)
			}
			b.names.fresh[origin.Address()] = event
		}
		if root := index.PartitionReplayVirtualUniqueRoot(view, idx); root != nil && !index.PartitionReplayOnlyExclusion(view, root) {
			// A definition creates the whole local tree. Complete its terminal
			// names in captured logical order before any original-name consumer,
			// independent of reminted root/leaf allocation order.
			if previous := b.names.virtual[root.Address()]; previous != (dump.Event{}) {
				b.graph.Add(event, previous)
			}
			b.names.virtual[root.Address()] = event
		}
		if root := index.PartitionReplayVirtualUniqueRoot(view, idx); root != nil && index.PartitionReplayOnlyExclusion(view, root) {
			b.names.lateNames[idx.Address().ObjectID] = true
		}
		if b.names.lateNames[idx.Address().ObjectID] {
			// Late definitions still bind the captured private spelling. Keep
			// that spelling alive through their declarations, then rename before
			// original-name row/default replay consumers.
			for _, declaration := range b.declarations {
				if declaration.OID == provider || !b.names.lateDeclarations[declaration.OID] {
					continue
				}
				clear(b.seen)
				if b.graph.DependsOn(declaration, dump.Event{OID: provider}, b.seen) {
					b.graph.Add(event, declaration)
				}
			}
		}
		if !b.names.lateNames[idx.Address().ObjectID] {
			b.graph.Add(event, ready)
			ready = event
		}
	}
	return ready, nil
}

// localNameEdges orders independent equivalent local declarations after the
// early names, and the terminal name of an adopted local virtual origin after
// its naming subtree.
func (b *dumpEventBuilder) localNameEdges(renameOrder []*catalog.Relation, ready dump.Event) {
	view := b.names.view
	// Independent equivalent locals cannot participate in inline construction.
	// Keep their separate declarations after the existing early definitions and
	// names, not interleaved with them by newly minted backing OIDs.
	for _, idx := range b.indexes {
		if index.PartitionReplayDeferredExclusion(view, idx) {
			b.graph.Add(dump.Event{OID: idx.Address().ObjectID}, ready)
		}
	}
	// A later recursive ancestor adopts an already declared local virtual
	// origin. Its terminal name follows that origin's completed naming subtree,
	// not whichever reminted index OID wins the scheduler tie. Early physical
	// provider names remain before their table ATTACH as required above.
	for _, idx := range renameOrder {
		end, exists := b.names.virtual[idx.Address()]
		if !exists || idx.SQLIndex.PartitionParent == (ids.ObjectAddress{}) {
			continue
		}
		c := index.ExclusionDefinition(view.MustRelation(idx.SQLIndex.Parent), idx)
		if c == nil || !c.NoInherit {
			continue
		}
		parent := view.MustRelation(idx.SQLIndex.PartitionParent)
		root := index.PartitionReplayVirtualUniqueRoot(view, parent)
		if root != nil && !index.PartitionReplayOnlyExclusion(view, root) {
			b.graph.Add(dump.Event{OID: root.Address().ObjectID, Phase: dump.Rename}, end)
		}
	}
}

// onlyTableNameEdges renames the late names of tables with fresh or
// ONLY-exclusion origins in captured order, after their creators and before
// their rows.
//
// Captured attachment history can mint inherited indexes after independent
// local trees, whereas replay creates them inline. OID priority therefore
// cannot order their terminal names. Finish the affected creation events,
// then rename in captured logical order, including coexisting local trees.
func (b *dumpEventBuilder) onlyTableNameEdges(renameOrder []*catalog.Relation) {
	r, view := b.names.r, b.names.view
	onlyTables := make(map[ids.ObjectAddress]bool)
	for _, idx := range renameOrder {
		if index.PartitionReplayFreshOrigin(view, idx) != nil {
			onlyTables[idx.SQLIndex.Parent] = true
		}
		if root := index.PartitionReplayVirtualUniqueRoot(view, idx); root != nil && index.PartitionReplayOnlyExclusion(view, root) {
			onlyTables[idx.SQLIndex.Parent] = true
		}
	}
	var renames []dump.Event
	var creators []dump.Event
	for _, index := range renameOrder {
		if !onlyTables[index.SQLIndex.Parent] || !b.names.lateNames[index.Address().ObjectID] {
			continue
		}
		renames = append(renames, dump.Event{OID: index.Address().ObjectID, Phase: dump.Rename})
		creator := constraintCreator(r, view, index)
		if !slices.Contains(creators, creator) {
			creators = append(creators, creator)
		}
	}
	for i, event := range renames {
		for _, creator := range creators {
			b.graph.Add(event, creator)
		}
		if i != 0 {
			b.graph.Add(event, renames[i-1])
		}
	}
	for _, index := range renameOrder {
		if !onlyTables[index.SQLIndex.Parent] {
			continue
		}
		rows := dump.Event{OID: index.SQLIndex.Parent.ObjectID, Phase: dump.Rows}
		name := dump.Event{OID: index.Address().ObjectID, Phase: dump.Rename}
		clear(b.seen)
		if !b.graph.DependsOn(name, rows, b.seen) {
			b.graph.Add(rows, name)
		}
	}
}
