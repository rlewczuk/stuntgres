package dml

import (
	"context"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// partitionLeafRef is the routed leaf reference of a named target reference.
func partitionLeafRef(named ids.ObjectRef, destination *catalog.Relation) ids.ObjectRef {
	return named.Domain().Ref(named.Epoch, destination.Address())
}

// partitionPhysicalRow maps an owned named-target row into an owned leaf
// physical row using the captured routing layout. It never borrows routing
// scratch as a stored or returned payload.
func partitionPhysicalRow(state *partition.InsertState, destination *catalog.Relation, named []sqltype.Value) []sqltype.Value {
	segment := state.Layouts[destination.Address()]
	if segment == nil || segment.Layout == nil {
		return slices.Clone(named)
	}
	row := make([]sqltype.Value, len(segment.Layout))
	for leafSlot, targetSlot := range segment.Layout {
		row[leafSlot] = named[targetSlot]
	}
	return row
}

// partitionAdmittedRow is partitionPhysicalRow for an owned input row that
// becomes the stored payload unchanged (DO NOTHING probe, RETURNING
// proposal): an identity layout borrows it, as Command.PartitionStoredRow does.
func partitionAdmittedRow(state *partition.InsertState, destination *catalog.Relation, named []sqltype.Value) []sqltype.Value {
	if segment := state.Layouts[destination.Address()]; segment == nil || segment.Layout == nil {
		return named
	}
	return partitionPhysicalRow(state, destination, named)
}

// partitionNamedRow maps an owned leaf physical row into an owned named-target
// row using the captured routing layout.
func partitionNamedRow(state *partition.InsertState, destination *catalog.Relation, physical []sqltype.Value) []sqltype.Value {
	segment := state.Layouts[destination.Address()]
	if segment == nil || segment.Layout == nil {
		return slices.Clone(physical)
	}
	row := make([]sqltype.Value, len(state.Target.Columns))
	for leafSlot, targetSlot := range segment.Layout {
		row[targetSlot] = physical[leafSlot]
	}
	return row
}

// partitionTargetToLeafLayout returns the target-slot to leaf-slot mapping for
// target-layout attribute lists, or nil for an identity layout.
func partitionTargetToLeafLayout(state *partition.InsertState, destination *catalog.Relation) []int {
	segment := state.Layouts[destination.Address()]
	if segment == nil || segment.Layout == nil {
		return nil
	}
	layout := make([]int, len(state.Target.Columns))
	for leafSlot, targetSlot := range segment.Layout {
		layout[targetSlot] = leafSlot
	}
	return layout
}

// validateConflictUpdatePartition rejects an ON CONFLICT DO UPDATE result that
// no longer belongs to the routed leaf, with PostgreSQL's movement diagnostic.
func validateConflictUpdatePartition(h Host, row []sqltype.Value, evaluation *exec.Context) error {
	state := h.Command().PartitionInsert
	destination := state.Destination
	for child := destination; child.Membership != nil; {
		parent := state.Catalog.MustRelation(child.Membership.Parent)
		accepts, err := partition.Accepts(state.Catalog, parent, child, state.RowFor(parent, row), evaluation)
		if err != nil {
			return err
		}
		if !accepts {
			diagnostic := sqlstate.New("0A000", "invalid ON UPDATE specification")
			diagnostic.Detail = "The result tuple would appear in a different partition than the original tuple."
			return diagnostic
		}
		child = parent
	}
	return nil
}

// admitPartitionConflictDoNothing admits one routed row under ON CONFLICT DO
// NOTHING. It probes the leaf binding against the leaf group's accepted prefix,
// appends an admitted physical row to that group, and creates no group for a
// leaf whose rows were all skipped.
func admitPartitionConflictDoNothing(ctx context.Context, h Host, named ids.ObjectRef, candidate *index.WriteCandidate) (bool, error) {
	command := h.Command()
	state := command.PartitionInsert
	destination := state.Destination
	if destination == nil {
		return false, ids.ErrCatalogReplaced
	}
	leaf := partitionLeafRef(named, destination)
	probe := *candidate
	probe.Values = partitionAdmittedRow(state, destination, candidate.Values)
	group := state.Groups[destination.Address()]
	prefix := index.WriteBatch{}
	var binding *index.UniqueWriteBinding
	if group != nil {
		binding = group.Unique
		prefix = group.Rows
	}
	admitted, next, err := admitInsertConflictRow(ctx, h, leaf, &probe, prefix, index.ProbeRuntime, binding)
	if next != nil {
		binding = next
	}
	if group != nil && binding != nil {
		group.Unique = binding
	}
	if err != nil || !admitted {
		return false, err
	}
	candidate.Values = probe.Values
	group = command.partitionInsertionGroup(named)
	if binding != nil {
		group.Unique = binding
	}
	group.Rows.Append(probe)
	return true, nil
}
