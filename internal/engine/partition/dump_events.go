package partition

import (
	"context"
	"fmt"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/dump"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/engine/table"
)

// Delay manual virtual indexes when membership must precede their declarations.
// A valid root must not exist while CREATE TABLE PARTITION OF could synthesize
// a captured child index that the script declares separately. Existing incomplete
// roots also stay absent while ATTACH could consume the wrong physical backing.
func dumpLateIndexTables(view catalog.Read) map[ids.ObjectAddress]bool {
	late := make(map[ids.ObjectAddress]bool)
	for _, idx := range catalog.OfKind[*catalog.Relation](view.Descriptors()) {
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

// Extend the existing declaration graph in place. The same source-priority
// scheduler owns declarations, names, physical data, constraint origins and
// captured membership/index edges; there is no independent topology sorter.
func DumpEvents(
	ctx context.Context,
	r dump.Resolver,
	view catalog.Read,
	graph dump.Graph,
	declarations []dump.Event,
	tables []table.DumpRelation,
	indexIndices map[ids.OID]int,
	replay *ConstraintReplay,
	deferDefaults bool,
) error {
	indexes := dumpIndexRelations(view, indexIndices)
	sets := indexReplaySets{
		indexIndices:        indexIndices,
		lateTables:          dumpLateIndexTables(view),
		protected:           make(map[ids.ObjectAddress]bool),
		lateIndexes:         make(map[ids.OID]bool),
		autoBackings:        make(map[ids.OID]bool),
		deferredCreators:    make(map[ids.OID]bool),
		explicitAttachments: make(map[ids.OID]bool),
	}
	markLateIndexes(r, view, graph, indexes, sets)
	markProtectedParents(view, indexes, sets)
	if err := protectedBackingEdges(ctx, view, graph, sets); err != nil {
		return err
	}
	foreignMembershipEdges(view, graph, declarations)
	attachmentEdges(view, graph, tables)
	lateIndexMembershipEdges(view, graph, indexes, sets)
	foreignKeyIndexValidityEdges(view, graph, tables, sets)
	lateDeclarations := markLateDeclarations(view, graph, declarations, sets)
	earlyTail := chainEarlyDeclarations(view, graph, declarations, lateDeclarations)
	if earlyTail == (dump.Event{}) {
		return nil
	}
	names := newReplayNames(r, view, replay, lateDeclarations)
	renameOrder := replay.FinalRenameOrder()
	seen := make(map[dump.Event]bool)
	ready, err := chainRenames(graph, declarations, renameOrder, earlyTail, names, seen)
	if err != nil {
		return err
	}
	localNameEdges(graph, indexes, renameOrder, ready, names)
	sources, err := collectReplaySources(ctx, graph, tables, names, deferDefaults, seen)
	if err != nil {
		return err
	}
	invalidTail := chainDefaultsRowsAndChecks(graph, declarations, sources, ready)
	completionEdges(graph, declarations, indexes, sets, sources, invalidTail, names)
	if err := indexAttachmentEdges(graph, indexes, sets, names); err != nil {
		return err
	}
	if err := foreignBackingEdges(view, graph, indexes, sets); err != nil {
		return err
	}
	onlyTopologyEdges(view, graph, indexes)
	onlyTableNameEdges(graph, renameOrder, names, seen)
	if err := table.InheritanceRecipeEvents(ctx, view, graph, declarations, tables, names.ready); err != nil {
		return err
	}
	table.RetiredConstraintEvents(view, graph, tables)
	if err := table.InheritedForeignKeyEvents(view, graph, tables, names.ready); err != nil {
		return err
	}
	return ctx.Err()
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

// tableReplay is one captured table's replay sources: the name-ready events
// its rows, NOT VALID checks and deferred defaults need, and whether each
// waits for the table's membership.
type tableReplay struct {
	table                                    *table.DumpRelation
	rows, checks, defaults                   []dump.Event
	lateRows, lateChecks, lateDefaults       bool
	rowAfterMembership, checkAfterMembership bool
	deferred                                 bool // the table has deferred defaults and the Dump defers them
}

// dumpIndexRelations returns the captured indexes' relations.
func dumpIndexRelations(view catalog.Read, indexIndices map[ids.OID]int) []*catalog.Relation {
	indexes := make([]*catalog.Relation, 0, len(indexIndices))
	for oid := range indexIndices {
		indexes = append(indexes, view.MustRelation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: oid}))
	}
	return indexes
}

// membershipEvent is the event that makes table a member of its partitioned
// parent: its attachment, or its declaration.
func membershipEvent(view catalog.Read, table *catalog.Relation) dump.Event {
	if DumpNeedsAttach(view, table) {
		return dump.Event{OID: table.Address().ObjectID, Phase: dump.TableAttachment}
	}
	return dump.Event{OID: table.Address().ObjectID}
}

// markLateIndexes marks the indexes whose declarations must wait for table
// membership and readies the membership of virtual unique roots.
func markLateIndexes(r dump.Resolver, view catalog.Read, graph dump.Graph, indexes []*catalog.Relation, sets indexReplaySets) {
	for _, idx := range indexes {
		oid := idx.Address().ObjectID
		sets.lateIndexes[oid] = idx.SQLIndex.Constraint == nil && sets.lateTables[idx.SQLIndex.Parent] ||
			preservedReplayBacking(view, idx) ||
			index.PartitionPreservedReplayLocal(view, idx) ||
			index.PartitionReplayVirtualUniqueRoot(view, idx) != nil ||
			index.PartitionReplayDeferredExclusion(view, idx)
		if root := index.PartitionReplayVirtualUniqueRoot(view, idx); root != nil && !index.PartitionReplayOnlyExclusion(view, root) {
			virtualUniqueMembershipReady(r, view, graph, dump.Event{OID: oid}, view.MustRelation(idx.SQLIndex.Parent), idx)
		}
	}
}

// markProtectedParents marks the partitioned parents of foreign-member index
// replays whose children include a foreign table.
func markProtectedParents(view catalog.Read, indexes []*catalog.Relation, sets indexReplaySets) {
	for _, idx := range indexes {
		if !dumpForeignIndexReplay(idx) {
			continue
		}
		parent := view.MustRelation(idx.SQLIndex.Parent)
		if parent.Partition != nil {
			for _, child := range parent.Partition.Children {
				if view.MustRelation(child).RelationKind == catalog.ForeignRelation {
					sets.protected[parent.Address()] = true
				}
			}
		}
	}
}

// protectedBackingEdges chains the ordinary index declarations of protected
// parents and the automatic backings of their attached children, and orders
// equivalent detached indexes after those backings.
func protectedBackingEdges(ctx context.Context, view catalog.Read, graph dump.Graph, sets indexReplaySets) error {
	for address := range sets.protected {
		parent := view.MustRelation(address)
		parents := index.PartitionIndexDeclarationOrder(view, parent)
		var previous dump.Event
		for _, idx := range parents {
			if dumpOrdinaryIndexReplay(idx) {
				event := dump.Event{OID: idx.Address().ObjectID}
				if previous != (dump.Event{}) {
					graph.Add(event, previous)
				}
				previous = event
			}
		}
		for _, address := range parent.Partition.Children {
			child := view.MustRelation(address)
			if child.RelationKind == catalog.ForeignRelation || !DumpNeedsAttach(view, child) ||
				!child.Membership.DefaultBound && sets.lateTables[parent.Address()] {
				continue
			}
			required := make([]*catalog.Relation, 0, len(parents))
			previous = dump.Event{}
			for _, idx := range parents {
				if !dumpOrdinaryIndexReplay(idx) || !child.Membership.DefaultBound && sets.lateIndexes[idx.Address().ObjectID] {
					continue
				}
				backing := index.PartitionDumpIndexBacking(view, idx.Address(), child.Address())
				if backing == nil || !backing.SQLIndex.Ready || !backing.SQLIndex.Live {
					return fmt.Errorf("stuntgres: missing automatic replay index backing")
				}
				if err := index.ValidatePartitionIndex(view, backing, child); err != nil {
					return err
				}
				event := dump.Event{OID: backing.Address().ObjectID}
				sets.autoBackings[event.OID], sets.deferredCreators[event.OID] = true, true
				if previous != (dump.Event{}) {
					graph.Add(event, previous)
				}
				previous = event
				required = append(required, backing)
			}
			// Actual replay OIDs follow these declarations, not source OIDs:
			// each parent consumes its captured backing before detached rivals.
			for _, candidate := range catalog.OfKind[*catalog.Relation](view.Descriptors()) {
				if !dumpOrdinaryIndexReplay(candidate) || candidate.SQLIndex.Parent != child.Address() ||
					!candidate.SQLIndex.Ready || !candidate.SQLIndex.Live || sets.autoBackings[candidate.Address().ObjectID] {
					continue
				}
				for _, backing := range required {
					match, err := index.PartitionIndexEquivalent(ctx, view, child, backing.SQLIndex, candidate.SQLIndex)
					if err != nil {
						return err
					}
					if match {
						sets.deferredCreators[candidate.Address().ObjectID] = true
						graph.Add(dump.Event{OID: candidate.Address().ObjectID}, previous)
						break
					}
				}
			}
		}
	}
	return nil
}

// foreignMembershipEdges orders the membership of foreign partitions in the
// same graph as ordinary members.
//
// Foreign members participate in the same membership/completion graph,
// without physical row or validation events. Their complete logical
// definition is installed by CREATE FOREIGN TABLE and its following SQL.
func foreignMembershipEdges(view catalog.Read, graph dump.Graph, declarations []dump.Event) {
	for _, declaration := range declarations {
		d, ok := view.Relation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: declaration.OID})
		if !ok || d.RelationKind != catalog.ForeignRelation || d.Membership == nil {
			continue
		}
		event := membershipEvent(view, d)
		if event.Phase == dump.TableAttachment {
			graph[event] = []dump.Event{declaration, {OID: d.Membership.Parent.ObjectID}}
			graph[dump.Event{OID: declaration.OID, Phase: dump.TableCompletion}] = []dump.Event{event}
		}
		attachmentTopology(view, graph, event, d, true)
	}
}

