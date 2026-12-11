package catalog

import (
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/parser"
)

// All links are stable catalog addresses/attributes, never descriptor pointers.
type ForeignKeyConstraint struct {
	OID       ids.OID
	ParentOID ids.OID
	// TriggerOIDs are DELETE/UPDATE action triggers on Target, followed by
	// INSERT/UPDATE check triggers on the owning relation.
	// Action-side partition clones own only slots 0/1; check-side clones
	// own only slots 2/3.
	TriggerOIDs                   [4]ids.OID
	TriggerModes                  [4]TriggerMode
	Name                          string
	Attributes                    []int32
	Target                        ids.ObjectAddress
	Referenced                    []int32
	Index                         ids.ObjectAddress
	Period                        bool
	Full                          bool
	UpdateAction                  parser.ForeignKeyAction
	DeleteAction                  parser.ForeignKeyAction
	DeleteAttributes              []int32
	NotValid                      bool
	NotEnforced                   bool
	Deferrable, InitiallyDeferred bool
}

// OwnsTriggerSlot reports which trigger identities an FK should have.
func (f ForeignKeyConstraint) OwnsTriggerSlot(owner *Relation, slot int) bool {
	if f.NotEnforced {
		return false
	}
	return f.ParentOID == 0 || (owner.Partition != nil) == (slot < 2)
}

// PartitionParent finds the logical declaration that owns a partition clone.
func (f ForeignKeyConstraint) PartitionParent(view Read, owner *Relation) (ForeignKeyConstraint, bool) {
	if f.ParentOID == 0 {
		return ForeignKeyConstraint{}, false
	}
	if owner.Partition == nil {
		if owner.Membership == nil {
			return ForeignKeyConstraint{}, false
		}
		var ok bool
		owner, ok = view.Relation(owner.Membership.Parent)
		if !ok {
			return ForeignKeyConstraint{}, false
		}
	}
	for _, root := range owner.Constraints.ForeignKeys {
		if root.OID == f.ParentOID && root.ParentOID == 0 {
			return root, true
		}
	}
	return ForeignKeyConstraint{}, false
}

func (f ForeignKeyConstraint) TriggerMode(slot int) TriggerMode {
	return f.TriggerModes[slot].Normalized()
}
