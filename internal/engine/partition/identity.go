package partition

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ddl"
	"stuntgres/internal/engine/ids"
)

// inheritedColumnIdentities maps an admitted child layout by name. A partition
// shares the defining sequence even when its attribute numbers or order differ.
func inheritedColumnIdentities(parent, child *catalog.Relation) map[int32]catalog.ColumnIdentity {
	if len(parent.ColumnMeta.Identities) == 0 {
		return nil
	}
	identities := make(map[int32]catalog.ColumnIdentity, len(parent.ColumnMeta.Identities))
	for slot, attribute := range parent.Attributes {
		if identity, exists := parent.ColumnMeta.Identities[attribute]; exists {
			childSlot := child.Index[parent.Columns[slot].Name]
			identities[child.Attributes[childSlot]] = identity
		}
	}
	return identities
}

// stageDetachDescendantIdentities clears identity metadata throughout the
// removed branch without changing ownership or replacing its root sequence.
func stageDetachDescendantIdentities(stage ddl.Stage, view catalog.Read, parent *catalog.Relation) error {
	if parent.Partition == nil {
		return nil
	}
	for _, address := range parent.Partition.Children {
		child, ok := view.Relation(address)
		if !ok {
			return ids.ErrCatalogReplaced
		}
		// Concurrent detach may already have cleared this relation's history.
		if staged, ok := stage.Get(address).(*catalog.Relation); ok {
			child = staged
		}
		if len(child.ColumnMeta.Identities) == 0 {
			continue
		}
		if child.Revision() == ids.DefinitionRevision(^uint64(0)) {
			return fmt.Errorf("stuntgres: definition revision exhausted")
		}
		next := *child
		next.ColumnMeta.Identities = nil
		next.ObjectRevision++
		if err := stage.Replace(&next); err != nil {
			return err
		}
		if err := stageDetachDescendantIdentities(stage, view, child); err != nil {
			return err
		}
	}
	return nil
}