// attachmentEdges initializes the provisional membership dependencies.
func attachmentEdges(view catalog.Read, graph dump.Graph, tables []table.DumpRelation) {
	for _, t := range tables {
		d := t.Descriptor
		event := membershipEvent(view, d)
		if event.Phase != dump.TableAttachment {
			continue
		}
		graph[event] = []dump.Event{{OID: d.Address().ObjectID}, {OID: d.Membership.Parent.ObjectID}}
		attachmentTopology(view, graph, event, d, false)
	}
}

// ATTACH inherits identity only on the immediate member. Rebuild plain
// children first and delay inheriting children until the branch is attached.
// Both the provisional graph and the final row-aware graph need these edges.
func attachmentTopology(view catalog.Read, graph dump.Graph, event dump.Event, d *catalog.Relation, final bool) {
	parent := view.MustRelation(d.Membership.Parent)
	if len(d.ColumnMeta.Identities) != 0 {
		graph.Add(event, membershipEvent(view, parent))
	}
	if d.Partition != nil {
		if final && len(d.ColumnMeta.Identities) == 0 && !replayTopologyReady(view, d) {
			graph.Add(event, dump.Event{OID: event.OID, Phase: dump.TableCompletion})
		} else {
			for _, address := range d.Partition.Children {
				child := view.MustRelation(address)
				if len(child.ColumnMeta.Identities) == 0 {
					graph.Add(event, membershipEvent(view, child))
				}
			}
		}
	}
	if d.Membership.DefaultBound {
		for _, address := range parent.Partition.Children {
			child := view.MustRelation(address)
			if address != d.Address() && !dumpDefaultBefore(view, d, child) {
				graph.Add(event, membershipEvent(view, child))
			}
		}
	}
}

