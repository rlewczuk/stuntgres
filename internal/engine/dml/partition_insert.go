package dml

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/fdw"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// validatePartitionInsert routes row to its leaf partition, locking a newly
// used leaf, and validates it against the leaf and the target's partition
// constraint, in that order.
func validatePartitionInsert(h Host, b analyze.Binding, row []sqltype.Value, evaluation *exec.Context) (bool, error) {
	state := h.Command().PartitionInsert
	state.NamedRow = row
	if state.Target.Partition != nil {
		if err := validateTargetPartitionConstraint(h, b, row, evaluation); err != nil {
			return false, err
		}
	}
	input, output := h.Environments()
	destination, err := state.Route(evaluation, row, input, output)
	if err != nil {
		return false, err
	}
	ref := state.Catalog.CatalogOwner().Domain.Ref(state.Catalog.Epoch(), destination.Address())
	if state.Groups[destination.Address()] == nil {
		if err := h.AcquirePartitionLock(ref, lock.RowExclusive); err != nil {
			return false, err
		}
	}
	leafBinding := b
	leafBinding.Relation, leafBinding.Ref = destination, ref
	schema := state.Catalog.Get(destination.Namespace()).Name()
	physicalRow := state.RowFor(destination, row)
	result, err := before(h, destination, BeforeRow{Relation: ref, Event: BeforeInsert, New: physicalRow})
	if err != nil || !result.Proceed {
		return false, err
	}
	copy(physicalRow, result.Row)
	if segment := state.Layouts[destination.Address()]; segment != nil {
		for physicalSlot, namedSlot := range segment.Layout {
			row[namedSlot] = physicalRow[physicalSlot]
		}
	} else {
		copy(row, physicalRow)
	}
	if err := validatePhysicalInsertRow(h, leafBinding, &b, schema, physicalRow, evaluation); err != nil {
		return false, err
	}
	if segment := state.Layouts[destination.Address()]; segment != nil {
		for physicalSlot, namedSlot := range segment.Layout {
			row[namedSlot] = physicalRow[physicalSlot]
		}
	} else {
		copy(row, physicalRow)
	}
	// A BEFORE change may invalidate the selected leaf; it must not reroute.
	if err := validateSelectedPartition(h, b, destination, row, evaluation); err != nil {
		return false, err
	}
	if state.Target.Partition == nil {
		if err := validateTargetPartitionConstraint(h, b, row, evaluation); err != nil {
			return false, err
		}
	}
	state.Destination, state.PhysicalRow = destination, physicalRow
	return true, nil
}

// validateSelectedPartition checks a final BEFORE image against the already
// selected leaf and its ancestors. Neither INSERT nor a moved UPDATE reroutes
// a destination trigger's replacement image.
func validateSelectedPartition(h Host, b analyze.Binding, destination *catalog.Relation, row []sqltype.Value, evaluation *exec.Context) error {
	state := h.Command().PartitionInsert
	for child := destination; child.Membership != nil; {
		parent := state.Catalog.MustRelation(child.Membership.Parent)
		accepts, err := partition.Accepts(state.Catalog, parent, child, state.RowFor(parent, row), evaluation)
		if err != nil {
			return err
		}
		if !accepts {
			err := sqlstate.New("23514", fmt.Sprintf("new row for relation %q violates partition constraint", destination.Name()))
			err.Schema, err.Table = state.Catalog.Get(destination.Namespace()).Name(), destination.Name()
			detailBinding := b
			detail, failure := h.RowDetail(&detailBinding, row, detailConstraint)
			if failure != nil {
				return failure
			}
			err.Detail = detail
			return err
		}
		child = parent
	}
	return nil
}

func validateTargetPartitionConstraint(h Host, b analyze.Binding, row []sqltype.Value, evaluation *exec.Context) error {
	state := h.Command().PartitionInsert
	for child := state.Target; child.Membership != nil; {
		parent := state.Catalog.MustRelation(child.Membership.Parent)
		accepts, err := partition.Accepts(state.Catalog, parent, child, state.RowFor(parent, row), evaluation)
		if err != nil {
			return err
		}
		if !accepts {
			err := sqlstate.New("23514", fmt.Sprintf(`new row for relation "%s" violates partition constraint`, state.Target.Name()))
			err.Schema, err.Table = state.Catalog.Get(state.Target.Namespace()).Name(), state.Target.Name()
			// Copy the binding so only this failure path allocates it.
			detailBinding := b
			detail, detailErr := h.RowDetail(&detailBinding, row, detailConstraint)
			if detailErr != nil {
				return detailErr
			}
			err.Detail = detail
			return err
		}
		child = parent
	}
	return nil
}

