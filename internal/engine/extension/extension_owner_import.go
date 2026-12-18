package extension

import (
	"context"
	"fmt"
	"slices"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
)

// ImportOwners validates every record against real reconstructed declarations
// before changing even the private candidate. No label manufactures provenance.
func ImportOwners(ctx context.Context, view catalog.Read, roles authorization.Read, records []OwnerRecord) (bool, error) {
	return importOwners(ctx, view, roles, records, false)
}

// ValidateOwnerReplay checks installed declaration authority at its first SQL
// OWNER use, after installation identities are final but before ordinary objects
// and final symbolic membership exist. It shares the complete import validator;
// it never changes even the private candidate. ImportOwners must still run after
// all statements to validate ordinary targets, current membership and coverage.
func ValidateOwnerReplay(ctx context.Context, view catalog.Read, roles authorization.Read, records []OwnerRecord) error {
	_, err := importOwners(ctx, view, roles, records, true)
	return err
}

func importOwners(ctx context.Context, view catalog.Read, roles authorization.Read, records []OwnerRecord, replay bool) (bool, error) {
	if len(records) == 0 {
		return false, nil
	}
	if view.State() == nil || view.CatalogOwner() == nil || !roles.BelongsTo(view.CatalogOwner().Principals) {
		return false, fmt.Errorf("stuntgres: invalid extension owner import authority")
	}
	identities, ok := extensionOwnerIdentityIndex(view)
	if !ok {
		return false, invalidOwnerMetadataError()
	}
	replacements := map[ids.ObjectAddress]catalog.Descriptor{}
	seen := map[ids.ObjectAddress]bool{}
	cohorts := map[ids.ObjectAddress]bool{}
	for _, record := range records {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		state, policy, ok := importOwnerRecordHeader(view, roles, record, replay, replacements, seen)
		if !ok {
			return false, invalidOwnerMetadataError()
		}
		for _, member := range record.Members {
			if err := importOwnerMember(state, policy, identities, member); err != nil {
				return false, err
			}
		}
		if err := validateOwnerRecordTail(view, state, policy, cohorts); err != nil {
			return false, err
		}
	}
	if !validateOwnerReplacementConsistency(view, replacements) {
		return false, invalidOwnerMetadataError()
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if replay {
		return false, nil
	}
	for a, d := range replacements {
		view.State().SetDescriptor(a, d)
	}
	return len(replacements) != 0, nil
}

func invalidOwnerMetadataError() error {
	return fmt.Errorf("stuntgres: invalid extension owner metadata")
}

func importOwnerRecordHeader(view catalog.Read, roles authorization.Read, record OwnerRecord, replay bool, replacements map[ids.ObjectAddress]catalog.Descriptor, seen map[ids.ObjectAddress]bool) (*ownerImportState, ownerImportPolicy, bool) {
	implementation, ok := view.CatalogOwner().Extensions[record.Name]
	if !ok || !implementation.Versions().CanInstall(record.Version) {
		return nil, nil, false
	}
	policy := ownerImportPolicyFor(implementation)
	state := &ownerImportState{
		view: view, roles: roles, record: record, implementation: implementation,
		replay: replay, replacements: replacements, seen: seen,
		declarations: map[string]bool{}, ordinary: map[ids.ObjectAddress]bool{},
	}
	countedImplementation, count, counted := policy.countedRelease(record.Name, record.Version)
	if record.Declarations != 0 &&
		!(counted && implementation == countedImplementation && record.Declarations == count) &&
		!policy.validDeclarationCount(state, record.Declarations) {
		return nil, nil, false
	}
	var ext *catalog.Extension
	if record.Present {
		ext, ok = view.Extension(view.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: record.Name}))
		if !ok || ext.Version != record.Version {
			return nil, nil, false
		}
		state.ext = ext
		if !policy.validPresentExtension(state) {
			return nil, nil, false
		}
		ns, ok := view.Namespace(ext.TargetNamespace)
		if !ok || ns.Name() != record.Schema {
			return nil, nil, false
		}
		owner, ok := roles.Lookup(record.Owner)
		if !ok {
			return nil, nil, false
		}
		if ext.Owner != owner.Ref {
			n := *ext
			n.Owner = owner.Ref
			replacements[ext.Address()] = &n
		}
	} else if record.Owner != "" || record.Schema != "" {
		return nil, nil, false
	}
	state.ext = ext
	if !policy.prepareRecord(state) {
		return nil, nil, false
	}
	return state, policy, true
}