// lateIndexMembershipEdges orders the late partitioned indexes after the
// memberships of the children they need.
func lateIndexMembershipEdges(view catalog.Read, graph dump.Graph, indexes []*catalog.Relation, sets indexReplaySets) {
	for _, idx := range indexes {
		oid := idx.Address().ObjectID
		if !sets.lateIndexes[oid] {
			continue
		}
		table := view.MustRelation(idx.SQLIndex.Parent)
		// ONLY's gap-before/covered-after policy below owns these edges.
		// Recursive all-memberships-before would create the reverse edge for
		// complete-invalid ONLY roots and immediately close a two-node cycle.
		if table.Partition == nil || index.PartitionReplayOnlyExclusion(view, idx) {
			continue
		}
		for _, child := range table.Partition.Children {
			candidate := view.MustRelation(child)
			if sets.protected[table.Address()] && dumpOrdinaryIndexReplay(idx) &&
				(candidate.RelationKind == catalog.ForeignRelation || candidate.Membership.DefaultBound) {
				continue
			}
			backing := index.PartitionDumpIndexBacking(view, idx.Address(), child)
			if idx.SQLIndex.Valid || index.PartitionIndexPreservedInvalid(view, idx) || backing == nil || !backing.SQLIndex.Valid {
				graph.Add(dump.Event{OID: oid}, membershipEvent(view, candidate))
			}
		}
	}
}

// Standalone partitioned indexes replayed with ONLY are not usable by an
// inline REFERENCES until the explicit attachments make the captured index
// valid. Constraint indexes and automatic backings need no extra SQL event.
func foreignKeyIndexValidityEdges(view catalog.Read, graph dump.Graph, tables []table.DumpRelation, sets indexReplaySets) {
	var consumers map[ids.ObjectAddress][]dump.Event
	for i := range tables {
		child := tables[i].Descriptor
		if child.Partition == nil {
			continue
		}
		for _, key := range child.Constraints.ForeignKeys {
			if key.ParentOID != 0 {
				continue
			}
			support := view.MustRelation(key.Index)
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
	for _, backing := range view.Relations() {
		if backing.SQLIndex == nil {
			continue
		}
		parent := backing.SQLIndex.PartitionParent
		if events := consumers[parent]; len(events) != 0 {
			table := view.MustRelation(backing.SQLIndex.Parent)
			if explicitIndexAttachment(view, backing, view.MustRelation(parent), table, sets) {
				ready := dump.Event{OID: backing.Address().ObjectID, Phase: dump.IndexAttachment}
				for _, consumer := range events {
					graph.Add(consumer, ready)
				}
			}
		}
	}
}

// markLateDeclarations returns the declarations that must follow late
// indexes, delayed memberships or late predecessors.
func markLateDeclarations(view catalog.Read, graph dump.Graph, declarations []dump.Event, sets indexReplaySets) map[ids.OID]bool {
	lateDeclarations := make(map[ids.OID]bool)
	for _, event := range declarations {
		lateDeclarations[event.OID] = sets.lateIndexes[event.OID] || sets.deferredCreators[event.OID]
		if _, exists := sets.indexIndices[event.OID]; exists {
			idx := view.MustRelation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: event.OID})
			if index.PartitionReplayOnlyExclusion(view, idx) {
				lateDeclarations[event.OID] = true
			}
		}
		if descriptor, ok := view.Relation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: event.OID}); ok &&
			descriptor.Membership != nil &&
			!DumpNeedsAttach(view, descriptor) {
			parent := view.MustRelation(descriptor.Membership.Parent)
			// PARTITION OF installs membership during the declaration.
			if len(descriptor.ColumnMeta.Identities) != 0 && DumpNeedsAttach(view, parent) {
				graph.Add(event, membershipEvent(view, parent))
				lateDeclarations[event.OID] = true
			}
			if freshReplayDelaysMembership(view, parent) {
				lateDeclarations[event.OID] = true
			}
			for _, idx := range index.PartitionIndexDeclarationOrder(view, parent) {
				if root := index.PartitionReplayVirtualUniqueRoot(view, idx); root != nil &&
					index.PartitionReplayOnlyExclusion(view, root) &&
					index.PartitionDumpIndexBacking(view, idx.Address(), descriptor.Address()) != nil {
					lateDeclarations[event.OID] = true
				}
			}
		}
		for _, predecessor := range graph[event] {
			if predecessor.Phase == dump.Declaration {
				lateDeclarations[event.OID] = lateDeclarations[event.OID] || lateDeclarations[predecessor.OID]
			} else if predecessor.Phase == dump.IndexAttachment {
				lateDeclarations[event.OID] = true
			}
		}
	}
	return lateDeclarations
}

