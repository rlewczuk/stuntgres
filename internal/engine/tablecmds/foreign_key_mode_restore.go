package tablecmds

import (
	"fmt"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/stored"
)

// Isolated Restore calls this after every declaration path has constructed its
// real FK, including NOT VALID declarations already installed by ordinary ALTER.
// Logical names select existing definitions; normal provider validation remains
// mandatory, independently of whether saved data receives a snapshot waiver.
func applyRestoredForeignKeyModes(e *core.Engine, stage *core.CatalogStage, records []stored.ForeignKeyModeReplay, snapshotValid bool) (map[ids.OID]bool, error) {
	if len(records) == 0 {
		return nil, nil
	}
	read := e.StageRead(stage)
	type ownerReplay struct {
		source    *catalog.Relation
		positions map[string]int
		next      *catalog.Relation
	}
	owners := make(map[[2]string]ownerReplay)
	var changed []*catalog.Relation
	selected := make(map[ids.OID]bool)
	masks := make(map[ids.OID]uint8)
	expected := make(map[ids.OID]uint8)
	cloneNames := make(map[ids.OID]string)
	for _, record := range records {
		if err := record.Validate(); err != nil {
			return nil, err
		}
		name := [2]string{record.OwnerSchema, record.OwnerTable}
		owner, found := owners[name]
		if !found {
			namespace := read.NameAddress(ids.NameKey{ClassID: ids.NamespaceClassID, Name: record.OwnerSchema})
			address := read.NameAddress(ids.NameKey{ClassID: ids.RelationClassID, Namespace: namespace, Name: record.OwnerTable})
			relation, ok := read.Relation(address)
			if !ok {
				return nil, fmt.Errorf("stuntgres: missing foreign-key mode owner")
			}
			owner.source = relation
			owner.positions = make(map[string]int, len(relation.Constraints.ForeignKeys))
			for i, key := range relation.Constraints.ForeignKeys {
				owner.positions[key.Name] = i
			}
			owners[name] = owner
		}
		index, found := owner.positions[record.Constraint]
		var key catalog.ForeignKeyConstraint
		if record.IsPartitionClone() {
			ns := read.NameAddress(ids.NameKey{ClassID: ids.NamespaceClassID, Name: record.CloneSchema})
			target := read.NameAddress(ids.NameKey{ClassID: ids.RelationClassID, Namespace: ns, Name: record.CloneTable})
			logical := owner.source
			if record.Slot >= 2 {
				if logical.Membership == nil {
					return nil, fmt.Errorf("stuntgres: missing foreign-key check clone owner")
				}
				parent, ok := read.Relation(logical.Membership.Parent)
				if !ok {
					return nil, ids.ErrCatalogReplaced
				}
				logical = parent
			}
			at := slices.IndexFunc(logical.Constraints.ForeignKeys, func(key catalog.ForeignKeyConstraint) bool {
				return key.ParentOID == 0 && key.Name == record.Constraint
			})
			if at < 0 {
				return nil, fmt.Errorf("stuntgres: missing logical foreign-key constraint")
			}
			root := logical.Constraints.ForeignKeys[at].OID
			index = slices.IndexFunc(owner.source.Constraints.ForeignKeys, func(key catalog.ForeignKeyConstraint) bool {
				return key.ParentOID == root && key.Target == target && key.TriggerOIDs[record.Slot] != 0
			})
			if index < 0 {
				return nil, fmt.Errorf("stuntgres: missing foreign-key partition clone")
			}
			key = owner.source.Constraints.ForeignKeys[index]
			if name, ok := cloneNames[key.OID]; ok && name != record.CloneName {
				return nil, fmt.Errorf("stuntgres: inconsistent foreign-key partition clone name")
			}
			cloneNames[key.OID] = record.CloneName
		} else if !found {
			return nil, fmt.Errorf("stuntgres: missing foreign-key mode constraint")
		} else {
			key = owner.source.Constraints.ForeignKeys[index]
			if key.ParentOID != 0 {
				return nil, fmt.Errorf("stuntgres: missing logical foreign-key constraint")
			}
		}
		if key.TriggerOIDs[record.Slot] == 0 {
			return nil, ids.ErrCatalogReplaced
		}
		if _, ok := read.Relation(key.Target); !ok {
			return nil, ids.ErrCatalogReplaced
		}
		bit := uint8(1) << record.Slot
		if masks[key.OID]&bit != 0 {
			return nil, fmt.Errorf("stuntgres: duplicate foreign-key mode slot")
		}
		masks[key.OID] |= bit
		if expected[key.OID] == 0 {
			for slot, oid := range key.TriggerOIDs {
				if oid != 0 {
					expected[key.OID] |= 1 << slot
				}
			}
		}
		mode := catalog.TriggerMode(record.Mode[0])
		if key.TriggerMode(record.Slot) == mode && (!record.IsPartitionClone() || key.Name == record.CloneName) {
			continue
		}
		if owner.next == nil {
			next := *owner.source
			next.Constraints.ForeignKeys = slices.Clone(owner.source.Constraints.ForeignKeys)
			owner.next = &next
			owners[name] = owner
			changed = append(changed, owner.next)
		}
		owner.next.Constraints.ForeignKeys[index].TriggerModes[record.Slot] = mode
		if record.IsPartitionClone() {
			owner.next.Constraints.ForeignKeys[index].Name = record.CloneName
		}
	}
	for oid, mask := range masks {
		if mask != expected[oid] {
			return nil, fmt.Errorf("stuntgres: incomplete foreign-key mode snapshot")
		}
		selected[oid] = true
	}
	if snapshotValid {
		// A complete root group is not sufficient: its waiver covers every
		// physical leaf, even when a whole clone group was omitted.
		for _, owner := range read.Relations() {
			for _, key := range owner.Constraints.ForeignKeys {
				if (owner.Partition != nil || key.ParentOID != 0) && !selected[key.OID] {
					return nil, fmt.Errorf("stuntgres: incomplete partition foreign-key mode snapshot")
				}
			}
		}
	}
	// Group validation precedes any stage replacement. Default-O snapshots
	// still select their exact FK identities without replacing any payload.
	for _, next := range changed {
		if err := stage.ReplaceDescriptor(next, false, false); err != nil {
			return nil, err
		}
	}
	return selected, nil
}