func importOwnerMember(state *ownerImportState, policy ownerImportPolicy, identities map[string]catalog.Descriptor, member MemberOwner) error {
	view, roles, record := state.view, state.roles, state.record
	invalid := invalidOwnerMetadataError
	if !validOwnerIdentity(member) {
		return invalid()
	}
	if state.replay && member.Declaration == nil {
		if !policy.validReplayOrdinaryMember(state, identities[ownerIdentityKey(member)]) {
			return invalid()
		}
		return nil // Ordinary SQL creators have not necessarily run yet.
	}
	d := identities[ownerIdentityKey(member)]
	if d == nil || state.seen[d.Address()] {
		return invalid()
	}
	state.seen[d.Address()] = true
	membership := catalog.ExtensionMembership(d)
	if !state.replay && member.Extension == "" {
		if membership != (ids.ObjectAddress{}) {
			return invalid()
		}
	} else if !state.replay {
		current, ok := view.Extension(membership)
		if !ok || current.Name() != member.Extension {
			return invalid()
		}
	}
	origin := catalog.DescriptorOrigin(d)
	if member.Declaration == nil {
		if origin != nil || state.ext == nil || membership != state.ext.Address() || member.Version != "" || member.Owner != "" || member.ACL != nil {
			return invalid()
		}
		state.ordinary[d.Address()] = true
		return nil
	}
	if !policy.validLegacyMember(state, *member.Declaration) {
		return invalid()
	}
	declarationKey := fmt.Sprint(member.Version, ":", *member.Declaration)
	if !origin.Valid(d.Address()) ||
		origin.Installation.Provider != record.Name ||
		origin.Installation.Version != member.Version ||
		origin.Installation.Implementation != state.implementation ||
		origin.Declaration != *member.Declaration ||
		state.declarations[declarationKey] {
		return invalid()
	}
	if !policy.validateMemberOrigin(state, origin) {
		return invalid()
	}
	state.declarations[declarationKey] = true
	if state.cohort == (ids.ObjectAddress{}) {
		state.cohort = origin.Installation.Cohort
	} else if state.cohort != origin.Installation.Cohort {
		return invalid()
	}
	if err := validateInstalledDeclaration(view, d); err != nil {
		return err
	}
	if !policy.validateInstalledMember(state, d, origin) {
		return invalid()
	}
	principal, oldACL, _ := access.DescriptorACL(d)
	if principal == (authorization.PrincipalRef{}) {
		if member.Owner != "" || member.ACL != nil {
			return invalid()
		}
		return nil
	}
	owner, ok := roles.Lookup(member.Owner)
	if !ok {
		return fmt.Errorf("stuntgres: extension member owner %q does not exist", member.Owner)
	}
	acl := authorization.SchemaACLOwner(oldACL, principal, owner.Ref)
	if member.ACL != nil {
		var err error
		acl, err = restoreMemberACL(roles, member.ACL)
		if err != nil {
			return err
		}
		if err := authorization.ValidateACL(roles, acl, access.ClassPrivileges(d)); err != nil {
			return err
		}
	}
	if access.ClassPrivileges(d) != 0 && member.ACL == nil {
		return invalid()
	}
	synthetic := false
	aclShapeChanged := false
	if typ, ok := d.(*catalog.Type); ok {
		synthetic = member.ACL != nil && !member.ACL.Explicit
		aclShapeChanged = synthetic != typ.ACLSyntheticDefault
		if synthetic {
			if typ.ACLSyntheticDefault && principal == owner.Ref {
				acl = oldACL
			} else {
				acl = authorization.DefaultBaseline(owner.Ref, authorization.DefaultTypes, false)
			}
		}
	}
	if principal != owner.Ref || aclShapeChanged || oldACL.Explicit != acl.Explicit || !slices.Equal(oldACL.Entries, acl.Entries) {
		n, err := importMemberAuthority(d, owner.Ref, acl, synthetic)
		if err != nil {
			return err
		}
		state.replacements[d.Address()] = n
	}
	if typ, ok := d.(*catalog.Type); ok && policy.compositeBackingOwnerTransfer(state) && typ.SQLType.IsComposite() {
		relation, ok := view.Relation(typ.OwningRelation)
		if !ok || relation.RowType != typ.SQLType.ID() || relation.Owner != typ.Owner {
			return invalid()
		}
		if relation.Owner != owner.Ref {
			backing := *relation
			backing.Owner = owner.Ref
			state.replacements[backing.Address()] = &backing
		}
	}
	if typ, ok := d.(*catalog.Type); ok && typ.Array != 0 {
		array, ok := view.Type(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(typ.Array)})
		if !ok || !array.SQLType.IsArray() || array.SQLType.Element() != typ.SQLType {
			return invalid()
		}
		// A sealed array has its own mandatory declaration entry. Its
		// explicit requested authority must not be overwritten by an
		// implicit parent-owner transfer, regardless of record order.
		// Only originless generated companions follow the parent here.
		if array.Origin == nil {
			mapped := *array
			mapped.Owner = owner.Ref
			mapped.ACL = authorization.SchemaACLOwner(array.ACL, array.Owner, owner.Ref)
			if array.Owner != mapped.Owner || array.ACL.Explicit != mapped.ACL.Explicit || !slices.Equal(array.ACL.Entries, mapped.ACL.Entries) {
				state.replacements[array.Address()] = &mapped
			}
		}
	}
	return nil
}

