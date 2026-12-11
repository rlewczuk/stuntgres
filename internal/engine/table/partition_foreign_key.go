package table

import (
	"cmp"
	"fmt"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func PartitionForeignKeysUnsupported() error {
	return sqlstate.New("0A000", "foreign keys involving partition hierarchies are unsupported")
}

// ListForeignKeyDeclaration is the bounded CREATE TABLE declaration shape.
func ListForeignKeyDeclaration(raw *parser.ForeignKeyConstraint) bool {
	return len(raw.Columns) > 1 && !raw.Full && !raw.Deferrable && !raw.InitiallyDeferred && !raw.NotValid && !raw.NotEnforced &&
		raw.DeleteAction == parser.ForeignKeyCascade && raw.UpdateAction == parser.ForeignKeyNoAction
}

func listForeignKeyRoot(d *catalog.Relation) bool {
	return d.RelationKind == catalog.PartitionedRelation && d.Membership == nil && d.Partition != nil &&
		d.Partition.Strategy == parser.PartitionList && (d.Inheritance == nil || len(d.Inheritance.Parents) == 0)
}

func listForeignKeyLeaf(view catalog.Read, parent, leaf *catalog.Relation) bool {
	return leaf.RelationKind == catalog.TableRelation && leaf.Partition == nil && leaf.Membership != nil &&
		leaf.Membership.Parent == parent.Address() && leaf.Membership.Strategy == parser.PartitionList && !leaf.Membership.DetachPending &&
		view.MustNamespace(leaf.Namespace()).Temporary == (ids.SessionToken{})
}

// HasPartitionForeignKeys reports whether changing the children of parent
// requires maintaining a partition FK graph.
func HasPartitionForeignKeys(view catalog.Read, parent *catalog.Relation) bool {
	if parent.Partition == nil {
		return false
	}
	return len(parent.Constraints.ForeignKeys) != 0 || view.HasIncomingForeignKeyActionOwners(parent.Address())
}

// StageExistingForeignKeyPartitions creates the working subsidiaries of a
// staged logical declaration. Restore calls it after reserving every local FK
// name because it replays the final topology rather than its creation history.
func StageExistingForeignKeyPartitions(h Host, owner *catalog.Relation, root catalog.ForeignKeyConstraint) error {
	view := h.StageRead()
	target, ok := view.Relation(root.Target)
	if !ok {
		return ids.ErrCatalogReplaced
	}
	captureForeignKeyInput(h, root.Target)
	captureForeignKeyInput(h, root.Index)
	if err := stageExistingForeignKeyActions(h, view, owner, target, root); err != nil {
		return err
	}
	for _, address := range owner.Partition.Children {
		leaf, exists := view.Relation(address)
		if !exists || !listForeignKeyLeaf(view, owner, leaf) {
			return PartitionForeignKeysUnsupported()
		}
		copy := *leaf
		clone, err := stagePartitionCheckForeignKey(h, view, owner, leaf, root)
		if err != nil {
			return err
		}
		copy.Constraints.ForeignKeys = slices.Concat(leaf.Constraints.ForeignKeys, []catalog.ForeignKeyConstraint{clone})
		captureForeignKeyInput(h, leaf.Address())
		if err := index.StagePartitionDescriptor(h.DescriptorStage(), &copy); err != nil {
			return err
		}
	}
	return nil
}

// Initial action clones follow canonical LIST descriptor order: the first
// occurrence of each partition among its sorted non-NULL datums, then a
// NULL-only partition, then DEFAULT. Later additions take the next free name;
// this projection never changes the stored topology or existing clone names.
func stageExistingForeignKeyActions(h Host, view catalog.Read, owner, target *catalog.Relation, root catalog.ForeignKeyConstraint) error {
	type entry struct {
		leaf    *catalog.Relation
		minimum *sqltype.Value
		rank    int
	}
	var scratch [8]entry
	leaves := scratch[:0]
	children := target.Partition.Children
	if len(children) > len(scratch) {
		leaves = make([]entry, 0, len(children))
	}
	ctx := h.Context()
	order := &target.Partition.Keys[0].Comparison
	// Use the captured native comparator on admitted catalog datums; no
	// bound expressions are executed by this metadata ordering.
	var input sqltype.InputEnvironment
	for _, address := range children {
		if err := ctx.Err(); err != nil {
			return err
		}
		leaf, exists := view.Relation(address)
		if !exists || !listForeignKeyLeaf(view, target, leaf) {
			return PartitionForeignKeysUnsupported()
		}
		next := entry{leaf: leaf}
		switch {
		case len(children) == 1:
			// Nothing to order.
		case leaf.Membership.DefaultBound:
			next.rank = 2
		default:
			for i := range leaf.Membership.Values {
				value := &leaf.Membership.Values[i].Value
				if value.IsNull() {
					continue
				}
				if next.minimum == nil {
					next.minimum = value
					continue
				}
				n, err := order.Compare(ctx, *value, *next.minimum, input)
				if err != nil {
					return err
				}
				if n < 0 {
					next.minimum = value
				}
			}
			if next.minimum == nil {
				next.rank = 1
			}
		}
		leaves = append(leaves, next)
	}
	var sortErr error
	slices.SortFunc(leaves, func(a, b entry) int {
		if a.rank != b.rank || a.rank != 0 || sortErr != nil {
			return cmp.Compare(a.rank, b.rank)
		}
		var n int
		n, sortErr = order.Compare(ctx, *a.minimum, *b.minimum, input)
		return n
	})
	if sortErr != nil {
		return sortErr
	}
	for _, next := range leaves {
		clone, err := stagePartitionActionForeignKey(h, view, owner, target, next.leaf, root)
		if err != nil {
			return err
		}
		owner.Constraints.ForeignKeys = append(owner.Constraints.ForeignKeys, clone)
	}
	return nil
}

// StagePartitionForeignKeyChild clones the two sides independently after the
// new partition's physical backing indexes have been staged.
func StagePartitionForeignKeyChild(h Host, parent *catalog.Relation, address ids.ObjectAddress) error {
	if !listForeignKeyRoot(parent) {
		return nil
	}
	view := h.StageRead()
	leaf := view.MustRelation(address)
	// Other CREATE paths remain supported on hierarchies with no FK.
	if !listForeignKeyLeaf(view, parent, leaf) {
		if HasPartitionForeignKeys(view, parent) {
			return PartitionForeignKeysUnsupported()
		}
		return nil
	}
	var checked *catalog.Relation
	for _, root := range parent.Constraints.ForeignKeys {
		if root.ParentOID != 0 {
			continue
		}
		if checked == nil {
			copy := *leaf
			copy.Constraints.ForeignKeys = slices.Clone(leaf.Constraints.ForeignKeys)
			checked = &copy
		}
		clone, err := stagePartitionCheckForeignKey(h, view, parent, checked, root)
		if err != nil {
			return err
		}
		checked.Constraints.ForeignKeys = append(checked.Constraints.ForeignKeys, clone)
	}
	if checked != nil {
		if err := index.StagePartitionDescriptor(h.DescriptorStage(), checked); err != nil {
			return err
		}
	}
	for _, owner := range view.IncomingForeignKeyActionOwners(parent.Address()) {
		var changed *catalog.Relation
		for _, root := range owner.Constraints.ForeignKeys {
			if root.ParentOID != 0 || root.Target != parent.Address() {
				continue
			}
			if changed == nil {
				if owner.Revision() == ids.DefinitionRevision(^uint64(0)) {
					return fmt.Errorf("stuntgres: definition revision exhausted")
				}
				copy := *owner
				copy.ObjectRevision++
				copy.Constraints.ForeignKeys = slices.Clone(owner.Constraints.ForeignKeys)
				changed = &copy
			}
			clone, err := stagePartitionActionForeignKey(h, view, changed, parent, leaf, root)
			if err != nil {
				return err
			}
			changed.Constraints.ForeignKeys = append(changed.Constraints.ForeignKeys, clone)
		}
		if changed != nil {
			captureForeignKeyInput(h, owner.Address())
			if err := index.StagePartitionDescriptor(h.DescriptorStage(), changed); err != nil {
				return err
			}
		}
	}
	return nil
}

func stagePartitionActionForeignKey(h Host, view catalog.Read, owner, target, leaf *catalog.Relation, root catalog.ForeignKeyConstraint) (catalog.ForeignKeyConstraint, error) {
	clone := root
	clone.Target = leaf.Address()
	attrs, err := mapPartitionForeignKeyAttributes(target, leaf, root.Referenced)
	if err != nil {
		return clone, err
	}
	clone.Referenced = attrs
	backing := index.PartitionDumpIndexBacking(view, root.Index, leaf.Address())
	if backing == nil {
		return clone, fmt.Errorf("stuntgres: missing partition foreign-key backing index")
	}
	clone.Index = backing.Address()
	captureForeignKeyInput(h, clone.Index)
	return stagePartitionForeignKeyClone(h, view, owner, leaf, backing, clone, 0, 2)
}

func stagePartitionCheckForeignKey(h Host, view catalog.Read, parent, leaf *catalog.Relation, root catalog.ForeignKeyConstraint) (catalog.ForeignKeyConstraint, error) {
	clone := root
	attrs, err := mapPartitionForeignKeyAttributes(parent, leaf, root.Attributes)
	if err != nil {
		return clone, err
	}
	clone.Attributes = attrs
	target, ok := view.Relation(root.Target)
	if !ok {
		return clone, ids.ErrCatalogReplaced
	}
	backing, ok := view.Relation(root.Index)
	if !ok {
		return clone, ids.ErrCatalogReplaced
	}
	captureForeignKeyInput(h, clone.Target)
	captureForeignKeyInput(h, clone.Index)
	return stagePartitionForeignKeyClone(h, view, leaf, target, backing, clone, 2, 4)
}

func stagePartitionForeignKeyClone(h Host, view catalog.Read, owner, target, backing *catalog.Relation, clone catalog.ForeignKeyConstraint, first, end int) (catalog.ForeignKeyConstraint, error) {
	eligible, err := foreignKeyIndexEligible(target, backing, clone.Referenced, clone.Period)
	if err != nil {
		return clone, err
	}
	if !eligible {
		return clone, fmt.Errorf("stuntgres: partition foreign-key index authority mismatch")
	}
	if _, err := BindForeignKeyComparison(view, owner, target, backing, clone); err != nil {
		return clone, err
	}
	if catalog.RelationConstraintNameExists(owner, clone.Name) {
		clone.Name = catalog.GeneratedConstraintName(clone.Name, "", "", catalog.ConstraintNames(view, owner.Namespace(), owner))
	}
	clone.ParentOID = clone.OID
	clone.OID, err = h.AllocateOID()
	if err != nil {
		return clone, err
	}
	clone.TriggerOIDs = [4]ids.OID{}
	clone.TriggerModes = [4]catalog.TriggerMode{}
	if err := assignForeignKeyTriggerSlots(h, &clone, first, end); err != nil {
		return clone, err
	}
	captureForeignKeyInput(h, target.Address())
	return clone, nil
}

func mapPartitionForeignKeyAttributes(parent, leaf *catalog.Relation, attributes []int32) ([]int32, error) {
	mapped := make([]int32, len(attributes))
	for i, attr := range attributes {
		slot := parent.IndexForAttribute(attr)
		if slot < 0 {
			return nil, ids.ErrCatalogReplaced
		}
		childSlot, ok := leaf.Index[parent.Columns[slot].Name]
		if !ok {
			return nil, ids.ErrCatalogReplaced
		}
		mapped[i] = leaf.Attributes[childSlot]
	}
	return mapped, nil
}

func captureForeignKeyInput(h Host, address ids.ObjectAddress) {
	if descriptor := h.StageBase().Get(address); descriptor != nil {
		h.AddDomainBase(descriptor)
	}
}

func validatePartitionForeignKey(view catalog.Read, child, target *catalog.Relation, f catalog.ForeignKeyConstraint) error {
	if f.ParentOID == 0 && !catalog.HierarchyRelation(child) && !catalog.HierarchyRelation(target) {
		return nil
	}
	invalid := func() error { return fmt.Errorf("stuntgres: invalid partition foreign-key provenance") }
	if len(f.Attributes) < 2 || f.Full || f.NotEnforced || f.NotValid || f.Deferrable ||
		f.UpdateAction != parser.ForeignKeyNoAction || f.DeleteAction != parser.ForeignKeyCascade {
		return invalid()
	}
	if f.ParentOID == 0 {
		if !listForeignKeyRoot(child) || !listForeignKeyRoot(target) || child.Address() == target.Address() {
			return invalid()
		}
		for _, address := range child.Partition.Children {
			leaf, ok := view.Relation(address)
			if !ok || !listForeignKeyLeaf(view, child, leaf) || !slices.ContainsFunc(leaf.Constraints.ForeignKeys, func(check catalog.ForeignKeyConstraint) bool {
				return check.ParentOID == f.OID && check.TriggerOIDs[2] != 0
			}) {
				return invalid()
			}
		}
		for _, address := range target.Partition.Children {
			leaf, ok := view.Relation(address)
			if !ok || !listForeignKeyLeaf(view, target, leaf) || !slices.ContainsFunc(child.Constraints.ForeignKeys, func(action catalog.ForeignKeyConstraint) bool {
				return action.ParentOID == f.OID && action.Target == address && action.TriggerOIDs[0] != 0
			}) {
				return invalid()
			}
		}
		return nil
	}
	root, ok := f.PartitionParent(view, child)
	if !ok {
		return invalid()
	}
	if child.Partition != nil {
		parent, ok := view.Relation(root.Target)
		backing, found := view.Relation(f.Index)
		if !ok || !listForeignKeyRoot(parent) || !listForeignKeyLeaf(view, parent, target) ||
			!slices.Contains(parent.Partition.Children, target.Address()) || !found || backing.SQLIndex == nil ||
			backing.SQLIndex.PartitionParent != root.Index || !slices.Equal(root.Attributes, f.Attributes) ||
			!samePartitionForeignKeyAttributes(parent, target, root.Referenced, f.Referenced) {
			return invalid()
		}
	} else {
		parent := view.MustRelation(child.Membership.Parent)
		if !listForeignKeyRoot(parent) || !listForeignKeyLeaf(view, parent, child) || !slices.Contains(parent.Partition.Children, child.Address()) ||
			root.Target != f.Target || root.Index != f.Index || !slices.Equal(root.Referenced, f.Referenced) ||
			!samePartitionForeignKeyAttributes(parent, child, root.Attributes, f.Attributes) {
			return invalid()
		}
	}
	return nil
}

func samePartitionForeignKeyAttributes(parent, leaf *catalog.Relation, root, mapped []int32) bool {
	if len(root) != len(mapped) {
		return false
	}
	for i, attribute := range root {
		parentSlot, leafSlot := parent.IndexForAttribute(attribute), leaf.IndexForAttribute(mapped[i])
		if parentSlot < 0 || leafSlot < 0 || parent.Columns[parentSlot].Name != leaf.Columns[leafSlot].Name {
			return false
		}
	}
	return true
}
