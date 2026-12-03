package catalog

import (
	"iter"

	"stuntgres/internal/engine/ids"
	"stuntgres/internal/parser"
	"stuntgres/internal/util"
)

// This derived index contains only owners of enforced, potentially mutating
// incoming FK actions. Persistent membership follows immutable descriptors;
// it stores no executable demand, permissions, or transaction state.
type foreignKeyActionOwners = util.PersistentMap[ids.ObjectAddress, *Relation]
type foreignKeyActionIndex = util.PersistentMap[ids.ObjectAddress, foreignKeyActionOwners]

func MutatingForeignKeyAction(action parser.ForeignKeyAction) bool {
	return action == parser.ForeignKeyCascade || action == parser.ForeignKeySetNull || action == parser.ForeignKeySetDefault
}

func foreignKeyActionTarget(f ForeignKeyConstraint) bool {
	return !f.NotEnforced && (f.ParentOID == 0 || f.TriggerOIDs[0] != 0) &&
		(MutatingForeignKeyAction(f.DeleteAction) || MutatingForeignKeyAction(f.UpdateAction))
}

func hasForeignKeyActionTarget(r *Relation, target ids.ObjectAddress) bool {
	if r != nil {
		for _, f := range r.Constraints.ForeignKeys {
			if f.Target == target && foreignKeyActionTarget(f) {
				return true
			}
		}
	}
	return false
}

func (s *State) updateForeignKeyActionOwners(old, next Descriptor) {
	a, _ := old.(*Relation)
	b, _ := next.(*Relation)
	if a != nil {
		for _, f := range a.Constraints.ForeignKeys {
			if !foreignKeyActionTarget(f) || b != nil && a.Address() == b.Address() && hasForeignKeyActionTarget(b, f.Target) {
				continue
			}
			owners, ok := s.derived.foreignKeyActionOwners.Get(f.Target)
			if !ok {
				continue
			}
			if _, found := owners.Get(a.Address()); !found {
				continue
			}
			owners = owners.Delete(a.Address())
			if owners.Len() == 0 {
				s.derived.foreignKeyActionOwners = s.derived.foreignKeyActionOwners.Delete(f.Target)
			} else {
				s.derived.foreignKeyActionOwners = s.derived.foreignKeyActionOwners.Set(f.Target, owners)
			}
		}
	}
	if b != nil {
		for _, f := range b.Constraints.ForeignKeys {
			if !foreignKeyActionTarget(f) {
				continue
			}
			owners, _ := s.derived.foreignKeyActionOwners.Get(f.Target)
			if current, found := owners.Get(b.Address()); found && current == b {
				continue
			}
			s.derived.foreignKeyActionOwners = s.derived.foreignKeyActionOwners.Set(f.Target, owners.Set(b.Address(), b))
		}
	}
}

// HasIncomingForeignKeyActionOwners is the allocation-free empty-key gate before
// a consumer creates recursive traversal or iterator closure state.
func (r Read) HasIncomingForeignKeyActionOwners(target ids.ObjectAddress) bool {
	if r.state == nil {
		return false
	}
	owners, found := r.state.derived.foreignKeyActionOwners.Get(target)
	return found && owners.Len() != 0
}

// IncomingForeignKeyActionOwners visits exact current child descriptors without a
// catalog scan. A relation may own several matching FKs; consumers select the
// actual action and walk its typed executable closure under current authority.
func (r Read) IncomingForeignKeyActionOwners(target ids.ObjectAddress) iter.Seq2[ids.ObjectAddress, *Relation] {
	if r.state == nil {
		return func(func(ids.ObjectAddress, *Relation) bool) {}
	}
	owners, _ := r.state.derived.foreignKeyActionOwners.Get(target)
	return owners.All()
}
