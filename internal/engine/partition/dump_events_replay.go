package partition

import (
	"fmt"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/dump"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/engine/table"
)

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

// replaySourceCollector accumulates the name-ready events and lateness flag
// of one table's rows, checks or defaults in capture order.
type replaySourceCollector struct {
	b       *dumpEventBuilder
	sources []dump.Event
	late    bool
}

func (c *replaySourceCollector) addReady(address ids.ObjectAddress) error {
	event, exists, err := c.b.names.ready(address)
	if err != nil {
		return err
	}
	if exists && !slices.Contains(c.sources, event) {
		c.sources = append(c.sources, event)
	}
	c.late = c.late || event.Phase == dump.Declaration && c.b.names.lateDeclarations[event.OID] ||
		event.Phase == dump.Rename && c.b.names.lateNames[event.OID]
	return nil
}

func (c *replaySourceCollector) addMembershipTree(d *catalog.Relation) {
	event := c.b.membershipEvent(d)
	c.late = c.late || event.Phase == dump.TableAttachment
	if !slices.Contains(c.sources, event) {
		c.sources = append(c.sources, event)
	}
	if d.Partition != nil {
		for _, address := range d.Partition.Children {
			c.addMembershipTree(c.b.view.MustRelation(address))
		}
	}
}

func (c *replaySourceCollector) addExclusionSources(t *table.DumpRelation) (bool, error) {
	override := false
	for _, constraint := range t.Descriptor.Constraints.Exclusion {
		idx := c.b.view.MustRelation(constraint.Index)
		// Scratch creation can mint an ancestor backing after this physical
		// table. Finish that actual origin's terminal naming group before
		// any of its row consumers; table/index allocation order is not a
		// canonical ordering boundary.
		if origin := index.PartitionReplayFreshOrigin(c.b.view, idx); origin != nil {
			end, exists := c.b.names.fresh[origin.Address()]
			if !exists {
				return false, fmt.Errorf("stuntgres: missing fresh exclusion replay terminal name")
			}
			c.sources = append(c.sources, end)
		}
		if root := index.PartitionReplayVirtualUniqueRoot(c.b.view, idx); root != nil && index.PartitionReplayOnlyExclusion(c.b.view, root) {
			c.late = true
			override = true
		}
	}
	return override, nil
}

func (c *replaySourceCollector) addForeignKeyProviders(t *table.DumpRelation) {
	for _, key := range t.Descriptor.Constraints.ForeignKeys {
		// A referenced leaf can have been created after the referencing
		// leaf. Keep these row events out of the early declaration-order
		// chain, then depend on the physical provider rows and membership.
		for _, address := range partitionForeignKeyRowProviders(c.b.view, key) {
			event := dump.Event{OID: address.ObjectID, Phase: dump.Rows}
			if !slices.Contains(c.sources, event) {
				c.sources = append(c.sources, event)
			}
			membership := c.b.membershipEvent(c.b.view.MustRelation(address))
			if membership.Phase == dump.TableAttachment && !slices.Contains(c.sources, membership) {
				c.sources = append(c.sources, membership)
			}
			c.late = true
		}
	}
}