// chainEarlyDeclarations chains the early non-operator declarations and
// returns the last of them (zero when there is none).
//
// Retain the existing nonoperator definition chain. Operator declarations
// interleave through real prerequisites: chaining an unrelated type after
// an operator could make it wait for links whose endpoint needs that type.
func chainEarlyDeclarations(view catalog.Read, graph dump.Graph, declarations []dump.Event, lateDeclarations map[ids.OID]bool) dump.Event {
	var earlyTail dump.Event
	for _, event := range declarations {
		if event.Phase != dump.Declaration {
			continue
		}
		if _, operator := view.Operator(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: event.OID}); operator {
			continue
		}
		if lateDeclarations[event.OID] {
			continue
		}
		if earlyTail != (dump.Event{}) {
			graph.Add(event, earlyTail)
		}
		earlyTail = event
	}
	return earlyTail
}

// newReplayNames starts the name-ready schedule of one Dump.
func newReplayNames(r dump.Resolver, view catalog.Read, replay *ConstraintReplay, lateDeclarations map[ids.OID]bool) replayNames {
	virtual := make(map[ids.ObjectAddress]dump.Event)
	return replayNames{
		r:                r,
		view:             view,
		replay:           replay,
		lateDeclarations: lateDeclarations,
		lateNames:        make(map[ids.OID]bool),
		virtual:          virtual,
		fresh:            make(map[ids.ObjectAddress]dump.Event),
		ready: func(address ids.ObjectAddress) (dump.Event, bool, error) {
			address.SubID = 0
			if _, exists := replay.Temporary[address]; exists {
				idx := view.MustRelation(address)
				if root := index.PartitionReplayVirtualUniqueRoot(view, idx); root != nil && !index.PartitionReplayOnlyExclusion(view, root) {
					return virtual[root.Address()], true, nil
				}
				return dump.Event{OID: address.ObjectID, Phase: dump.Rename}, true, nil
			}
			oid, err := r.Predecessor(view, address, ids.ObjectAddress{})
			return dump.Event{OID: oid}, oid != 0, err
		},
	}
}

// chainRenames schedules the final renames of the constraint replay after the
// early declarations, in captured order, marks the late names and returns the
// last early rename.
func chainRenames(
	graph dump.Graph,
	declarations []dump.Event,
	renameOrder []*catalog.Relation,
	earlyTail dump.Event,
	names replayNames,
	seen map[dump.Event]bool,
) (dump.Event, error) {
	r, view := names.r, names.view
	ready := earlyTail
	for _, idx := range renameOrder {
		provider, err := r.Predecessor(view, idx.Address(), ids.ObjectAddress{})
		if err != nil {
			return dump.Event{}, err
		}
		event := dump.Event{OID: idx.Address().ObjectID, Phase: dump.Rename}
		creator := constraintCreator(r, view, idx)
		graph[event] = []dump.Event{earlyTail, creator}
		names.lateNames[idx.Address().ObjectID] = names.lateDeclarations[provider] || creator.Phase != dump.Declaration
		if origin := index.PartitionReplayFreshOrigin(view, idx); origin != nil {
			if previous := names.fresh[origin.Address()]; previous != (dump.Event{}) {
				graph.Add(event, previous)
			}
			names.fresh[origin.Address()] = event
		}
		if root := index.PartitionReplayVirtualUniqueRoot(view, idx); root != nil && !index.PartitionReplayOnlyExclusion(view, root) {
			// A definition creates the whole local tree. Complete its terminal
			// names in captured logical order before any original-name consumer,
			// independent of reminted root/leaf allocation order.
			if previous := names.virtual[root.Address()]; previous != (dump.Event{}) {
				graph.Add(event, previous)
			}
			names.virtual[root.Address()] = event
		}
		if root := index.PartitionReplayVirtualUniqueRoot(view, idx); root != nil && index.PartitionReplayOnlyExclusion(view, root) {
			names.lateNames[idx.Address().ObjectID] = true
		}
		if names.lateNames[idx.Address().ObjectID] {
			// Late definitions still bind the captured private spelling. Keep
			// that spelling alive through their declarations, then rename before
			// original-name row/default replay consumers.
			for _, declaration := range declarations {
				if declaration.OID == provider || !names.lateDeclarations[declaration.OID] {
					continue
				}
				clear(seen)
				if graph.DependsOn(declaration, dump.Event{OID: provider}, seen) {
					graph.Add(event, declaration)
				}
			}
		}
		if !names.lateNames[idx.Address().ObjectID] {
			graph.Add(event, ready)
			ready = event
		}
	}
	return ready, nil
}

