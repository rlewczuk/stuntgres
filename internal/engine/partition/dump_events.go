package partition

import (
	"context"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/dump"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/table"
)

// dumpEventBuilder holds the shared inputs and replay caches of one DumpEvents
// call; its concern methods mutate the same graph in phase order.
type dumpEventBuilder struct {
	ctx          context.Context
	resolver     dump.Resolver
	view         catalog.Read
	graph        dump.Graph
	declarations []dump.Event
	tables       []table.DumpRelation
	indexIndices map[ids.OID]int
	indexes      []*catalog.Relation
	sets         indexReplaySets
	names        replayNames
	seen         map[dump.Event]bool
	sources      map[ids.OID]tableReplay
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
	b := dumpEventBuilder{
		ctx:          ctx,
		resolver:     r,
		view:         view,
		graph:        graph,
		declarations: declarations,
		tables:       tables,
		indexIndices: indexIndices,
		indexes:      dumpIndexRelations(view, indexIndices),
		sets: indexReplaySets{
			indexIndices:        indexIndices,
			lateTables:          dumpLateIndexTables(view),
			protected:           make(map[ids.ObjectAddress]bool),
			lateIndexes:         make(map[ids.OID]bool),
			autoBackings:        make(map[ids.OID]bool),
			deferredCreators:    make(map[ids.OID]bool),
			explicitAttachments: make(map[ids.OID]bool),
		},
		seen: make(map[dump.Event]bool),
	}
	b.markLateIndexes()
	b.markProtectedParents()
	if err := b.protectedBackingEdges(); err != nil {
		return err
	}
	b.foreignMembershipEdges()
	b.attachmentEdges()
	b.lateIndexMembershipEdges()
	b.foreignKeyIndexValidityEdges()
	lateDeclarations := b.markLateDeclarations()
	earlyTail := b.chainEarlyDeclarations(lateDeclarations)
	if earlyTail == (dump.Event{}) {
		return nil
	}
	b.names = b.newReplayNames(replay, lateDeclarations)
	renameOrder := replay.FinalRenameOrder()
	ready, err := b.chainRenames(renameOrder, earlyTail)
	if err != nil {
		return err
	}
	b.localNameEdges(renameOrder, ready)
	if err := b.collectReplaySources(deferDefaults); err != nil {
		return err
	}
	invalidTail := b.chainDefaultsRowsAndChecks(ready)
	b.completionEdges(invalidTail)
	if err := b.indexAttachmentEdges(); err != nil {
		return err
	}
	if err := b.foreignBackingEdges(); err != nil {
		return err
	}
	b.onlyTopologyEdges()
	b.onlyTableNameEdges(renameOrder)
	if err := table.InheritanceRecipeEvents(ctx, view, graph, declarations, tables, b.names.ready); err != nil {
		return err
	}
	table.RetiredConstraintEvents(view, graph, tables)
	if err := table.InheritedForeignKeyEvents(view, graph, tables, b.names.ready); err != nil {
		return err
	}
	return ctx.Err()
}
