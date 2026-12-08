package extension

import (
	"context"
	"slices"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

func remapInstallation(
	i *catalog.Installation,
	mapping map[ids.ObjectAddress]ids.ObjectAddress,
	canonical func(catalog.Descriptor) (catalog.Descriptor, error),
) (*catalog.Installation, error) {
	// Remapping must never turn an unsealed input into installation authority.
	// Retain its invalid provenance so the normal candidate validation rejects it.
	if i == nil || !i.Valid() {
		return i, nil
	}
	cohort := i.Cohort
	if next, ok := mapping[cohort]; ok {
		cohort = next
	}
	var members []ids.ObjectAddress
	for n, a := range i.Members {
		next := a
		if mapped, ok := mapping[a]; ok {
			next = mapped
		}
		if next != a && members == nil {
			members = slices.Clone(i.Members)
		}
		if members != nil {
			members[n] = next
		}
	}
	var declarations []catalog.Descriptor
	for n, d := range i.Declarations {
		next, err := canonical(d)
		if err != nil {
			return nil, err
		}
		if next != d && declarations == nil {
			declarations = slices.Clone(i.Declarations)
		}
		if declarations != nil {
			declarations[n] = next
		}
	}
	familyMembers, familyChanged := i.FamilyMembers, false
	if len(i.FamilyMembers) != 0 {
		familyMembers = make(map[ids.ObjectAddress]catalog.Descriptor, len(i.FamilyMembers))
		for _, d := range i.FamilyMembers {
			next := catalog.RemapOperatorFamily(d, mapping)
			familyMembers[next.Address()] = next
			familyChanged = familyChanged || next != d
		}
	}
	if cohort == i.Cohort && members == nil && declarations == nil && !familyChanged {
		return i, nil
	}
	if members == nil {
		members = i.Members
	}
	if declarations == nil {
		declarations = i.Declarations
	}
	next := catalog.NewInstallation(cohort, i.Provider, i.Version, i.Implementation, members)
	next.Declarations, next.FamilyMembers = declarations, familyMembers
	return next, nil
}

// DescriptorRemapper shares immutable installation recipes across one imported
// graph. Unchanged recipes/descriptors retain exact backing; no SQL labels or
// current member offsets participate in the remap.
func DescriptorRemapper(ctx context.Context, mapping map[ids.ObjectAddress]ids.ObjectAddress) func(catalog.Descriptor) (catalog.Descriptor, error) {
	if len(mapping) == 0 {
		return func(d catalog.Descriptor) (catalog.Descriptor, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return d, nil
		}
	}
	installations := make(map[*catalog.Installation]*catalog.Installation)
	types := sqltype.LookupIdentityRemapper(func(id sqltype.ID) sqltype.ID {
		if next, ok := mapping[ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(id)}]; ok {
			return sqltype.ID(next.ObjectID)
		}
		return id
	})
	body := declarationBodyRemapper(ctx, mapping, types)
	canonical := canonicalDeclarationRemapper(mapping, body, types)
	return func(d catalog.Descriptor) (catalog.Descriptor, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var failure error
		installation := func(i *catalog.Installation) *catalog.Installation {
			if i == nil {
				return nil
			}
			if next, ok := installations[i]; ok {
				return next
			}
			next, err := remapInstallation(i, mapping, canonical)
			if err != nil {
				failure = err
				return nil
			}
			installations[i] = next
			return next
		}
		next := remapDescriptor(d, mapping, installation)
		if failure != nil {
			return nil, failure
		}
		next, err := remapDeclarationBody(next, body)
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return next, nil
	}
}

// RemapDescriptor handles a single descriptor. Graph owners use the shared
// DescriptorRemapper so every declaration retains one immutable recipe backing.
func RemapDescriptor(ctx context.Context, d catalog.Descriptor, mapping map[ids.ObjectAddress]ids.ObjectAddress) (catalog.Descriptor, error) {
	return DescriptorRemapper(ctx, mapping)(d)
}
