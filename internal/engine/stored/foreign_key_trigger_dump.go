package stored

import (
	"context"
	"slices"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
)

// ForeignKeyModeRecords captures the owned slots in allocation-independent order.
// The writer attaches the seal after every ordinary SQL section has completed.
func ForeignKeyModeRecords(ctx context.Context, read catalog.Read) ([]ForeignKeyModeReplay, error) {
	var records []ForeignKeyModeReplay
	for fact := range catalog.ForeignKeyTriggerFacts(read) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		owner := read.MustRelation(fact.Owner)
		namespace := read.MustNamespace(owner.Namespace())
		if namespace.Temporary != (ids.SessionToken{}) {
			continue
		}
		record := ForeignKeyModeReplay{
			OwnerSchema: namespace.Name(), OwnerTable: owner.Name(),
			Constraint: fact.Constraint.Name, Slot: fact.Slot, Mode: fact.Mode.String(),
		}
		if fact.Constraint.ParentOID != 0 {
			root, ok := fact.Constraint.PartitionParent(read, owner)
			if !ok {
				return nil, ids.ErrCatalogReplaced
			}
			target := read.MustRelation(fact.Constraint.Target)
			record.Constraint = root.Name
			record.CloneName = fact.Constraint.Name
			record.CloneSchema = read.MustNamespace(target.Namespace()).Name()
			record.CloneTable = target.Name()
		} else if owner.Partition != nil && fact.Slot == 0 {
			index := read.MustRelation(fact.Constraint.Index)
			record.SupportSchema = read.MustNamespace(index.Namespace()).Name()
			record.SupportIndex = index.Name()
		}
		records = append(records, record)
	}
	slices.SortFunc(records, func(a, b ForeignKeyModeReplay) int {
		if a.OwnerSchema != b.OwnerSchema {
			return strings.Compare(a.OwnerSchema, b.OwnerSchema)
		}
		if a.OwnerTable != b.OwnerTable {
			return strings.Compare(a.OwnerTable, b.OwnerTable)
		}
		if a.Constraint != b.Constraint {
			return strings.Compare(a.Constraint, b.Constraint)
		}
		if a.CloneSchema != b.CloneSchema {
			return strings.Compare(a.CloneSchema, b.CloneSchema)
		}
		if a.CloneTable != b.CloneTable {
			return strings.Compare(a.CloneTable, b.CloneTable)
		}
		return a.Slot - b.Slot
	})
	return records, nil
}
