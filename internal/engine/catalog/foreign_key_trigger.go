package catalog

import (
	"iter"
	"strconv"

	"stuntgres/internal/engine/ids"
)

// ForeignKeyTriggerFact is an immutable logical trigger identity owned by one
// constraint. Slots 0/1 execute on the referenced relation; 2/3 on its owner.
type ForeignKeyTriggerFact struct {
	OID             ids.OID
	Name            string
	Relation, Owner ids.ObjectAddress
	Constraint      ForeignKeyConstraint
	Slot            int
	Mode            TriggerMode
}

// ForeignKeyTriggerName is shared by catalog projection and named mode changes.
func ForeignKeyTriggerName(oid ids.OID, slot int) string {
	kind := "c"
	if slot < 2 {
		kind = "a"
	}
	return "RI_ConstraintTrigger_" + kind + "_" + strconv.FormatUint(uint64(oid), 10)
}

func ForeignKeyTriggerFacts(view Read) iter.Seq[ForeignKeyTriggerFact] {
	return func(yield func(ForeignKeyTriggerFact) bool) {
		for _, owner := range view.Relations() {
			for _, constraint := range owner.Constraints.ForeignKeys {
				for slot, oid := range constraint.TriggerOIDs {
					if oid == 0 {
						continue
					}
					relation := owner.Address()
					if slot < 2 {
						relation = constraint.Target
					}
					fact := ForeignKeyTriggerFact{
						OID:        oid,
						Name:       ForeignKeyTriggerName(oid, slot),
						Relation:   relation,
						Owner:      owner.Address(),
						Constraint: constraint,
						Slot:       slot,
						Mode:       constraint.TriggerMode(slot),
					}
					if !yield(fact) {
						return
					}
				}
			}
		}
	}
}