func checkInsertUniqueRow(ctx context.Context, h Host, ref ids.ObjectRef, candidate *index.WriteCandidate, prefix index.WriteBatch) error {
	command := h.Command()
	if command.PartitionInsert == nil {
		return CheckUniqueRow(ctx, h, ref, candidate, nil, prefix)
	}
	group := command.partitionInsertionGroup(ref)
	binding := group.Unique
	candidate.Values = command.PartitionStoredRow(candidate.Values)
	if command.PartitionInsert.Destination.RelationKind != catalog.ForeignRelation {
		var err error
		binding, err = checkUniqueRowWithBinding(ctx, h, group.Ref, candidate, nil, group.Rows, binding)
		if binding != nil {
			group.Unique = binding
		}
		if err != nil {
			return err
		}
	}
	group.Rows.Append(*candidate)
	return nil
}

// ApplyInsertValidated stages a validated INSERT batch: an unpartitioned
// batch whole, a routed one per leaf group in first-use order. It reports
// the inserted row count.
func ApplyInsertValidated(ctx context.Context, h Host, ref ids.ObjectRef, rows index.WriteBatch) (int, error) {
	command := h.Command()
	if command.PartitionInsert == nil {
		return ApplyInsertBatch(ctx, h, ref, rows)
	}
	if action := command.InsertConflict; action != nil && action.Update != nil {
		return action.Affected, nil
	}
	count := 0
	for _, group := range command.PartitionInsert.Order {
		if len(group.Rows.Values) == 0 {
			continue
		}
		if command.PartitionInsert.Catalog.MustRelation(group.Ref.Address).RelationKind == catalog.ForeignRelation {
			modification, err := partitionForeignModification(ctx, h, group.Ref)
			if err != nil {
				return 0, err
			}
			var accept func([]sqltype.Value) error
			if command.PartitionInsert.AfterInsert || needsTransition(command.PartitionInsert.Target, stored.TriggerInsert) {
				accept = func(actual []sqltype.Value) error {
					if command.PartitionInsert.AfterInsert {
						if err := h.AfterRow(BeforeRow{Relation: group.Ref, Event: BeforeInsert, New: actual}); err != nil {
							return err
						}
					}
					rows := [1][]sqltype.Value{actual}
					return capturePartitionInsert(h, ref, group.Ref, rows[:])
				}
			}
			inserted, err := modification.InsertRows(ctx, h, group.Rows.Values, command.PartitionInsert.AfterInsert, accept)
			if err != nil {
				return 0, err
			}
			count += int(inserted)
			continue
		}
		staged, binding, err := applyValidatedWithBinding(ctx, h, group.Ref, group.Rows, group.Unique)
		if binding != nil {
			group.Unique = binding
		}
		if err != nil {
			return 0, err
		}
		group.Rows = staged
		if err := capturePartitionInsert(h, ref, group.Ref, group.Rows.Values); err != nil {
			return 0, err
		}
		count += len(group.Rows.Values)
	}
	if action := command.InsertConflict; action != nil {
		action.Affected = count
	}
	return count, nil
}

// Capture projects only a demanded logical set; physical ROW hooks have already
// run in the accepted storage window. Routing layouts map leaf slots to target.
func capturePartitionInsert(h Host, named, physical ids.ObjectRef, rows [][]sqltype.Value) error {
	state := h.Command().PartitionInsert
	if named == physical || !needsTransition(state.Target, stored.TriggerInsert) {
		return nil
	}
	binding := analyze.Binding{Ref: named, Relation: state.Target}
	var scratch []sqltype.Value
	segment := state.Layouts[physical.Address]
	if segment != nil {
		scratch = make([]sqltype.Value, len(state.Target.Columns))
	}
	for _, row := range rows {
		projected := row
		if segment != nil {
			projected = scratch
			for physicalSlot, namedSlot := range segment.Layout {
				projected[namedSlot] = row[physicalSlot]
			}
		}
		if err := captureTransition(h, binding, stored.TriggerInsert, nil, projected); err != nil {
			return err
		}
	}
	return nil
}

// Each routed leaf plans and begins its existing modification protocol once.
// The statement's foreign runtime owns settlement, cancellation and rollback.
func partitionForeignModification(ctx context.Context, h Host, ref ids.ObjectRef) (*fdw.Modification, error) {
	command := h.Command()
	if existing := command.ForeignModifications[ref.Address]; existing != nil {
		return existing, nil
	}
	source, err := h.CaptureForeignPartition(ref)
	if err != nil {
		return nil, err
	}
	h.ReleaseReplacementRead()
	if err := source.InitializeHandler(h); err != nil {
		return nil, err
	}
	modification, err := fdw.PlanModification(ctx, source, catalog.ForeignInsert, command.CopyFrom != nil)
	if err != nil {
		return nil, err
	}
	if err := modification.Begin(ctx, h); err != nil {
		return nil, err
	}
	if command.ForeignModifications == nil {
		command.ForeignModifications = make(map[ids.ObjectAddress]*fdw.Modification)
	}
	command.ForeignModifications[ref.Address] = modification
	return modification, nil
}
