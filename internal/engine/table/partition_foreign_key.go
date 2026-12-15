package table

import (
	"cmp"
	"context"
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

// PartitionForeignKeyDeclaration is the bounded CREATE TABLE declaration shape.
func PartitionForeignKeyDeclaration(raw *parser.ForeignKeyConstraint) bool {
	return len(raw.Columns) >= 1 && !raw.Full && !raw.Deferrable && !raw.InitiallyDeferred && !raw.NotValid && !raw.NotEnforced &&
		raw.DeleteAction == parser.ForeignKeyCascade && raw.UpdateAction == parser.ForeignKeyNoAction
}

func partitionForeignKeyStrategySupported(strategy parser.PartitionStrategy) bool {
	return strategy == parser.PartitionList || strategy == parser.PartitionRange || strategy == parser.PartitionHash
}

func PartitionForeignKeyRoot(d *catalog.Relation) bool {
	return d.RelationKind == catalog.PartitionedRelation && d.Membership == nil && d.Partition != nil &&
		partitionForeignKeyStrategySupported(d.Partition.Strategy) && (d.Inheritance == nil || len(d.Inheritance.Parents) == 0)
}

func partitionForeignKeyLeaf(view catalog.Read, parent, leaf *catalog.Relation) bool {
	return leaf.RelationKind == catalog.TableRelation && leaf.Partition == nil && leaf.Membership != nil &&
		leaf.Membership.Parent == parent.Address() && PartitionForeignKeyRoot(parent) &&
		leaf.Membership.Strategy == parent.Partition.Strategy && !leaf.Membership.DetachPending &&
		view.MustNamespace(leaf.Namespace()).Temporary == (ids.SessionToken{})
}

// PartitionForeignKeyDropActions recognizes an all-DROP-CONSTRAINT ALTER on a
// supported partitioned root naming at least one root partition foreign key.
// Missing names stay for the executor's ordinary IF EXISTS diagnostics; any
// existing non-root constraint keeps its previous path and diagnostics.
func PartitionForeignKeyDropActions(root *catalog.Relation, actions []parser.AlterTableAction) bool {
	if !PartitionForeignKeyRoot(root) || len(actions) == 0 {
		return false
	}
	selected := false
	for _, action := range actions {
		if action.Action != parser.DropConstraint {
			return false
		}
		name := action.Constraint.Text
		isRoot := false
		for _, foreign := range root.Constraints.ForeignKeys {
			if foreign.ParentOID == 0 && foreign.Name == name {
				isRoot = true
				break
			}
		}
		if isRoot {
			selected = true
			continue
		}
		if catalog.RelationConstraintNameExists(root, name) {
			return false
		}
	}
	return selected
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
		if !exists || !partitionForeignKeyLeaf(view, owner, leaf) {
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

// Initial action clones follow canonical PostgreSQL descriptor order. LIST
// uses the first occurrence among its sorted non-NULL datums, then a NULL-only
// partition, then DEFAULT; RANGE uses lower-bound tuple order with DEFAULT
// last; HASH uses (modulus, remainder) order with DEFAULT last. Later additions
// take the next free name; this projection never changes the stored topology
// or existing clone names.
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
	strategy := target.Partition.Strategy
	var listOrder *sqltype.IndexComparison
	if strategy == parser.PartitionList {
		listOrder = &target.Partition.Keys[0].Comparison
	}
	// Use the captured native comparator on admitted catalog datums; no
	// bound expressions are executed by this metadata ordering.
	var input sqltype.InputEnvironment
	for _, address := range children {
		if err := ctx.Err(); err != nil {
			return err
		}
		leaf, exists := view.Relation(address)
		if !exists || !partitionForeignKeyLeaf(view, target, leaf) {
			return PartitionForeignKeysUnsupported()
		}
		next := entry{leaf: leaf}
		switch strategy {
		case parser.PartitionList:
			if leaf.Membership.DefaultBound {
				next.rank = 2
				break
			}
			for i := range leaf.Membership.Values {
				value := &leaf.Membership.Values[i].Value
				if value.IsNull() {
					continue
				}
				if next.minimum == nil {
					next.minimum = value
					continue
				}
				n, err := listOrder.Compare(ctx, *value, *next.minimum, input)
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
		case parser.PartitionRange, parser.PartitionHash:
			if leaf.Membership.DefaultBound {
				next.rank = 1
			}
		}
		leaves = append(leaves, next)
	}
	var sortErr error
	slices.SortFunc(leaves, func(a, b entry) int {
		if a.rank != b.rank || sortErr != nil {
			return cmp.Compare(a.rank, b.rank)
		}
		if a.rank != 0 {
			return 0
		}
		switch strategy {
		case parser.PartitionList:
			var n int
			n, sortErr = listOrder.Compare(ctx, *a.minimum, *b.minimum, input)
			return n
		case parser.PartitionRange:
			var n int
			n, sortErr = comparePartitionRangeLower(ctx, target.Partition.Keys, a.leaf.Membership.Lower, b.leaf.Membership.Lower, input)
			return n
		case parser.PartitionHash:
			if n := cmp.Compare(a.leaf.Membership.Modulus, b.leaf.Membership.Modulus); n != 0 {
				return n
			}
			return cmp.Compare(a.leaf.Membership.Remainder, b.leaf.Membership.Remainder)
		}
		return 0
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

// comparePartitionRangeLower mirrors partition.CompareTuple's lexicographic
// MINVALUE/finite/MAXVALUE bound order without importing the higher package.
func comparePartitionRangeLower(ctx context.Context, keys []catalog.PartitionKeyEntry, a, b []catalog.PartitionDatum, input sqltype.InputEnvironment) (int, error) {
	if len(a) != len(keys) || len(b) != len(keys) {
		return 0, fmt.Errorf("stuntgres: invalid partition bound tuple")
	}
	for i, key := range keys {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if a[i].Kind != b[i].Kind {
			if a[i].Kind < b[i].Kind {
				return -1, nil
			}
			return 1, nil
		}
		if a[i].Kind != 0 {
			return 0, nil
		}
		order, err := key.Comparison.Compare(ctx, a[i].Value, b[i].Value, input)
		if err != nil {
			return 0, err
		}
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if order != 0 {
			return order, nil
		}
	}
	return 0, nil
}

// StagePartitionForeignKeyChild clones the two sides independently after the
// new partition's physical backing indexes have been staged.
func StagePartitionForeignKeyChild(h Host, parent *catalog.Relation, address ids.ObjectAddress) error {
	if !PartitionForeignKeyRoot(parent) {
		return nil
	}
	view := h.StageRead()
	leaf := view.MustRelation(address)
	// Other CREATE paths remain supported on hierarchies with no FK.
	if !partitionForeignKeyLeaf(view, parent, leaf) {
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

// PartitionForeignKeyAttachRoot is one root whose ShareRowExclusive grant
// freezes part of the partition foreign-key graph of an ATTACH PARTITION.
// Target marks a referenced root whose descendants are locked too.
type PartitionForeignKeyAttachRoot struct {
	Address ids.ObjectAddress
	Target  bool
}

// PartitionForeignKeyAttachRoots collects the referenced target roots and
// incoming mutating owner roots of attaching a leaf to parent, ordered by
// address. Missing referenced relations are a replaced catalog.
func PartitionForeignKeyAttachRoots(view catalog.Read, parent *catalog.Relation) ([]PartitionForeignKeyAttachRoot, error) {
	var roots []PartitionForeignKeyAttachRoot
	add := func(address ids.ObjectAddress, target bool) {
		for i := range roots {
			if roots[i].Address == address {
				roots[i].Target = roots[i].Target || target
				return
			}
		}
		roots = append(roots, PartitionForeignKeyAttachRoot{Address: address, Target: target})
	}
	for _, foreign := range parent.Constraints.ForeignKeys {
		if foreign.ParentOID != 0 {
			continue
		}
		if _, ok := view.Relation(foreign.Target); !ok {
			return nil, ids.ErrCatalogReplaced
		}
		add(foreign.Target, true)
	}
	for address := range view.IncomingForeignKeyActionOwners(parent.Address()) {
		add(address, false)
	}
	slices.SortFunc(roots, func(a, b PartitionForeignKeyAttachRoot) int {
		return ids.CompareObjectID(a.Address, b.Address)
	})
	return roots, nil
}

// PartitionForeignKeyAttachChecks returns the newly staged check clones of
// leaf in root declaration order. Passing leaf without clones yields none.
func PartitionForeignKeyAttachChecks(parent, leaf *catalog.Relation) []ForeignKeyCheck {
	var checks []ForeignKeyCheck
	for _, root := range parent.Constraints.ForeignKeys {
		if root.ParentOID != 0 {
			continue
		}
		for _, clone := range leaf.Constraints.ForeignKeys {
			if clone.ParentOID == root.OID && clone.TriggerOIDs[2] != 0 {
				checks = append(checks, ForeignKeyCheck{Child: leaf, Key: clone})
				break
			}
		}
	}
	return checks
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
	if len(f.Attributes) < 1 || f.Full || f.NotEnforced || f.NotValid || f.Deferrable ||
		f.UpdateAction != parser.ForeignKeyNoAction || f.DeleteAction != parser.ForeignKeyCascade {
		return invalid()
	}
	if f.ParentOID == 0 {
		if !PartitionForeignKeyRoot(child) || !PartitionForeignKeyRoot(target) || child.Address() == target.Address() {
			return invalid()
		}
		for _, address := range child.Partition.Children {
			leaf, ok := view.Relation(address)
			if !ok || !partitionForeignKeyLeaf(view, child, leaf) || !slices.ContainsFunc(leaf.Constraints.ForeignKeys, func(check catalog.ForeignKeyConstraint) bool {
				return check.ParentOID == f.OID && check.TriggerOIDs[2] != 0
			}) {
				return invalid()
			}
		}
		for _, address := range target.Partition.Children {
			leaf, ok := view.Relation(address)
			if !ok || !partitionForeignKeyLeaf(view, target, leaf) || !slices.ContainsFunc(child.Constraints.ForeignKeys, func(action catalog.ForeignKeyConstraint) bool {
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
		if !ok || !PartitionForeignKeyRoot(parent) || !partitionForeignKeyLeaf(view, parent, target) ||
			!slices.Contains(parent.Partition.Children, target.Address()) || !found || backing.SQLIndex == nil ||
			backing.SQLIndex.PartitionParent != root.Index || !slices.Equal(root.Attributes, f.Attributes) ||
			!samePartitionForeignKeyAttributes(parent, target, root.Referenced, f.Referenced) {
			return invalid()
		}
	} else {
		parent := view.MustRelation(child.Membership.Parent)
		if !PartitionForeignKeyRoot(parent) || !partitionForeignKeyLeaf(view, parent, child) || !slices.Contains(parent.Partition.Children, child.Address()) ||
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
