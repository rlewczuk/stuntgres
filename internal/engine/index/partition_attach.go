package index

import (
	"context"
	"fmt"
	"iter"
	"slices"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqlstate"
)

// coverageReader is what partitioned-index coverage reads.
type coverageReader interface {
	LiveDescriptor(ids.ObjectAddress) catalog.Descriptor
	Descriptors() iter.Seq2[ids.ObjectAddress, catalog.Descriptor]
	Removed(ids.ObjectAddress) bool
}

// catalogCoverage reads coverage from a published or candidate catalog with no
// staged or prepared removals.
type catalogCoverage struct{ catalog catalog.Read }

func (c catalogCoverage) LiveDescriptor(address ids.ObjectAddress) catalog.Descriptor {
	return c.catalog.Get(address)
}

func (c catalogCoverage) Descriptors() iter.Seq2[ids.ObjectAddress, catalog.Descriptor] {
	return c.catalog.Descriptors()
}

func (catalogCoverage) Removed(ids.ObjectAddress) bool { return false }

func partitionIndexCoverageComplete(view catalog.Read, index *catalog.Relation) bool {
	return coverageComplete(catalogCoverage{view}, index)
}

// coverageComplete reports whether every partition of the index's parent
// has a valid attached child index.
func coverageComplete(r coverageReader, index *catalog.Relation) bool {
	table, ok := r.LiveDescriptor(index.SQLIndex.Parent).(*catalog.Relation)
	if !ok || table.Partition == nil {
		return index.SQLIndex.Valid
	}
	for _, child := range table.Partition.Children {
		if relation, ok := r.LiveDescriptor(child).(*catalog.Relation); ok &&
			relation.RelationKind == catalog.ForeignRelation &&
			!index.SQLIndex.Unique && !index.SQLIndex.IsExclusion() {
			continue
		}
		found := false
		for address := range r.Descriptors() {
			if r.Removed(address) {
				continue
			}
			candidate, ok := r.LiveDescriptor(address).(*catalog.Relation)
			if ok &&
				candidate.SQLIndex != nil &&
				candidate.SQLIndex.PartitionParent == index.Address() &&
				candidate.SQLIndex.Parent == child &&
				candidate.SQLIndex.Valid {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func PartitionIndexAttachCheck(ctx context.Context, view catalog.Read, parent, child *catalog.Relation) error {
	diagnostic := func(code, detail string) error {
		return &sqlstate.Error{
			Severity:            "ERROR",
			SeverityUnlocalized: "ERROR",
			Code:                code,
			Message:             fmt.Sprintf(`cannot attach index "%s" as a partition of index "%s"`, child.Name(), parent.Name()),
			Detail:              detail,
		}
	}
	table := view.MustRelation(parent.SQLIndex.Parent)
	childTable := view.MustRelation(child.SQLIndex.Parent)
	if table.Partition == nil || childTable.Membership == nil || childTable.Membership.Parent != table.Address() {
		return diagnostic("55000", fmt.Sprintf(`Index "%s" is not an index on any partition of table "%s".`, child.Name(), table.Name()))
	}
	for _, descriptor := range view.Descriptors() {
		index, ok := descriptor.(*catalog.Relation)
		if ok &&
			index.SQLIndex != nil &&
			index.Address() != child.Address() &&
			index.SQLIndex.PartitionParent == parent.Address() &&
			index.SQLIndex.Parent == childTable.Address() {
			return diagnostic("55000", fmt.Sprintf(`Another index is already attached for partition "%s".`, childTable.Name()))
		}
	}
	if child.SQLIndex.PartitionParent == parent.Address() {
		return nil
	}
	if child.SQLIndex.PartitionParent != (ids.ObjectAddress{}) {
		return diagnostic("55000", fmt.Sprintf(`Index "%s" is already attached to another index.`, child.Name()))
	}
	mapped, err := MapPartitionIndex(ctx, view, table, childTable, parent.SQLIndex)
	if err != nil {
		return err
	}
	match, err := PartitionIndexEquivalent(ctx, view, childTable, mapped, child.SQLIndex)
	if err != nil {
		return err
	}
	if !match {
		return diagnostic("42P17", "The index definitions do not match.")
	}
	if parent.SQLIndex.Constraint != nil {
		if child.SQLIndex.Constraint == nil || child.SQLIndex.Constraint.Kind != parent.SQLIndex.Constraint.Kind {
			return diagnostic(
				"42P17",
				fmt.Sprintf(`The index "%s" belongs to a constraint in table "%s" but no constraint exists for index "%s".`, parent.Name(), table.Name(), child.Name()),
			)
		}
		if parent.SQLIndex.Constraint.Primary {
			for _, key := range child.SQLIndex.Keys {
				if childTable.Columns[childTable.IndexForAttribute(key.Attribute)].Nullable {
					return &sqlstate.Error{
						Severity:            "ERROR",
						SeverityUnlocalized: "ERROR",
						Code:                "42P16",
						Message:             "invalid primary key definition",
						Detail: fmt.Sprintf(
							`Column "%s" of relation "%s" is not marked NOT NULL.`,
							childTable.Columns[childTable.IndexForAttribute(key.Attribute)].Name,
							childTable.Name(),
						),
					}
				}
			}
		}
		if !parent.SQLIndex.IsExclusion() {
			source, target := UniqueDefinition(table, parent), UniqueDefinition(childTable, child)
			if source == nil || target == nil || source.Deferrable != target.Deferrable || source.InitiallyDeferred != target.InitiallyDeferred {
				return diagnostic("42P17", "The index definitions do not match.")
			}
		}
	}
	return nil
}

func ValidatePartitionIndex(view catalog.Read, index, table *catalog.Relation) error {
	d := index.SQLIndex
	if table.Partition != nil && d.Valid && !partitionIndexCoverageComplete(view, index) {
		return fmt.Errorf("stuntgres: inconsistent virtual index validity")
	}
	if err := PartitionUniqueCoverage(view, table, d); err != nil {
		return err
	}
	if d.PartitionParent == (ids.ObjectAddress{}) {
		for _, c := range table.Constraints.Unique {
			if c.Index == index.Address() && c.Parent != 0 {
				return fmt.Errorf("stuntgres: orphan partition constraint ancestry")
			}
		}
		for _, c := range table.Constraints.Exclusion {
			if c.Index == index.Address() && c.Parent != 0 {
				return fmt.Errorf("stuntgres: orphan partition exclusion ancestry")
			}
		}
		return nil
	}
	parent, ok := view.Relation(d.PartitionParent)
	if !ok || parent.SQLIndex == nil || table.Membership == nil || parent.SQLIndex.Parent != table.Membership.Parent {
		return fmt.Errorf("stuntgres: invalid partition index ancestry")
	}
	for _, descriptor := range view.Descriptors() {
		other, ok := descriptor.(*catalog.Relation)
		if ok &&
			other.Address() != index.Address() &&
			other.SQLIndex != nil &&
			other.SQLIndex.PartitionParent == d.PartitionParent &&
			other.SQLIndex.Parent == table.Address() {
			return fmt.Errorf("stuntgres: duplicate partition index ancestry")
		}
	}
	parentTable := view.MustRelation(parent.SQLIndex.Parent)
	mapped, err := MapPartitionIndex(context.Background(), view, parentTable, table, parent.SQLIndex)
	if err != nil {
		return err
	}
	match, err := PartitionIndexEquivalent(context.Background(), view, table, mapped, d)
	if err != nil {
		return err
	}
	if !match {
		return fmt.Errorf("stuntgres: inconsistent partition index definition")
	}
	remaining := view.DescriptorCount()
	for address := d.PartitionParent; address != (ids.ObjectAddress{}); remaining-- {
		if remaining == 0 || address == index.Address() {
			return fmt.Errorf("stuntgres: cyclic partition index ancestry")
		}
		ancestor, ok := view.Relation(address)
		if !ok || ancestor.SQLIndex == nil {
			return fmt.Errorf("stuntgres: orphan partition index")
		}
		address = ancestor.SQLIndex.PartitionParent
	}
	if parent.SQLIndex.Constraint != nil && d.Constraint == nil {
		return fmt.Errorf("stuntgres: missing partition constraint backing")
	}
	if d.Constraint != nil {
		expected := ids.OID(0)
		if parent.SQLIndex.Constraint != nil {
			expected = parent.SQLIndex.Constraint.OID
		}
		found := false
		for _, c := range table.Constraints.Unique {
			if c.Index == index.Address() && c.Parent == expected && c.IsLocal == (expected == 0) {
				source := UniqueDefinition(parentTable, parent)
				found = expected == 0 || source != nil && c.Deferrable == source.Deferrable && c.InitiallyDeferred == source.InitiallyDeferred
			}
		}
		for _, c := range table.Constraints.Exclusion {
			if c.Index == index.Address() && c.Parent == expected && c.IsLocal == (expected == 0) {
				found = true
			}
		}
		if !found {
			return fmt.Errorf("stuntgres: inconsistent partition constraint ancestry")
		}
	}
	return nil
}

// FinalizePartitionIndexReplay completes only ordinary virtual indexes whose
// actual attached backings validate. The captured source remains immutable.
func FinalizePartitionIndexReplay(ctx context.Context, source catalog.Read) (catalog.Read, error) {
	candidate := source
	for range source.DescriptorCount() + 1 {
		if err := ctx.Err(); err != nil {
			return source, err
		}
		incomplete, changed := false, false
		for _, descriptor := range candidate.Descriptors() {
			index, ok := descriptor.(*catalog.Relation)
			if !ok || index.SQLIndex == nil || index.SQLIndex.Unique || index.SQLIndex.Constraint != nil ||
				index.SQLIndex.IsExclusion() || (index.SQLIndex.Method != catalog.BtreeMethod && index.SQLIndex.Method != catalog.HashMethod) {
				continue
			}
			table, ok := candidate.Relation(index.SQLIndex.Parent)
			if !ok {
				return source, fmt.Errorf("stuntgres: invalid index parent")
			}
			if table.Partition == nil {
				continue
			}
			if err := ValidateIndexDefinition(candidate, index); err != nil {
				return source, err
			}
			for _, backing := range candidate.Descriptors() {
				child, ok := backing.(*catalog.Relation)
				if ok && child.SQLIndex != nil && child.SQLIndex.PartitionParent == index.Address() {
					if err := ValidateIndexDefinition(candidate, child); err != nil {
						return source, err
					}
				}
			}
			if !index.SQLIndex.Ready || !index.SQLIndex.Live {
				return source, fmt.Errorf("stuntgres: invalid index publication state")
			}
			if !partitionIndexCoverageComplete(candidate, index) {
				incomplete = true
				continue
			}
			if index.SQLIndex.Valid {
				continue
			}
			if index.Revision() == ids.DefinitionRevision(^uint64(0)) {
				return source, fmt.Errorf("stuntgres: definition revision exhausted")
			}
			if candidate.State() == source.State() {
				candidate = source.WithState(catalog.CloneState(source.State()))
			}
			next, definition := *index, *index.SQLIndex
			definition.Valid = true
			next.SQLIndex = &definition
			next.ObjectRevision++
			candidate.State().SetDescriptor(next.Address(), &next)
			changed = true
		}
		if !incomplete {
			return candidate, nil
		}
		if !changed {
			break
		}
	}
	return source, fmt.Errorf("stuntgres: incomplete ordinary partition index hierarchy")
}

// PartitionIndexValidity recomputes the validity of every partitioned index
// in t. Only explicit ATTACH INDEX can promote that index (promote) and its
// ancestors; table edge changes preserve invalidity even when coverage
// becomes complete. Each pass resolves another level; the catalog validator
// rejects cycles.
func PartitionIndexValidity(t ValidityTarget, promote ids.ObjectAddress) error {
	for range t.DescriptorCount() {
		changed := false
		for address := range t.Descriptors() {
			if t.Removed(address) {
				continue
			}
			descriptor := t.LiveDescriptor(address)
			idx, ok := descriptor.(*catalog.Relation)
			if !ok || idx.SQLIndex == nil {
				continue
			}
			table, ok := t.LiveDescriptor(idx.SQLIndex.Parent).(*catalog.Relation)
			if !ok || table.Partition == nil {
				continue
			}
			valid := coverageComplete(t, idx)
			if valid && !idx.SQLIndex.Valid && !partitionIndexPromotionPath(t, promote, idx.Address()) {
				continue
			}
			if idx.SQLIndex.Valid == valid {
				continue
			}
			if idx.Revision() == ids.DefinitionRevision(^uint64(0)) {
				return fmt.Errorf("stuntgres: definition revision exhausted")
			}
			next, definition := *idx, *idx.SQLIndex
			definition.Valid = valid
			next.SQLIndex = &definition
			next.ObjectRevision++
			if err := t.ReplacePartitionDescriptor(&next); err != nil {
				return err
			}
			changed = true
		}
		if !changed {
			return nil
		}
	}
	return fmt.Errorf("stuntgres: cyclic partition index hierarchy")
}

// partitionIndexPromotionPath reports whether target is start or one of its
// partitioned-index ancestors.
func partitionIndexPromotionPath(t ValidityTarget, start, target ids.ObjectAddress) bool {
	for remaining := t.DescriptorCount(); start != (ids.ObjectAddress{}) && remaining > 0; remaining-- {
		if start == target {
			return true
		}
		idx, ok := t.LiveDescriptor(start).(*catalog.Relation)
		if !ok || idx.SQLIndex == nil {
			return false
		}
		start = idx.SQLIndex.PartitionParent
	}
	return false
}

// StagePartitionIndexAttach stages ALTER INDEX parent ATTACH PARTITION child:
// the partition link, the inherited backing constraint, then the validity
// pass that may promote parent.
func StagePartitionIndexAttach(h Host, parent, child *catalog.Relation) error {
	view := h.StageRead()
	if err := PartitionIndexAttachCheck(h.Context(), view, parent, child); err != nil {
		return err
	}
	if child.SQLIndex.PartitionParent != parent.Address() {
		next, definition := *child, *child.SQLIndex
		definition.PartitionParent = parent.Address()
		next.SQLIndex = &definition
		next.ObjectRevision++
		if parent.SQLIndex.Constraint != nil {
			table := view.MustRelation(child.SQLIndex.Parent)
			changed := *table
			changed.ObjectRevision++
			if definition.IsExclusion() {
				changed.Constraints.Exclusion = slices.Clone(table.Constraints.Exclusion)
				for i := range changed.Constraints.Exclusion {
					c := &changed.Constraints.Exclusion[i]
					if c.Index == child.Address() {
						c.Parent = parent.SQLIndex.Constraint.OID
						c.IsLocal = false
						definition.Constraint = ExclusionBacking(c)
					}
				}
			} else {
				changed.Constraints.Unique = slices.Clone(table.Constraints.Unique)
				for i := range changed.Constraints.Unique {
					c := &changed.Constraints.Unique[i]
					if c.Index == child.Address() {
						c.Parent = parent.SQLIndex.Constraint.OID
						c.IsLocal = false
					}
				}
			}
			if err := h.Stage().Replace(&changed); err != nil {
				return err
			}
		}
		if err := h.Stage().Replace(&next); err != nil {
			return err
		}
	}
	return PartitionIndexValidity(h.ValidityTarget(), parent.Address())
}
