package index

import (
	"context"
	"slices"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/sqltype"
)

// GinPresentationKeyUpdate is an unpublished replacement certified against a
// concrete stage predecessor. The owning core allocates its revision under Mu;
// provider validation here runs before that lock, never in the apply phase.
type GinPresentationKeyUpdate struct{ Source, Target *catalog.Relation }

// GinPresentationDescriptor selects installed declarations that can restamp a
// live GIN key. The capture still checks actual predecessor and target graphs.
func GinPresentationDescriptor(d catalog.Descriptor) bool {
	switch d.(type) {
	case *catalog.OperatorClass, *catalog.OperatorFamily, *catalog.Procedure, *catalog.Operator:
		return ginPresentationInstallation(catalog.DescriptorOrigin(d))
	default:
		return false
	}
}

func CaptureGinPresentationKeys(ctx context.Context, before, after catalog.Read) ([]GinPresentationKeyUpdate, error) {
	var updates []GinPresentationKeyUpdate
	for _, source := range before.Indexes() {
		if source.SQLIndex == nil || source.SQLIndex.Method != catalog.GinMethod {
			continue
		}
		target, ok := after.Relation(source.Address())
		if !ok || !ginPresentationIndexSemantics(source, target) {
			continue
		}
		var next *catalog.Relation
		for column, key := range source.SQLIndex.Keys {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if !ginPresentationChanged(before, after, key.Class) {
				continue
			}
			current, err := ginPresentationClass(before, after, key.Class)
			if err != nil {
				return nil, err
			}
			if current == target.SQLIndex.Keys[column].Class {
				continue
			}
			if next == nil {
				copy, definition := *target, *target.SQLIndex
				definition.Keys = slices.Clone(definition.Keys)
				copy.SQLIndex = &definition
				next = &copy
			}
			next.SQLIndex.Keys[column].Class = current
		}
		if next != nil {
			updates = append(updates, GinPresentationKeyUpdate{Source: target, Target: next})
		}
	}
	return updates, ctx.Err()
}
func ginPresentationChanged(before, after catalog.Read, class sqltype.IndexClass) bool {
	if oldInput, _ := class.HstoreGinTypes(); oldInput != nil {
		if current, _ := after.LookupType(oldInput.ID()); current != oldInput {
			return true
		}
	}
	family, input := ids.OID(class.FamilyOID()), ids.OID(class.InputOID())
	for _, a := range [...]ids.ObjectAddress{
		{ClassID: ids.OperatorClassCatalogID, ObjectID: ids.OID(class.OID())},
		{ClassID: ids.OperatorFamilyClassID, ObjectID: family},
	} {
		if before.Get(a) != after.Get(a) {
			return true
		}
	}
	for slot := int16(1); slot <= 6; slot++ {
		member, ok := before.FamilySupport(family, input, input, slot)
		if ok {
			if class.IsTrigramGin() && before.Get(member.Address()) != after.Get(member.Address()) {
				return true
			}
			a := ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: member.Function}
			if before.Get(a) != after.Get(a) {
				return true
			}
		}
	}
	for ordinal := 1; ordinal <= sqltype.IndexSearchSlots; ordinal++ {
		search := class.Search(ordinal)
		if search.Member == 0 {
			continue
		}
		for _, address := range [...]ids.ObjectAddress{
			{ClassID: ids.AccessMethodOperatorClassID, ObjectID: ids.OID(search.Member)},
			{ClassID: ids.OperatorClassID, ObjectID: ids.OID(search.Operator)},
			{ClassID: ids.ProcedureClassID, ObjectID: ids.OID(search.Routine)},
		} {
			if before.Get(address) != after.Get(address) {
				return true
			}
		}
	}
	return false
}

func ginPresentationInstallation(origin *catalog.InstalledOrigin) bool {
	return origin != nil && origin.Installation != nil &&
		(origin.Installation.Implementation == extension.StockBtreeGin ||
			origin.Installation.Implementation == extension.StockPgTrgm ||
			origin.Installation.Implementation == extension.StockHstore)
}

func ginPresentationOperator(before, after catalog.Read, address ids.ObjectAddress, installed bool) bool {
	a, b := before.Get(address), after.Get(address)
	if a == b {
		return true
	}
	old, ok := a.(*catalog.Operator)
	current, exists := b.(*catalog.Operator)
	if !installed || !ok || !exists || !old.Origin.Valid(address) || current.Origin != old.Origin {
		return false
	}
	impl := old.Origin.Installation.Implementation
	if impl != extension.StockPgTrgm && impl != extension.StockHstore {
		return false
	}
	next := *current
	next.ObjectName, next.ObjectNamespace, next.Owner, next.ObjectRevision, next.Extension = old.ObjectName, old.ObjectNamespace, old.Owner, old.ObjectRevision, old.Extension
	return next == *old && catalog.ValidateExtensionMembership(before, old) == nil && catalog.ValidateExtensionMembership(after, current) == nil
}

// Both captures have passed provider validation. The original sealed recipe
// must still be the same one; metadata transport does not authorize execution.
func ginPresentationProcedure(before, after catalog.Read, address ids.ObjectAddress, hstore bool) bool {
	a, b := before.Get(address), after.Get(address)
	if a == b {
		return true
	}
	old, ok := a.(*catalog.Procedure)
	if !ok {
		return false
	}
	current, ok := b.(*catalog.Procedure)
	if !ok {
		return false
	}
	if !ginPresentationInstallation(old.Origin) || current.Origin != old.Origin {
		return false
	}
	if hstore && old.Implementation == extension.StockHstore {
		// Planner cost and the current EXECUTE ACL do not change postings.
		// Execution still checks the current procedure and its ACL.
		declaration := *current
		declaration.Cost = old.Cost
		if !routine.SameRoutineDeclaration(&declaration, old) {
			return false
		}
	} else {
		if !routine.SameRoutineDeclaration(current, old) {
			return false
		}
		// Preserve btree_gin's owner-only ACL rewrite contract.
		expectedACL := old.ACL
		if old.Owner != current.Owner {
			expectedACL = authorization.SchemaACLOwner(old.ACL, old.Owner, current.Owner)
		}
		if !authorization.EqualACL(current.ACL, expectedACL) {
			return false
		}
	}
	return catalog.ValidateExtensionMembership(before, old) == nil && catalog.ValidateExtensionMembership(after, current) == nil
}