// localNameEdges orders independent equivalent local declarations after the
// early names, and the terminal name of an adopted local virtual origin after
// its naming subtree.
func localNameEdges(graph dump.Graph, indexes []*catalog.Relation, renameOrder []*catalog.Relation, ready dump.Event, names replayNames) {
	view := names.view
	// Independent equivalent locals cannot participate in inline construction.
	// Keep their separate declarations after the existing early definitions and
	// names, not interleaved with them by newly minted backing OIDs.
	for _, idx := range indexes {
		if index.PartitionReplayDeferredExclusion(view, idx) {
			graph.Add(dump.Event{OID: idx.Address().ObjectID}, ready)
		}
	}
	// A later recursive ancestor adopts an already declared local virtual
	// origin. Its terminal name follows that origin's completed naming subtree,
	// not whichever reminted index OID wins the scheduler tie. Early physical
	// provider names remain before their table ATTACH as required above.
	for _, idx := range renameOrder {
		end, exists := names.virtual[idx.Address()]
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
			graph.Add(dump.Event{OID: root.Address().ObjectID, Phase: dump.Rename}, end)
		}
	}
}

// ForeignKeyReplayRows returns the late row events whose providers' physical
// rows and memberships must be available before replaying a check-side leaf.
func ForeignKeyReplayRows(view catalog.Read, tables []table.DumpRelation) []ids.OID {
	var rows []ids.OID
	for i := range tables {
		d := tables[i].Descriptor
		for _, key := range d.Constraints.ForeignKeys {
			if len(partitionForeignKeyRowProviders(view, key)) != 0 {
				rows = append(rows, d.Address().ObjectID)
				break
			}
		}
	}
	return rows
}

func partitionForeignKeyRowProviders(view catalog.Read, key catalog.ForeignKeyConstraint) []ids.ObjectAddress {
	if key.ParentOID == 0 || key.TriggerOIDs[2] == 0 {
		return nil
	}
	return view.MustRelation(key.Target).Partition.Children
}