func (c *replaySourceCollector) addChecks(t *table.DumpRelation) error {
	for _, check := range t.Descriptor.Constraints.Check {
		if !check.NotValid {
			continue
		}
		if err := regobj.ClassReplayReferences(c.b.view, check.Expression, c.addReady); err != nil {
			return err
		}
		for _, dependency := range check.Dependencies {
			if err := c.addReady(dependency.Ref.Address); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *replaySourceCollector) addDefaults(t *table.DumpRelation) error {
	for attribute, definition := range t.Defaults {
		if !t.DeferredDefinitions[attribute] {
			continue
		}
		if err := regobj.ClassReplayReferences(c.b.view, definition.Expression, c.addReady); err != nil {
			return err
		}
		for _, dependency := range definition.Dependencies {
			if err := c.addReady(dependency.Address); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *replaySourceCollector) rowAfterMembership(oid ids.OID, target dump.Event) bool {
	clear(c.b.seen)
	after := false
	if target.Phase == dump.TableAttachment {
		after = c.b.graph.DependsOn(dump.Event{OID: oid}, target, c.b.seen)
		for _, source := range c.sources {
			after = after || c.b.graph.DependsOn(source, target, c.b.seen)
		}
	}
	return target.Phase == dump.TableAttachment && after
}

func (c *replaySourceCollector) checkAfterMembership(rowAfter bool, target dump.Event) bool {
	after := rowAfter
	if target.Phase == dump.TableAttachment {
		for _, source := range c.sources {
			after = after || c.b.graph.DependsOn(source, target, c.b.seen)
		}
	}
	return target.Phase == dump.TableAttachment && after
}

// collectReplaySources fills b.sources, per table OID, with the name-ready
// events the table's rows, NOT VALID checks and deferred defaults need, and
// whether each must wait for the table's membership.
func (b *dumpEventBuilder) collectReplaySources(deferDefaults bool) error {
	result := make(map[ids.OID]tableReplay, len(b.tables))
	for i := range b.tables {
		t := &b.tables[i]
		src, err := b.collectTableReplaySources(t, deferDefaults)
		if err != nil {
			return err
		}
		result[t.Descriptor.Address().ObjectID] = src
	}
	b.sources = result
	return nil
}

func (b *dumpEventBuilder) collectTableReplaySources(t *table.DumpRelation, deferDefaults bool) (tableReplay, error) {
	oid := t.Descriptor.Address().ObjectID
	src := tableReplay{table: t, deferred: deferDefaults && len(t.DeferredDefinitions) != 0}
	c := replaySourceCollector{b: b, late: b.names.lateDeclarations[oid]}
	if err := t.RowReplayReferences(b.ctx, b.view, c.addReady); err != nil {
		return tableReplay{}, err
	}
	// Rerouted hash rows can land in any descendant, not just their captured
	// physical leaf. All relevant memberships must precede this row event.
	if target := index.PartitionHashReplayTarget(b.view, t.Descriptor); target != t.Descriptor {
		c.addMembershipTree(target)
	}
	target := b.membershipEvent(t.Descriptor)
	src.rowAfterMembership = c.rowAfterMembership(oid, target)
	if ancestor := freshReplayAncestor(b.view, t.Descriptor); ancestor != nil {
		c.late = true
		src.rowAfterMembership = target.Phase == dump.TableAttachment
		c.sources = append(c.sources, freshCompletion(b.view, ancestor))
	}
	override, err := c.addExclusionSources(t)
	if err != nil {
		return tableReplay{}, err
	}
	if override {
		src.rowAfterMembership = target.Phase == dump.TableAttachment
	}
	c.addForeignKeyProviders(t)
	src.rows, src.lateRows = c.sources, c.late
	c.sources, c.late = nil, src.lateRows
	if err := c.addChecks(t); err != nil {
		return tableReplay{}, err
	}
	src.checks, src.lateChecks = c.sources, c.late
	src.checkAfterMembership = c.checkAfterMembership(src.rowAfterMembership, target)
	c.sources, c.late = nil, b.names.lateDeclarations[oid]
	if deferDefaults {
		if err := c.addDefaults(t); err != nil {
			return tableReplay{}, err
		}
	}
	src.defaults, src.lateDefaults = c.sources, c.late
	return src, nil
}

// chainDefaultsRowsAndChecks chains the deferred defaults, then the early row
// events, then the early NOT VALID check validations, and returns the last
// event of that chain.
func (b *dumpEventBuilder) chainDefaultsRowsAndChecks(ready dump.Event) dump.Event {
	for _, declaration := range b.declarations {
		src, ok := b.sources[declaration.OID]
		if !ok || !src.deferred {
			continue
		}
		event := dump.Event{OID: declaration.OID, Phase: dump.Defaults}
		b.graph[event] = append([]dump.Event{ready, declaration}, src.defaults...)
		if !src.lateDefaults {
			ready = event
		}
	}
	rowTail := ready
	for _, declaration := range b.declarations {
		src, ok := b.sources[declaration.OID]
		if !ok || src.lateRows {
			continue
		}
		event := dump.Event{OID: declaration.OID, Phase: dump.Rows}
		b.graph[event] = append([]dump.Event{rowTail}, src.rows...)
		rowTail = event
	}
	invalidTail := rowTail
	for _, declaration := range b.declarations {
		src, ok := b.sources[declaration.OID]
		if !ok || !src.table.HasInvalidConstraints() || src.lateChecks {
			continue
		}
		event := dump.Event{OID: declaration.OID, Phase: dump.InvalidConstraints}
		b.graph[event] = append([]dump.Event{invalidTail}, src.checks...)
		invalidTail = event
	}
	return invalidTail
}