func validateOwnerRecordTail(view catalog.Read, state *ownerImportState, policy ownerImportPolicy, cohorts map[ids.ObjectAddress]bool) error {
	if !policy.validateMemberTail(state) {
		return invalidOwnerMetadataError()
	}
	if ext := state.ext; ext != nil {
		if state.cohort == (ids.ObjectAddress{}) {
			state.cohort = ext.Installation.Cohort
		}
		if ext.Installation.Cohort != state.cohort {
			return invalidOwnerMetadataError()
		}
		if !state.replay {
			if err := catalog.ValidateExtensionMembership(view, ext); err != nil {
				return invalidOwnerMetadataError()
			}
			for _, a := range ext.Members {
				d := view.Get(a)
				if catalog.DescriptorOrigin(d) == nil && !state.ordinary[a] {
					return invalidOwnerMetadataError()
				}
			}
		}
	}
	if state.cohort == (ids.ObjectAddress{}) || cohorts[state.cohort] {
		return invalidOwnerMetadataError()
	}
	cohorts[state.cohort] = true
	if !policy.validateLegacyCohort(state) {
		return invalidOwnerMetadataError()
	}
	// Missing survivor entries cannot silently erase authority or membership.
	for _, d := range view.Descriptors() {
		origin := catalog.DescriptorOrigin(d)
		if origin.Valid(d.Address()) && origin.Installation.Cohort == state.cohort && !state.seen[d.Address()] {
			return invalidOwnerMetadataError()
		}
	}
	return nil
}

func extensionOwnerIdentityIndex(view catalog.Read) (map[string]catalog.Descriptor, bool) {
	identities := map[string]catalog.Descriptor{}
	indexed := map[ids.ObjectAddress]bool{}
	indexDescriptor := func(d catalog.Descriptor) bool {
		if d == nil || indexed[d.Address()] {
			return true
		}
		indexed[d.Address()] = true
		m, err := OwnerIdentity(view, d)
		if err == nil {
			key := ownerIdentityKey(m)
			if identities[key] != nil {
				return false
			}
			identities[key] = d
		}
		return true
	}
	for _, d := range view.UnseededDescriptors() {
		if !indexDescriptor(d) {
			return nil, false
		}
	}
	for addr := range view.ExtensionClaims() {
		if !indexed[addr] {
			if !indexDescriptor(view.Get(addr)) {
				return nil, false
			}
		}
	}
	return identities, true
}

func validateOwnerReplacementConsistency(view catalog.Read, replacements map[ids.ObjectAddress]catalog.Descriptor) bool {
	prospective := func(a ids.ObjectAddress) catalog.Descriptor {
		if d := replacements[a]; d != nil {
			return d
		}
		return view.Get(a)
	}
	for _, d := range replacements {
		typ, ok := d.(*catalog.Type)
		if !ok {
			continue
		}
		if typ.Array != 0 {
			array, ok := prospective(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(typ.Array)}).(*catalog.Type)
			if !ok || array.Owner != typ.Owner {
				return false
			}
		}
		if typ.SQLType.IsArray() {
			base, ok := prospective(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(typ.SQLType.Element().ID())}).(*catalog.Type)
			if !ok || base.Owner != typ.Owner {
				return false
			}
		}
	}
	return true
}

func importMemberAuthority(d catalog.Descriptor, owner authorization.PrincipalRef, acl authorization.ACLValue, synthetic bool) (catalog.Descriptor, error) {
	switch d.(type) {
	case *catalog.Procedure, *catalog.ForeignObject, *catalog.Type, *catalog.Language,
		*catalog.Operator, *catalog.OperatorClass, *catalog.OperatorFamily, *catalog.TSDictionary:
	default:
		return nil, fmt.Errorf("stuntgres: unsupported installed member authority")
	}
	next, objectACL, _, _ := catalog.WithOwner(d, owner)
	if objectACL != nil {
		*objectACL = acl
	}
	if typ, ok := next.(*catalog.Type); ok {
		typ.ACLSyntheticDefault = synthetic
	}
	return next, nil
}