// collectReplaySources returns, per table OID, the name-ready events the
// table's rows, NOT VALID checks and deferred defaults need, and whether each
// must wait for the table's membership.
func collectReplaySources(
	ctx context.Context,
	graph dump.Graph,
	tables []table.DumpRelation,
	names replayNames,
	deferDefaults bool,
	seen map[dump.Event]bool,
) (map[ids.OID]tableReplay, error) {
	view, nameReady, lateDeclarations, lateNames := names.view, names.ready, names.lateDeclarations, names.lateNames
	result := make(map[ids.OID]tableReplay, len(tables))
	for i := range tables {
		t := &tables[i]
		oid := t.Descriptor.Address().ObjectID
		src := tableReplay{table: t, deferred: deferDefaults && len(t.DeferredDefinitions) != 0}
		collect := func(destination *[]dump.Event, late *bool) func(ids.ObjectAddress) error {
			return func(address ids.ObjectAddress) error {
				event, exists, err := nameReady(address)
				if err != nil {
					return err
				}
				if exists && !slices.Contains(*destination, event) {
					*destination = append(*destination, event)
				}
				*late = *late || event.Phase == dump.Declaration && lateDeclarations[event.OID] || event.Phase == dump.Rename && lateNames[event.OID]
				return nil
			}
		}
		var sources []dump.Event
		late := lateDeclarations[oid]
		if err := t.RowReplayReferences(ctx, view, collect(&sources, &late)); err != nil {
			return nil, err
		}
		// Rerouted hash rows can land in any descendant, not just their captured
		// physical leaf. All relevant memberships must precede this row event.
		if target := index.PartitionHashReplayTarget(view, t.Descriptor); target != t.Descriptor {
			var requireTree func(*catalog.Relation)
			requireTree = func(d *catalog.Relation) {
				event := membershipEvent(view, d)
				late = late || event.Phase == dump.TableAttachment
				if !slices.Contains(sources, event) {
					sources = append(sources, event)
				}
				if d.Partition != nil {
					for _, address := range d.Partition.Children {
						requireTree(view.MustRelation(address))
					}
				}
			}
			requireTree(target)
		}
		target := membershipEvent(view, t.Descriptor)
		clear(seen)
		after := false
		if target.Phase == dump.TableAttachment {
			after = graph.DependsOn(dump.Event{OID: oid}, target, seen)
			for _, source := range sources {
				after = after || graph.DependsOn(source, target, seen)
			}
		}
		src.rowAfterMembership = target.Phase == dump.TableAttachment && after
		if ancestor := freshReplayAncestor(view, t.Descriptor); ancestor != nil {
			late = true
			src.rowAfterMembership = target.Phase == dump.TableAttachment
			sources = append(sources, freshCompletion(view, ancestor))
		}
		for _, constraint := range t.Descriptor.Constraints.Exclusion {
			idx := view.MustRelation(constraint.Index)
			// Scratch creation can mint an ancestor backing after this physical
			// table. Finish that actual origin's terminal naming group before
			// any of its row consumers; table/index allocation order is not a
			// canonical ordering boundary.
			if origin := index.PartitionReplayFreshOrigin(view, idx); origin != nil {
				end, exists := names.fresh[origin.Address()]
				if !exists {
					return nil, fmt.Errorf("stuntgres: missing fresh exclusion replay terminal name")
				}
				sources = append(sources, end)
			}
			if root := index.PartitionReplayVirtualUniqueRoot(view, idx); root != nil && index.PartitionReplayOnlyExclusion(view, root) {
				late = true
				src.rowAfterMembership = target.Phase == dump.TableAttachment
			}
		}
		for _, key := range t.Descriptor.Constraints.ForeignKeys {
			// A referenced leaf can have been created after the referencing
			// leaf. Keep these row events out of the early declaration-order
			// chain, then depend on the physical provider rows and membership.
			for _, address := range partitionForeignKeyRowProviders(view, key) {
				event := dump.Event{OID: address.ObjectID, Phase: dump.Rows}
				if !slices.Contains(sources, event) {
					sources = append(sources, event)
				}
				membership := membershipEvent(view, view.MustRelation(address))
				if membership.Phase == dump.TableAttachment && !slices.Contains(sources, membership) {
					sources = append(sources, membership)
				}
				late = true
			}
		}
		src.rows, src.lateRows = sources, late
		sources, late = nil, src.lateRows
		for _, check := range t.Descriptor.Constraints.Check {
			if !check.NotValid {
				continue
			}
			add := collect(&sources, &late)
			if err := regobj.ClassReplayReferences(view, check.Expression, add); err != nil {
				return nil, err
			}
			for _, dependency := range check.Dependencies {
				if err := add(dependency.Ref.Address); err != nil {
					return nil, err
				}
			}
		}
		src.checks, src.lateChecks = sources, late
		after = src.rowAfterMembership
		if target.Phase == dump.TableAttachment {
			for _, source := range sources {
				after = after || graph.DependsOn(source, target, seen)
			}
		}
		src.checkAfterMembership = target.Phase == dump.TableAttachment && after
		sources, late = nil, lateDeclarations[oid]
		if deferDefaults {
			for attribute, definition := range t.Defaults {
				if !t.DeferredDefinitions[attribute] {
					continue
				}
				add := collect(&sources, &late)
				if err := regobj.ClassReplayReferences(view, definition.Expression, add); err != nil {
					return nil, err
				}
				for _, dependency := range definition.Dependencies {
					if err := add(dependency.Address); err != nil {
						return nil, err
					}
				}
			}
		}
		src.defaults, src.lateDefaults = sources, late
		result[oid] = src
	}
	return result, nil
}

// chainDefaultsRowsAndChecks chains the deferred defaults, then the early row
// events, then the early NOT VALID check validations, and returns the last
// event of that chain.
func chainDefaultsRowsAndChecks(graph dump.Graph, declarations []dump.Event, sources map[ids.OID]tableReplay, ready dump.Event) dump.Event {
	for _, declaration := range declarations {
		src, ok := sources[declaration.OID]
		if !ok || !src.deferred {
			continue
		}
		event := dump.Event{OID: declaration.OID, Phase: dump.Defaults}
		graph[event] = append([]dump.Event{ready, declaration}, src.defaults...)
		if !src.lateDefaults {
			ready = event
		}
	}
	rowTail := ready
	for _, declaration := range declarations {
		src, ok := sources[declaration.OID]
		if !ok || src.lateRows {
			continue
		}
		event := dump.Event{OID: declaration.OID, Phase: dump.Rows}
		graph[event] = append([]dump.Event{rowTail}, src.rows...)
		rowTail = event
	}
	invalidTail := rowTail
	for _, declaration := range declarations {
		src, ok := sources[declaration.OID]
		if !ok || !src.table.HasInvalidConstraints() || src.lateChecks {
			continue
		}
		event := dump.Event{OID: declaration.OID, Phase: dump.InvalidConstraints}
		graph[event] = append([]dump.Event{invalidTail}, src.checks...)
		invalidTail = event
	}
	return invalidTail
}

