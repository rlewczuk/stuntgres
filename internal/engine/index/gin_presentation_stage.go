package index

import (
	"context"
	"fmt"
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
		origin := catalog.DescriptorOrigin(d)
		return ginPresentationInstallation(origin) ||
			origin != nil && origin.Installation != nil && origin.Installation.Implementation == extension.StockIntarray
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

const ginIntarrayQueryOrdinal = 5

func ginPresentationChanged(before, after catalog.Read, class sqltype.IndexClass) bool {
	if oldInput, _ := class.HstoreGinTypes(); oldInput != nil {
		if current, _ := after.LookupType(oldInput.ID()); current != oldInput {
			return true
		}
	}
	if query := class.GinIntarrayQueryType(); query != nil {
		if ginPresentationObjectChanged(before, after, ids.TypeClassID, ids.OID(query.ID())) {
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
		current, currentOK := after.FamilySupport(family, input, input, slot)
		if ok != currentOK || ok && (*member != *current || ginPresentationObjectChanged(before, after, ids.ProcedureClassID, member.Function)) {
			return true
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

func ginPresentationObjectChanged(before, after catalog.Read, class, id ids.OID) bool {
	address := ids.ObjectAddress{ClassID: class, ObjectID: id}
	return before.Get(address) != after.Get(address)
}

func ginTransitionProfile(before, after catalog.Read, old, current *catalog.OperatorClass) (routine.GinProfile, bool, error) {
	prior, profiled, err := routine.ResolveGinProfile(before, old)
	if err != nil {
		return routine.GinProfile{}, false, err
	}
	next, nextProfiled, err := routine.ResolveGinProfile(after, current)
	if err != nil {
		return routine.GinProfile{}, false, err
	}
	if profiled != nextProfiled || prior.Family != next.Family || prior.Input != next.Input || prior.Intarray != next.Intarray ||
		!slices.Equal(prior.Supports, next.Supports) || !slices.Equal(prior.Strategies, next.Strategies) {
		return routine.GinProfile{}, false, fmt.Errorf("stuntgres: GIN transition changed declared profile")
	}
	return prior, profiled, nil
}

// Only an actual owning extension's schema transition can transport changed
// intarray callable generations and the reminted probe-only query_int formal.
type ginIntarraySchemaMove struct {
	installation   *catalog.Installation
	source, target ids.ObjectAddress
}

func ginIntarrayPresentationMove(before, after catalog.Read, oldClass, newClass *catalog.OperatorClass, oldFamily, newFamily *catalog.OperatorFamily, query ids.OID) (ginIntarraySchemaMove, error) {
	var move ginIntarraySchemaMove
	fail := func() (ginIntarraySchemaMove, error) {
		return ginIntarraySchemaMove{}, fmt.Errorf("stuntgres: GIN presentation changed intarray schema, callable or query authority")
	}
	if before.CatalogOwner() != after.CatalogOwner() {
		return fail()
	}
	installation := oldClass.Origin.Installation // authenticated by both profile binds
	oldExt, oldOK := before.Extension(installation.Cohort)
	newExt, newOK := after.Extension(installation.Cohort)
	if oldOK && newOK && oldExt.TargetNamespace != newExt.TargetNamespace {
		if oldExt.Installation != installation || newExt.Installation != installation ||
			oldExt.Name() != newExt.Name() || oldExt.Version != newExt.Version || oldExt.Comment != newExt.Comment ||
			oldExt.Owner != newExt.Owner || oldExt.Revision() >= newExt.Revision() || !slices.Equal(oldExt.Members, newExt.Members) {
			return fail()
		}
		move = ginIntarraySchemaMove{installation, oldExt.TargetNamespace, newExt.TargetNamespace}
		if !move.preservesOrDetached(before, after, oldClass, newClass) || oldClass.Owner != newClass.Owner ||
			oldFamily.Origin != nil && !move.preservesOrDetached(before, after, oldFamily, newFamily) ||
			oldFamily.Origin == nil && oldFamily != newFamily ||
			oldFamily.Owner != newFamily.Owner {
			return fail()
		}
	}
	address := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: query}
	old, oldOK := before.Type(address)
	current, currentOK := after.Type(address)
	if !oldOK || !currentOK || old.Origin == nil || current.Origin != old.Origin ||
		old.Origin.Installation != installation || old.Origin.Declaration != 0 ||
		extension.ValidateTypeOrigin(before, old) != nil || extension.ValidateTypeOrigin(after, current) != nil {
		return fail()
	}
	if old.SQLType != current.SQLType {
		if !move.permitsQueryIdentity(before, after, old, current) ||
			!ginQueryTypeSpelling(before, old) || !ginQueryTypeSpelling(after, current) ||
			old.Owner != current.Owner || old.Comment != current.Comment || old.Dimensions != current.Dimensions ||
			old.ACLSyntheticDefault != current.ACLSyntheticDefault || !authorization.EqualACL(old.ACL, current.ACL) ||
			old.OwningRelation != current.OwningRelation || old.DomainPlanStamp != current.DomainPlanStamp ||
			len(old.DomainChecks) != 0 || len(current.DomainChecks) != 0 || old.DomainNotNull != current.DomainNotNull ||
			old.DomainDefault != current.DomainDefault || old.DomainDefaultOwn != current.DomainDefaultOwn ||
			old.DomainDefaultText != current.DomainDefaultText {
			return fail()
		}
	} else if move.installation != nil && !move.unchangedDetached(before, after, old, current) {
		return fail()
	}
	return move, nil
}

func ginQueryTypeSpelling(view catalog.Read, typ *catalog.Type) bool {
	namespace, ok := view.Namespace(typ.Namespace())
	return ok && typ.SQLType.SQLName() == catalog.DependencyIdentifier(namespace.Name())+"."+catalog.DependencyIdentifier(typ.Name())
}

func (m ginIntarraySchemaMove) permitsQueryIdentity(before, after catalog.Read, old, current *catalog.Type) bool {
	if m.installation != nil {
		return m.preservesMember(before, after, old, current)
	}
	// A standalone rename retains the namespace, exact sealed codec kind and
	// reciprocal membership. A same-spelling descriptor substitution is not
	// a rename and never acquires the retained root's authority.
	return old.Namespace() == current.Namespace() && old.Name() != current.Name() &&
		old.Revision() < current.Revision() && old.Extension == current.Extension &&
		catalog.ValidateExtensionMembership(before, old) == nil && catalog.ValidateExtensionMembership(after, current) == nil
}

func (m ginIntarraySchemaMove) unchangedDetached(before, after catalog.Read, old, current catalog.Descriptor) bool {
	return m.installation != nil && old == current &&
		catalog.ExtensionMembership(old) == (ids.ObjectAddress{}) &&
		catalog.ValidateExtensionMembership(before, old) == nil &&
		catalog.ValidateExtensionMembership(after, current) == nil
}

func (m ginIntarraySchemaMove) preservesOrDetached(before, after catalog.Read, old, current catalog.Descriptor) bool {
	return m.preservesMember(before, after, old, current) || m.unchangedDetached(before, after, old, current)
}

func (m ginIntarraySchemaMove) preservesMember(before, after catalog.Read, old, current catalog.Descriptor) bool {
	return m.installation != nil &&
		old.Address() == current.Address() && old.Namespace() == m.source && current.Namespace() == m.target &&
		old.Name() == current.Name() && old.Revision() < current.Revision() &&
		catalog.SameInstallation(old, m.installation) && catalog.DescriptorOrigin(old) == catalog.DescriptorOrigin(current) &&
		catalog.ExtensionMembership(old) == m.installation.Cohort && catalog.ExtensionMembership(current) == m.installation.Cohort &&
		catalog.ValidateExtensionMembership(before, old) == nil && catalog.ValidateExtensionMembership(after, current) == nil
}

// Native installation replay reattaches sealed declarations after rebuilding
// their consumers. Accept only the reciprocal single-member change of the
// original installation, not a substituted revision, seal or extension.
func ginIntarrayMembershipChange(before, after catalog.Read, old, current catalog.Descriptor) bool {
	oldMember, newMember := catalog.ExtensionMembership(old), catalog.ExtensionMembership(current)
	if oldMember == newMember || before.CatalogOwner() != after.CatalogOwner() ||
		old.Address() != current.Address() || old.Namespace() != current.Namespace() ||
		old.Name() != current.Name() || old.Revision() >= current.Revision() {
		return false
	}
	origin := catalog.DescriptorOrigin(old)
	if !origin.Valid(old.Address()) || origin != catalog.DescriptorOrigin(current) ||
		origin.Installation.Implementation != extension.StockIntarray {
		return false
	}
	cohort := origin.Installation.Cohort
	attached := oldMember == cohort && newMember == (ids.ObjectAddress{})
	if !attached && (oldMember != (ids.ObjectAddress{}) || newMember != cohort) {
		return false
	}
	prior, priorOK := before.Extension(cohort)
	next, nextOK := after.Extension(cohort)
	if !priorOK || !nextOK || prior.Installation != origin.Installation ||
		!catalog.MembershipRevision(prior, next) || prior.Revision() >= next.Revision() {
		return false
	}
	detached, joined := prior.Members, next.Members
	if attached {
		detached, joined = joined, detached
	}
	at := slices.Index(joined, old.Address())
	return at >= 0 && len(joined) == len(detached)+1 &&
		slices.Equal(joined[:at], detached[:at]) && slices.Equal(joined[at+1:], detached[at:])
}

func (m ginIntarraySchemaMove) preservesProcedure(before, after catalog.Read, old, current *catalog.Procedure) bool {
	if m.unchangedDetached(before, after, old, current) {
		return true
	}
	return (m.preservesMember(before, after, old, current) ||
		m.installation == nil && ginIntarrayMembershipChange(before, after, old, current)) &&
		routine.SameRoutineDeclaration(current, old) && old.Owner == current.Owner &&
		old.Comment == current.Comment && authorization.EqualACL(old.ACL, current.ACL)
}

func (m ginIntarraySchemaMove) preservesSearch(before, after catalog.Read, address ids.ObjectAddress, intarray bool) bool {
	a, b := before.Get(address), after.Get(address)
	if !intarray {
		return a == b
	}
	old, ok := a.(*catalog.Operator)
	current, currentOK := b.(*catalog.Operator)
	if !ok || !currentOK {
		return false
	}
	if old.Origin == nil {
		return old == current && !ginPresentationObjectChanged(before, after, ids.ProcedureClassID, old.Function)
	}
	if m.installation != nil {
		if !m.preservesOrDetached(before, after, old, current) {
			return false
		}
	} else if old != current && !ginIntarrayMembershipChange(before, after, old, current) {
		return false
	}
	compare := *current
	compare.ObjectNamespace, compare.ObjectRevision = old.ObjectNamespace, old.ObjectRevision
	compare.Extension = old.Extension
	if compare != *old {
		return false
	}
	backer := ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: old.Function}
	oldRoutine, oldOK := before.Procedure(backer)
	newRoutine, newOK := after.Procedure(backer)
	return oldOK && newOK && (m.installation == nil && oldRoutine == newRoutine ||
		m.preservesProcedure(before, after, oldRoutine, newRoutine))
}

// Both captures have passed provider validation. The original sealed recipe
// must still be the same one; metadata transport does not authorize execution.
func ginPresentationProcedure(before, after catalog.Read, address ids.ObjectAddress, hstore bool, move ginIntarraySchemaMove) bool {
	a, b := before.Get(address), after.Get(address)
	if a == b && move.installation == nil {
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
	if old.Implementation == extension.StockIntarray {
		return move.preservesProcedure(before, after, old, current)
	}
	if a == b {
		return true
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
