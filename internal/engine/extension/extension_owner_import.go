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
	invalid := func() (bool, error) { return false, fmt.Errorf("stuntgres: invalid extension owner metadata") }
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
			return invalid()
		}
	}
	for addr := range view.ExtensionClaims() {
		if !indexed[addr] {
			if !indexDescriptor(view.Get(addr)) {
				return invalid()
			}
		}
	}
	replacements := map[ids.ObjectAddress]catalog.Descriptor{}
	seen := map[ids.ObjectAddress]bool{}
	cohorts := map[ids.ObjectAddress]bool{}
	for _, record := range records {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		implementation, ok := view.CatalogOwner().Extensions[record.Name]
		if !ok || !implementation.Versions().CanInstall(record.Version) {
			return invalid()
		}
		countedImplementation, count := countedOwnerRelease(record.Name, record.Version)
		stockCube := countedImplementation == StockCube && implementation == StockCube
		stockLtree := countedImplementation == StockLtree && implementation == StockLtree
		stockSeg := implementation == StockSeg && record.Name == "seg" && record.Version == StockSeg.control.Version
		stockIntarray := implementation == StockIntarray && record.Name == "intarray" && record.Version == StockIntarray.control.Version
		if record.Declarations != 0 &&
			!(implementation == countedImplementation && record.Declarations == count) &&
			!(stockSeg && validSegMemberCount(record.Declarations)) &&
			!(stockIntarray && ValidIntarrayMemberCount(record.Declarations)) {
			return invalid()
		}
		var ext *catalog.Extension
		if record.Present {
			ext, ok = view.Extension(view.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: record.Name}))
			if !ok || ext.Version != record.Version || stockIntarray && !ext.Installation.Valid() {
				return invalid()
			}
			ns, ok := view.Namespace(ext.TargetNamespace)
			if !ok || ns.Name() != record.Schema {
				return invalid()
			}
			owner, ok := roles.Lookup(record.Owner)
			if !ok {
				return invalid()
			}
			if ext.Owner != owner.Ref {
				n := *ext
				n.Owner = owner.Ref
				replacements[ext.Address()] = &n
			}
		} else if record.Owner != "" || record.Schema != "" {
			return invalid()
		}
		legacyCube := stockCube && ext != nil && record.Declarations == 0
		legacyLtree := stockLtree && record.Declarations == 0
		legacySeg := stockSeg && ext != nil && record.Declarations == 0
		var ltreeInstallation *catalog.Installation
		if stockLtree && ext != nil {
			if err := validateInstallationHeader(view, ext, StockLtree); err != nil {
				return invalid()
			}
			ltreeInstallation = ext.Installation
		}
		var segInstallation *catalog.Installation
		if stockSeg && ext != nil {
			segInstallation = ext.Installation
			if !segInstallation.Valid() || segInstallation.Cohort != ext.Address() {
				return invalid()
			}
		}
		legacyIntarray := stockIntarray && record.Declarations == 0
		if stockIntarray && ext != nil && !legacyIntarray && record.Declarations != len(ext.Installation.Members) {
			return invalid()
		}
		var cohort ids.ObjectAddress
		declarations := map[string]bool{}
		ordinary := map[ids.ObjectAddress]bool{}
		for _, member := range record.Members {
			if !validOwnerIdentity(member) {
				return invalid()
			}
			if replay && member.Declaration == nil {
				if legacyLtree && catalog.DescriptorOrigin(identities[ownerIdentityKey(member)]) != nil {
					return invalid()
				}
				continue // Ordinary SQL creators have not necessarily run yet.
			}
			d := identities[ownerIdentityKey(member)]
			if d == nil || seen[d.Address()] {
				return invalid()
			}
			seen[d.Address()] = true
			membership := catalog.ExtensionMembership(d)
			if !replay && member.Extension == "" {
				if membership != (ids.ObjectAddress{}) {
					return invalid()
				}
			} else if !replay {
				current, ok := view.Extension(membership)
				if !ok || current.Name() != member.Extension {
					return invalid()
				}
			}
			origin := catalog.DescriptorOrigin(d)
			if member.Declaration == nil {
				if origin != nil || ext == nil || membership != ext.Address() || member.Version != "" || member.Owner != "" || member.ACL != nil {
					return invalid()
				}
				ordinary[d.Address()] = true
				continue
			}
			if legacyCube && *member.Declaration >= cubeGiSTProcedureStart ||
				legacyLtree && *member.Declaration >= LtreeGiSTStorageTypeSlot ||
				legacyIntarray && *member.Declaration >= intarrayGiSTProcedureStart ||
				legacySeg && *member.Declaration >= segGiSTProcedureStart {
				return invalid()
			}
			declarationKey := fmt.Sprint(member.Version, ":", *member.Declaration)
			if !origin.Valid(d.Address()) ||
				origin.Installation.Provider != record.Name ||
				origin.Installation.Version != member.Version ||
				origin.Installation.Implementation != implementation ||
				origin.Declaration != *member.Declaration ||
				declarations[declarationKey] {
				return invalid()
			}
			if stockLtree {
				if ltreeInstallation == nil {
					ltreeInstallation = origin.Installation
				}
				if origin.Installation != ltreeInstallation {
					return invalid()
				}
			}
			if stockSeg {
				if segInstallation == nil {
					segInstallation = origin.Installation
				} else if segInstallation != origin.Installation {
					return invalid()
				}
			}
			if stockIntarray && !legacyIntarray && record.Declarations != len(origin.Installation.Members) {
				return invalid()
			}
			declarations[declarationKey] = true
			if cohort == (ids.ObjectAddress{}) {
				cohort = origin.Installation.Cohort
			} else if cohort != origin.Installation.Cohort {
				return invalid()
			}
			if err := validateInstalledDeclaration(view, d); err != nil {
				return false, err
			}
			if stockLtree && (origin.Declaration == LtreeGiSTClassSlot || origin.Declaration == LtreeArrayGiSTClassSlot) {
				class, ok := d.(*catalog.OperatorClass)
				if !ok {
					return invalid()
				}
				family, _ := view.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: class.Family})
				if ValidateLtreeGiSTClassBindings(view, class, family) != nil {
					return invalid()
				}
			}
			principal, oldACL, _ := access.DescriptorACL(d)
			if principal == (authorization.PrincipalRef{}) {
				if member.Owner != "" || member.ACL != nil {
					return invalid()
				}
				continue
			}
			owner, ok := roles.Lookup(member.Owner)
			if !ok {
				return false, fmt.Errorf("stuntgres: extension member owner %q does not exist", member.Owner)
			}
			acl := authorization.SchemaACLOwner(oldACL, principal, owner.Ref)
			if member.ACL != nil {
				var err error
				acl, err = restoreMemberACL(roles, member.ACL)
				if err != nil {
					return false, err
				}
				if err := authorization.ValidateACL(roles, acl, access.ClassPrivileges(d)); err != nil {
					return false, err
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
					return false, err
				}
				replacements[d.Address()] = n
			}
			if typ, ok := d.(*catalog.Type); ok && (record.Name == "tablefunc" || record.Name == "dblink") && typ.SQLType.IsComposite() {
				relation, ok := view.Relation(typ.OwningRelation)
				if !ok || relation.RowType != typ.SQLType.ID() || relation.Owner != typ.Owner {
					return invalid()
				}
				if relation.Owner != owner.Ref {
					backing := *relation
					backing.Owner = owner.Ref
					replacements[backing.Address()] = &backing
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
						replacements[array.Address()] = &mapped
					}
				}
			}
		}
		if stockSeg {
			if _, ok := segGiSTClassDeclaration(segInstallation); !ok ||
				record.Declarations != 0 && record.Declarations != len(segInstallation.Members) ||
				record.Declarations == 0 && (ext == nil || len(segInstallation.Members) != SegMemberCount) {
				return invalid()
			}
		}
		if ext != nil {
			if cohort == (ids.ObjectAddress{}) {
				cohort = ext.Installation.Cohort
			}
			if ext.Installation.Cohort != cohort {
				return invalid()
			}
			if !replay {
				if err := catalog.ValidateExtensionMembership(view, ext); err != nil {
					return invalid()
				}
				for _, a := range ext.Members {
					d := view.Get(a)
					if catalog.DescriptorOrigin(d) == nil && !ordinary[a] {
						return invalid()
					}
				}
			}
		}
		if cohort == (ids.ObjectAddress{}) || cohorts[cohort] {
			return invalid()
		}
		cohorts[cohort] = true
		if legacyCube {
			// Only the installer can supply the entire appended suffix for a
			// predecessor. The normal scan still requires every old survivor.
			if err := validateLegacyCubeGiST(view, ext); err != nil {
				return invalid()
			}
			for _, a := range ext.Installation.Members[cubeGiSTProcedureStart:CubeMemberCount] {
				if seen[a] {
					return invalid()
				}
				seen[a] = true
			}
		}
		if legacySeg {
			// Validate the omitted installer declarations in this candidate,
			// including at final import after all SQL has run.
			if err := validateLegacySegGiST(view, ext); err != nil {
				return invalid()
			}
			for _, a := range ext.Installation.Members[segGiSTProcedureStart:] {
				if seen[a] {
					return invalid()
				}
				seen[a] = true
			}
		}
		if stockLtree {
			if !ltreeInstallation.Valid() || ltreeInstallation.Version != record.Version ||
				len(ltreeInstallation.Members) != LtreeMemberCount {
				return invalid()
			}
			if ext == nil {
				if _, present := view.Extension(ltreeInstallation.Cohort); present {
					return invalid()
				}
			}
			if legacyLtree && ext != nil {
				// The current installer supplies the entire appended suffix;
				// the record must describe all surviving predecessor members.
				if err := validateLegacyLtreeGiST(view, ext); err != nil {
					return invalid()
				}
				for _, a := range ltreeInstallation.Members[LtreeGiSTStorageTypeSlot:] {
					if seen[a] {
						return invalid()
					}
					seen[a] = true
				}
			} else if legacyLtree {
				// A retired uncounted predecessor has no installer to supply an
				// implicit suffix and must not retain any appended GiST member.
				for _, a := range ltreeInstallation.Members[LtreeGiSTStorageTypeSlot:] {
					if view.Get(a) != nil {
						return invalid()
					}
				}
			}
			for slot, a := range ltreeInstallation.Members {
				if d := view.Get(a); d != nil {
					origin := catalog.DescriptorOrigin(d)
					if !seen[a] || !origin.Valid(a) || origin.Installation != ltreeInstallation || origin.Declaration != slot {
						return invalid()
					}
				}
			}
		}
		if legacyIntarray && ext != nil {
			// A genuine uncounted predecessor cannot name any new GiST or GIN role.
			// Only the exact complete live installer suffix may be implicit.
			if err := validateLegacyIntarrayGiST(view, ext); err != nil {
				return invalid()
			}
			if err := validateLegacyIntarrayGIN(view, ext); err != nil {
				return invalid()
			}
			for _, a := range ext.Installation.Members[intarrayGiSTProcedureStart:] {
				if seen[a] {
					return invalid()
				}
				seen[a] = true
			}
		}
		// Missing survivor entries cannot silently erase authority or membership.
		for _, d := range view.Descriptors() {
			origin := catalog.DescriptorOrigin(d)
			if origin.Valid(d.Address()) && origin.Installation.Cohort == cohort && !seen[d.Address()] {
				return invalid()
			}
		}
	}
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
				return invalid()
			}
		}
		if typ.SQLType.IsArray() {
			base, ok := prospective(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(typ.SQLType.Element().ID())}).(*catalog.Type)
			if !ok || base.Owner != typ.Owner {
				return invalid()
			}
		}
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