// completionEdges schedules, per table, its late rows and checks, its
// completion and its membership with every predecessor the membership needs.
func completionEdges(
	graph dump.Graph,
	declarations []dump.Event,
	indexes []*catalog.Relation,
	sets indexReplaySets,
	sources map[ids.OID]tableReplay,
	invalidTail dump.Event,
	names replayNames,
) {
	view := names.view
	for _, declaration := range declarations {
		oid := declaration.OID
		src, ok := sources[oid]
		if !ok {
			continue
		}
		t := src.table
		if src.lateRows {
			event := dump.Event{OID: oid, Phase: dump.Rows}
			graph[event] = append([]dump.Event{invalidTail, declaration}, src.rows...)
			if src.rowAfterMembership {
				graph.Add(event, membershipEvent(view, t.Descriptor))
			}
		}
		if t.HasInvalidConstraints() && src.lateChecks {
			event := dump.Event{OID: oid, Phase: dump.InvalidConstraints}
			graph[event] = append([]dump.Event{{OID: oid, Phase: dump.Rows}, declaration}, src.checks...)
			if src.checkAfterMembership {
				graph.Add(event, membershipEvent(view, t.Descriptor))
			}
		}
		complete := dump.Event{OID: oid, Phase: dump.TableCompletion}
		graph[complete] = []dump.Event{{OID: oid, Phase: dump.Rows}}
		if t.HasInvalidConstraints() {
			graph.Add(complete, dump.Event{OID: oid, Phase: dump.InvalidConstraints})
		}
		if src.deferred {
			graph.Add(complete, dump.Event{OID: oid, Phase: dump.Defaults})
		}
		if DumpNeedsAttach(view, t.Descriptor) {
			event := membershipEvent(view, t.Descriptor)
			graph[event] = []dump.Event{declaration, invalidTail, {OID: t.Descriptor.Membership.Parent.ObjectID}}
			if !src.rowAfterMembership {
				graph.Add(event, dump.Event{OID: oid, Phase: dump.Rows})
			}
			if t.HasInvalidConstraints() && !src.checkAfterMembership {
				graph.Add(event, dump.Event{OID: oid, Phase: dump.InvalidConstraints})
			}
			attachmentTopology(view, graph, event, t.Descriptor, true)
			parent := view.MustRelation(t.Descriptor.Membership.Parent)
			for _, idx := range indexes {
				indexOID := idx.Address().ObjectID
				backing := index.PartitionDumpIndexBacking(view, idx.Address(), t.Descriptor.Address())
				before := !sets.lateIndexes[indexOID] || backing != nil && sets.autoBackings[backing.Address().ObjectID] ||
					!idx.SQLIndex.Valid && !index.PartitionIndexPreservedInvalid(view, idx) && backing != nil && backing.SQLIndex.Valid
				if index.PartitionReplayOnlyExclusion(view, idx) && backing == nil {
					before = false
				}
				if idx.SQLIndex.Parent == t.Descriptor.Address() &&
					!preservedReplayBacking(view, idx) &&
					!index.PartitionPreservedReplayLocal(view, idx) &&
					index.PartitionReplayVirtualUniqueRoot(view, idx) == nil ||
					idx.SQLIndex.Parent == parent.Address() && before {
					graph.Add(event, dump.Event{OID: indexOID})
				}
			}
			for _, constraint := range t.Descriptor.Constraints.Unique {
				idx := view.MustRelation(constraint.Index)
				// This local provider does not exist until after the preserving
				// reattachment. Its terminal name remains a consumer predecessor,
				// but cannot be a prerequisite of the initial table membership.
				if index.PartitionPreservedReplayLocal(view, idx) || index.PartitionReplayVirtualUniqueRoot(view, idx) != nil {
					continue
				}
				if _, exists := names.replay.Temporary[constraint.Index]; exists {
					graph.Add(event, dump.Event{OID: constraint.Index.ObjectID, Phase: dump.Rename})
				}
			}
			for _, constraint := range t.Descriptor.Constraints.Exclusion {
				idx := view.MustRelation(constraint.Index)
				if !constraint.NoInherit || index.PartitionReplayVirtualUniqueRoot(view, idx) != nil {
					continue
				}
				if _, exists := names.replay.Temporary[constraint.Index]; exists {
					graph.Add(event, dump.Event{OID: constraint.Index.ObjectID, Phase: dump.Rename})
				}
			}
		}
		if t.Descriptor.Partition != nil {
			for _, child := range t.Descriptor.Partition.Children {
				d := view.MustRelation(child)
				graph.Add(complete, membershipEvent(view, d))
				graph.Add(complete, dump.Event{OID: child.ObjectID, Phase: dump.TableCompletion})
			}
		}
	}
}

// indexAttachmentEdges orders table completion after its indexes and
// schedules the explicit attachment of captured partition index backings.
func indexAttachmentEdges(graph dump.Graph, indexes []*catalog.Relation, sets indexReplaySets, names replayNames) error {
	view := names.view
	for _, idx := range indexes {
		table := view.MustRelation(idx.SQLIndex.Parent)
		graph.Add(dump.Event{OID: table.Address().ObjectID, Phase: dump.TableCompletion}, dump.Event{OID: idx.Address().ObjectID})
	}
	for _, idx := range catalog.OfKind[*catalog.Relation](view.Descriptors()) {
		if idx.SQLIndex == nil || idx.SQLIndex.PartitionParent == (ids.ObjectAddress{}) {
			continue
		}
		parent := view.MustRelation(idx.SQLIndex.PartitionParent)
		table := view.MustRelation(idx.SQLIndex.Parent)
		if !explicitIndexAttachment(view, idx, parent, table, sets) {
			continue // Ordinary ATTACH links this captured backing itself.
		}
		event := dump.Event{OID: idx.Address().ObjectID, Phase: dump.IndexAttachment}
		sets.explicitAttachments[idx.Address().ObjectID] = true
		graph[event] = []dump.Event{membershipEvent(view, table)}
		for _, address := range []ids.ObjectAddress{idx.Address(), parent.Address()} {
			source, exists, err := names.ready(address)
			if err != nil {
				return err
			}
			if exists {
				graph.Add(event, source)
			}
		}
		if table.Partition != nil {
			graph.Add(event, dump.Event{OID: table.Address().ObjectID, Phase: dump.TableCompletion})
		}
		graph.Add(dump.Event{OID: parent.SQLIndex.Parent.ObjectID, Phase: dump.TableCompletion}, event)
	}
	return nil
}

