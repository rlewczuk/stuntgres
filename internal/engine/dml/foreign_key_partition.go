package dml

import (
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// A partition FK is declared by the root on both sides. A check clone owns
// the physical referencing columns; an action clone owns the physical
// referenced key and index. These statement-local jobs join the two without
// persisting a constraint for every pair of physical leaves.
type partitionForeignKeyJob struct {
	child, parent *catalog.Relation
	leaves        []ForeignKeyJob
}

type foreignKeyProjection struct {
	owner             *catalog.Relation
	definition, local *catalog.ForeignKeyConstraint
}

func foreignKeyDefinition(r *catalog.Relation, oid ids.OID) *catalog.ForeignKeyConstraint {
	for i := range r.Constraints.ForeignKeys {
		f := &r.Constraints.ForeignKeys[i]
		if f.OID == oid {
			return f
		}
	}
	return nil
}

func isPartitionForeignKeyDeclaration(child *catalog.Relation, f catalog.ForeignKeyConstraint) bool {
	return child.Partition != nil && f.ParentOID == 0
}

func partitionForeignKeyProjection(view catalog.Read, job *ForeignKeyJob, modes map[ids.ObjectRef]lock.Mode, writable bool) error {
	owner := job.Child
	outgoing := owner.Partition == nil
	if outgoing {
		if owner.Membership == nil {
			return ids.ErrCatalogReplaced
		}
		var ok bool
		owner, ok = view.Relation(owner.Membership.Parent)
		if !ok {
			return ids.ErrCatalogReplaced
		}
	}
	root := foreignKeyDefinition(owner, job.Definition.ParentOID)
	source := foreignKeyDefinition(job.Child, job.Definition.OID)
	if root == nil || source == nil || owner.Partition == nil {
		return ids.ErrCatalogReplaced
	}
	parent, ok := view.Relation(root.Target)
	if !ok || parent.Partition == nil {
		return ids.ErrCatalogReplaced
	}
	partition := &partitionForeignKeyJob{child: owner, parent: parent}
	job.partition = partition
	lockForeignKeyRelation(view, modes, owner.Address(), lock.RowShare)
	lockForeignKeyRelation(view, modes, parent.Address(), lock.RowShare)
	if outgoing {
		partition.leaves = make([]ForeignKeyJob, 0, len(parent.Partition.Children))
		for _, address := range parent.Partition.Children {
			at := slices.IndexFunc(owner.Constraints.ForeignKeys, func(f catalog.ForeignKeyConstraint) bool {
				return f.ParentOID == root.OID && f.Target == address
			})
			leaf, exists := view.Relation(address)
			if at < 0 || !exists {
				return ids.ErrCatalogReplaced
			}
			f := &owner.Constraints.ForeignKeys[at]
			idx, exists := view.Relation(f.Index)
			if !exists || idx.SQLIndex == nil || idx.SQLIndex.Parent != address || idx.SQLIndex.PartitionParent != root.Index {
				return ids.ErrCatalogReplaced
			}
			physical := job.Definition
			physical.Target, physical.Referenced, physical.Index = f.Target, f.Referenced, f.Index
			partition.leaves = append(partition.leaves, ForeignKeyJob{
				Child: job.Child, Parent: leaf, Index: idx, Definition: physical,
				projection: &foreignKeyProjection{owner: owner, definition: f, local: source},
			})
			lockForeignKeyRelation(view, modes, address, lock.RowShare)
		}
		return nil
	}
	partition.leaves = make([]ForeignKeyJob, 0, len(owner.Partition.Children))
	for _, address := range owner.Partition.Children {
		leaf, exists := view.Relation(address)
		if !exists {
			return ids.ErrCatalogReplaced
		}
		at := slices.IndexFunc(leaf.Constraints.ForeignKeys, func(f catalog.ForeignKeyConstraint) bool {
			return f.ParentOID == root.OID && f.Target == parent.Address()
		})
		if at < 0 {
			return ids.ErrCatalogReplaced
		}
		f := &leaf.Constraints.ForeignKeys[at]
		physical := job.Definition
		physical.Attributes = f.Attributes
		partition.leaves = append(partition.leaves, ForeignKeyJob{
			Child: leaf, Parent: job.Parent, Index: job.Index, Definition: physical,
			projection: &foreignKeyProjection{owner: owner, definition: source, local: f},
		})
		mode := lock.RowShare
		if writable {
			mode = lock.RowExclusive
		}
		lockForeignKeyRelation(view, modes, address, mode)
	}
	return nil
}

func lockForeignKeyRelation(view catalog.Read, modes map[ids.ObjectRef]lock.Mode, address ids.ObjectAddress, mode lock.Mode) {
	ref := view.Domain().Ref(view.Epoch(), address)
	if modes[ref] == 0 || mode == lock.RowExclusive {
		modes[ref] = mode
	}
}

func bindForeignKeyJob(view catalog.Read, job *ForeignKeyJob) (err error) {
	job.Comparisons, err = table.BindForeignKeyComparison(view, job.Child, job.Parent, job.Index, job.Definition)
	if err != nil {
		return err
	}
	if job.partition == nil {
		job.ChildKey = make([]sqltype.Value, len(job.Comparisons))
		return nil
	}
	for i := range job.partition.leaves {
		if err := bindForeignKeyJob(view, &job.partition.leaves[i]); err != nil {
			return err
		}
	}
	return nil
}

// Prune a simple LIST key only when FK equality shares its operator family
// and collation and can match at most one class of partition-key values.
// Otherwise the same logical query visits all admitted referencing leaves.
func partitionCascadeTargets(h FinishHost, view catalog.Read, job *ForeignKeyJob, event ForeignKeyActionTransition) ([]ForeignKeyJob, error) {
	leaves := job.partition.leaves
	if len(leaves) == 0 {
		return leaves, nil
	}
	if job.Child.Partition == nil || job.Child.Partition.Strategy != parser.PartitionList {
		return leaves, nil
	}
	key := job.Child.Partition.Keys[0]
	if key.Derived != nil {
		return leaves, nil
	}
	childSlot := job.Child.IndexForAttribute(key.Attribute)
	for i, comparison := range job.Comparisons {
		if comparison.Child != childSlot {
			continue
		}
		backing := job.Index.SQLIndex.Keys[i]
		parent := index.KeyCollation(job.Parent.Columns[comparison.Parent].Usage, backing)
		if parent.Collation != key.Usage.Collation || backing.Class.FamilyOID() != key.Class.FamilyOID() {
			break
		}
		if parent.Type != key.Usage.Type || backing.Class.InputOID() != key.Class.InputOID() {
			// Mixed-width integers compare exactly without collapsing
			// distinct bounds. Other cross-type comparisons need not:
			// timestamp bounds can coincide after a DST conversion.
			if !partitionCascadeIntegerInput(parent.Type.ID(), backing.Class) ||
				!partitionCascadeIntegerInput(key.Usage.Type.ID(), key.Class) {
				break
			}
		}
		ctx := h.Context()
		value := event.Old.Values[comparison.Parent]
		input, _ := h.Environments()
		selected, err := partition.SelectChildMatching(view, job.Child, func(bound *catalog.PartitionMembership) (bool, error) {
			// Compare against the actual child bound without converting a
			// wide parent key into the narrower partition data type.
			for _, datum := range bound.Values {
				if err := ctx.Err(); err != nil {
					return false, err
				}
				if datum.Value.IsNull() {
					continue
				}
				order, err := comparison.Comparison.Compare(ctx, value, datum.Value, input)
				if err != nil || order == 0 {
					return order == 0, err
				}
			}
			return false, nil
		})
		if err != nil || selected == nil {
			return nil, err
		}
		for at := range leaves {
			if leaves[at].Child.Address() == selected.Address() {
				return leaves[at : at+1], nil
			}
		}
		return nil, ids.ErrCatalogReplaced
	}
	return leaves, nil
}

func partitionCascadeIntegerInput(typ sqltype.ID, class sqltype.IndexClass) bool {
	switch typ {
	case sqltype.Int2, sqltype.Int4, sqltype.Int8:
		return class.InputOID() == uint32(typ)
	}
	return false
}

func checkPartitionForeignKeyParent(h FinishHost, auth Authority, job *ForeignKeyJob, parentRef ids.ObjectRef, event ForeignKeyActionTransition) error {
	h.EnterForeignKeyTrigger()
	defer h.LeaveForeignKeyTrigger()
	// The supporting key covers the partition key. A replacement with the
	// same key stays in this leaf, so the actual leaf index owns the recheck.
	parents, err := h.ForeignKeyRows(parentRef, job.Definition.Index)
	if err != nil {
		return err
	}
	view := auth.Access().Catalog
	input, output := h.Environments()
	for i := range job.partition.leaves {
		physical := &job.partition.leaves[i]
		childRef := view.Domain().Ref(view.Epoch(), physical.Child.Address())
		if err := h.AdmitForeignKeyAction(childRef, physical, false); err != nil {
			return err
		}
		children, err := h.ForeignKeyRows(childRef, ids.ObjectAddress{})
		if err != nil {
			return err
		}
		if err := children.Each(func(child storage.RowVersion) (bool, error) {
			match, err := table.ForeignKeyRowsMatch(h.Context(), physical.Comparisons, child.Values, event.Old.Values, input)
			if err != nil || !match {
				return false, err
			}
			found, err := foreignKeyParentExists(h, parentRef, *physical, &parents, child.Values, false)
			if err != nil || found {
				return false, err
			}
			if err := h.GrantForeignKey(childRef, child, lock.ForKeyShare, children.Storage); err != nil {
				return false, err
			}
			latest, live, err := h.ForeignKeyActionRow(childRef, child, lock.ForKeyShare)
			if err != nil || !live {
				return false, err
			}
			if err := h.PhysicalRowLock(childRef, latest, lock.ForKeyShare); err != nil {
				return false, err
			}
			match, err = table.ForeignKeyRowsMatch(h.Context(), physical.Comparisons, latest.Values, event.Old.Values, input)
			if err != nil || !match {
				return false, err
			}
			diagnosticParent, definition, values := job.Parent, job.Definition, event.Old.Values
			if event.Moved {
				// PostgreSQL queues the logical root UPDATE trigger for a
				// movement, although its old key came from physical storage.
				diagnosticParent = view.MustRelation(job.partition.parent.Address())
				var ok bool
				definition, ok = definition.PartitionParent(view, job.Child)
				if !ok {
					return false, ids.ErrCatalogReplaced
				}
				layout, err := catalog.InheritanceQueryLayout(diagnosticParent, job.Parent)
				if err != nil {
					return false, err
				}
				if layout != nil {
					values = make([]sqltype.Value, len(layout))
					for i, slot := range layout {
						values[i] = event.Old.Values[slot]
					}
				}
			}
			return false, table.ForeignKeyDiagnostic(h.Context(), table.ForeignKeyDiagnosticInput{
				View: auth.Access(), Env: auth, Child: job.Child, Parent: diagnosticParent,
				ForeignKeyConstraint: definition, Values: values, ParentSide: true, Output: output,
			})
		}); err != nil {
			return err
		}
	}
	return nil
}

func foreignKeyWrites(f catalog.ForeignKeyConstraint, direction uint8) bool {
	return direction&1 != 0 && f.DeleteAction >= parser.ForeignKeyCascade || direction&2 != 0 && f.UpdateAction >= parser.ForeignKeyCascade
}