func validateLegacyIntarrayGIN(view catalog.Read, ext *catalog.Extension) error {
	if err := validateInstallationHeader(view, ext, StockIntarray); err != nil {
		return err
	}
	i := ext.Installation
	if !ValidIntarrayMemberCount(len(i.Members)) {
		return InvalidProviderDescriptor()
	}
	class, ok := view.OperatorClass(i.Members[IntarrayGINClassSlot].ObjectID)
	if !ok || !intarrayInstalledRole(class, i, IntarrayGINClassSlot) {
		return InvalidProviderDescriptor()
	}
	if _, err := intarrayGINClassBindings(view, class, ext); err != nil {
		return err
	}
	for slot := IntarrayGINQueryExtractSlot; slot < len(i.Members); slot++ {
		live, released := view.Get(i.Members[slot]), i.Declarations[slot]
		if released == nil || !intarrayInstalledRole(live, i, slot) || catalog.ExtensionMembership(live) != ext.Address() ||
			live.Namespace() != ext.TargetNamespace || live.Name() != released.Name() {
			return InvalidProviderDescriptor()
		}
		owner, acl, _ := access.DescriptorACL(live)
		releasedOwner, releasedACL, _ := access.DescriptorACL(released)
		if owner != releasedOwner || !authorization.EqualACL(acl, releasedACL) {
			return InvalidProviderDescriptor()
		}
		if p, ok := live.(*catalog.Procedure); ok {
			r, ok := released.(*catalog.Procedure)
			if !ok || p.Comment != r.Comment || p.Cost != r.Cost || p.Rows != r.Rows || p.Transforms != r.Transforms {
				return InvalidProviderDescriptor()
			}
		}
	}
	return nil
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