func explicitIndexAttachment(view catalog.Read, idx, parent, table *catalog.Relation, sets indexReplaySets) bool {
	return index.PartitionReplayExplicitExclusion(view, idx) ||
		!sets.autoBackings[idx.Address().ObjectID] && parent.SQLIndex.Constraint == nil &&
			(!DumpNeedsAttach(view, table) || sets.lateIndexes[parent.Address().ObjectID])
}

// foreignBackingEdges reconstructs ordinary backings before foreign
// membership can inhibit validity.
func foreignBackingEdges(view catalog.Read, graph dump.Graph, indexes []*catalog.Relation, sets indexReplaySets) error {
	for _, idx := range indexes {
		oid := idx.Address().ObjectID
		if !sets.protected[idx.SQLIndex.Parent] || !dumpOrdinaryIndexReplay(idx) {
			continue
		}
		parent := view.MustRelation(idx.SQLIndex.Parent)
		if parent.Partition == nil {
			continue
		}
		for _, address := range parent.Partition.Children {
			foreign := view.MustRelation(address)
			if foreign.RelationKind != catalog.ForeignRelation {
				continue
			}
			event := membershipEvent(view, foreign)
			graph.Add(event, dump.Event{OID: oid})
			for _, child := range parent.Partition.Children {
				table := view.MustRelation(child)
				if table.RelationKind == catalog.ForeignRelation {
					continue
				}
				backing := index.PartitionDumpIndexBacking(view, idx.Address(), child)
				if backing == nil || !backing.SQLIndex.Valid {
					return fmt.Errorf("stuntgres: missing foreign replay index backing")
				}
				if err := index.ValidatePartitionIndex(view, backing, table); err != nil {
					return err
				}
				dependency := dump.Event{OID: backing.Address().ObjectID, Phase: dump.IndexAttachment}
				if sets.autoBackings[backing.Address().ObjectID] {
					// When membership must follow the foreign member, capture the
					// backing first and let ATTACH adopt it later.
					if table.Membership.DefaultBound || dumpIdentityBefore(foreign, table) {
						dependency = dump.Event{OID: backing.Address().ObjectID}
						// An identity branch must attach before its inheriting children.
						if table.Partition != nil && len(table.ColumnMeta.Identities) == 0 {
							graph.Add(membershipEvent(view, table), dump.Event{OID: table.Address().ObjectID, Phase: dump.TableCompletion})
						}
					} else {
						dependency = membershipEvent(view, table)
					}
				} else if !sets.explicitAttachments[backing.Address().ObjectID] {
					return fmt.Errorf("stuntgres: missing foreign replay index attachment")
				}
				graph.Add(event, dependency)
			}
		}
	}
	return nil
}

// onlyTopologyEdges applies ONLY topology edges after membership events have
// their final predecessors; earlier attachment graph initialization is
// provisional.
func onlyTopologyEdges(view catalog.Read, graph dump.Graph, indexes []*catalog.Relation) {
	for _, idx := range indexes {
		if !index.PartitionReplayOnlyExclusion(view, idx) {
			continue
		}
		table := view.MustRelation(idx.SQLIndex.Parent)
		for _, address := range table.Partition.Children {
			child := membershipEvent(view, view.MustRelation(address))
			declaration := dump.Event{OID: idx.Address().ObjectID}
			backing := index.PartitionDumpIndexBacking(view, idx.Address(), address)
			if backing == nil || index.PartitionReplayExplicitExclusion(view, backing) {
				graph.Add(declaration, child)
			} else {
				graph.Add(child, declaration)
			}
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
func onlyTableNameEdges(graph dump.Graph, renameOrder []*catalog.Relation, names replayNames, seen map[dump.Event]bool) {
	r, view := names.r, names.view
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
		if !onlyTables[index.SQLIndex.Parent] || !names.lateNames[index.Address().ObjectID] {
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
			graph.Add(event, creator)
		}
		if i != 0 {
			graph.Add(event, renames[i-1])
		}
	}
	for _, index := range renameOrder {
		if !onlyTables[index.SQLIndex.Parent] {
			continue
		}
		rows := dump.Event{OID: index.SQLIndex.Parent.ObjectID, Phase: dump.Rows}
		name := dump.Event{OID: index.Address().ObjectID, Phase: dump.Rename}
		clear(seen)
		if !graph.DependsOn(name, rows, seen) {
			graph.Add(rows, name)
		}
	}
}
