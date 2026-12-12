package extension

import (
	"fmt"
	"slices"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

func invalidSegGiSTBinding() error {
	return fmt.Errorf("stuntgres: invalid installed seg GiST class binding")
}

func segGiSTClassDeclaration(i *catalog.Installation) (*catalog.OperatorClass, bool) {
	if !i.Valid() || i.Provider != "seg" || i.Version != StockSeg.control.Version ||
		i.Implementation != StockSeg || !validSegMemberCount(len(i.Members)) {
		return nil, false
	}
	slot := len(i.Members) - 1
	class, ok := i.Declarations[slot].(*catalog.OperatorClass)
	address := i.Members[slot]
	if !ok || class == nil || class.Address() != address || class.Origin != nil ||
		address.ClassID != ids.OperatorClassCatalogID || address.ObjectID == 0 || address.SubID != 0 ||
		class.Method != segGiSTMethodOID || class.StorageType != 0 || !class.Default || class.Family == 0 ||
		class.InputType == 0 || i.Members[0] != (ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: class.InputType}) {
		return nil, false
	}
	if len(i.Members) == SegMemberCount {
		family, ok := i.Declarations[segGiSTFamilySlot].(*catalog.OperatorFamily)
		address := ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: class.Family}
		if !ok || family == nil || family.Address() != address || i.Members[segGiSTFamilySlot] != address ||
			family.Origin != nil || family.Method != class.Method {
			return nil, false
		}
	}
	return class, true
}

// ValidateSegGiSTClassBindings authenticates the released class without
// imposing its recipe on ordinary classes. A sealed family or input type can
// identify the installed class even if its own origin has been stripped.
func ValidateSegGiSTClassBindings(v catalog.Read, class *catalog.OperatorClass, family *catalog.OperatorFamily) error {
	if class.Origin != nil && class.Origin.Installation != nil && class.Origin.Installation.Implementation == StockSeg {
		return validateSegGiSTClassBindings(v, class, family, false)
	}
	if family != nil && segGiSTClassClaimedBy(class, family, segGiSTFamilySlot) {
		return invalidSegGiSTBinding()
	}
	if base, ok := v.Type(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: class.InputType}); ok &&
		segGiSTClassClaimedBy(class, base, 0) {
		return invalidSegGiSTBinding()
	}
	return nil
}

func segGiSTClassClaimedBy(class *catalog.OperatorClass, d catalog.Descriptor, slot int) bool {
	i, ok := catalog.OriginInstallation(d)
	if !ok || catalog.DescriptorOrigin(d).Declaration != slot {
		return false
	}
	original, ok := segGiSTClassDeclaration(i)
	return ok && original.Address() == class.Address()
}

func segGiSTDeclaration(d catalog.Descriptor, installation *catalog.Installation, slot int) bool {
	origin := catalog.DescriptorOrigin(d)
	return origin != nil && origin.Installation == installation && origin.Declaration == slot && origin.Valid(d.Address())
}

func validateSegGiSTClassBindings(v catalog.Read, class *catalog.OperatorClass, family *catalog.OperatorFamily, fresh bool) error {
	installation, _ := catalog.OriginInstallation(class)
	original, ok := segGiSTClassDeclaration(installation)
	if !ok || (!fresh && len(installation.FamilyMembers) != segGiSTFamilyMemberCount) ||
		class.Address() != original.Address() || class.Origin.Declaration != len(installation.Members)-1 ||
		v.Get(class.Address()) != class || class.Method != original.Method || class.Family != original.Family ||
		class.InputType != original.InputType || class.StorageType != original.StorageType || class.Default != original.Default {
		return invalidSegGiSTBinding()
	}
	if ext, exists := v.Extension(installation.Cohort); exists &&
		(ext.Installation != installation || ext.Name() != installation.Provider || ext.Version != installation.Version) {
		return invalidSegGiSTBinding()
	}
	method, ok := v.AccessMethod(class.Method)
	if !ok || method.Native != catalog.GistAccessMethod {
		return invalidSegGiSTBinding()
	}
	if err := (catalog.AccessMethodProvider{}).Validate(v, method); err != nil {
		return err
	}
	if err := (catalog.OperatorClassProvider{}).Validate(v, class); err != nil {
		return err
	}
	familyAddress := ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: original.Family}
	if family == nil || family.Address() != familyAddress || v.Get(familyAddress) != family || family.Method != original.Method {
		return invalidSegGiSTBinding()
	}
	if len(installation.Members) == SegMemberCount && !segGiSTDeclaration(family, installation, segGiSTFamilySlot) ||
		len(installation.Members) == segReusedFamilyMemberCount && family.Origin != nil {
		return invalidSegGiSTBinding()
	}
	if err := (catalog.OperatorFamilyProvider{Class: ids.OperatorFamilyClassID}).Validate(v, family); err != nil {
		return err
	}
	base, ok := v.Type(installation.Members[0])
	if !ok || base.SQLType == nil || ids.OID(base.SQLType.ID()) != class.InputType || base.Address().ObjectID != class.InputType ||
		!segGiSTDeclaration(base, installation, 0) || ValidateTypeOrigin(v, base) != nil {
		return invalidSegGiSTBinding()
	}
	if err := catalog.ValidateExtensionMembership(v, base); err != nil {
		return err
	}
	// Check the class's INTERNAL supports by their indexed keys. Loose
	// strategies can be modified independently after installation.
	for i, spec := range segGiSTSupports {
		slot := segGiSTProcedureStart + i
		address := installation.Members[slot]
		row, ok := v.FamilySupport(class.Family, class.InputType, class.InputType, spec.number)
		if !ok || row.Family != class.Family || row.Left != class.InputType || row.Right != class.InputType ||
			row.Number != spec.number || row.Function != address.ObjectID || row.InternalOwner != class.Address() || !row.CatalogVisible {
			return invalidSegGiSTBinding()
		}
		if a := row.Address(); a.ClassID != ids.AccessMethodProcedureClassID || a.ObjectID == 0 || a.SubID != 0 || row.Revision() == 0 || v.Get(a) != row {
			return invalidSegGiSTBinding()
		}
		proc, ok := v.Procedure(address)
		if !ok || !segGiSTDeclaration(proc, installation, slot) {
			return invalidSegGiSTBinding()
		}
		if _, err := ProcedureSymbol(v, proc); err != nil {
			return err
		}
		if fresh {
			installation.FamilyMembers[row.Address()] = row
		} else if !catalog.SameOperatorFamilyMember(row, installation.FamilyMembers[row.Address()]) {
			return invalidSegGiSTBinding()
		}
	}
	return nil
}

// Full inventory and installer placement are required at recipe admission and
// when an older record leaves the entire installer-created suffix unlisted.
func validateSegGiSTRecipe(v catalog.Read, ext *catalog.Extension, predecessorReplay bool) error {
	installation := ext.Installation
	original, ok := segGiSTClassDeclaration(installation)
	if !ok || predecessorReplay && len(installation.Members) != SegMemberCount {
		return invalidSegGiSTBinding()
	}
	members := installation.Members
	class, ok := v.OperatorClass(original.Address().ObjectID)
	if !ok || !segGiSTDeclaration(class, installation, len(members)-1) {
		return invalidSegGiSTBinding()
	}
	family, _ := v.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: original.Family})
	if err := validateSegGiSTClassBindings(v, class, family, !predecessorReplay); err != nil {
		return err
	}
	if class.Name() != segGiSTClassName || family.Name() != segGiSTClassName || family.Namespace() != ext.TargetNamespace {
		return invalidSegGiSTBinding()
	}
	for i, spec := range segGiSTSupports {
		proc, _ := v.Procedure(members[segGiSTProcedureStart+i])
		if proc.Name() != spec.name {
			return invalidSegGiSTBinding()
		}
	}
	for slot := segGiSTProcedureStart; slot < len(members); slot++ {
		live, released := v.Get(members[slot]), installation.Declarations[slot]
		if live.Namespace() != ext.TargetNamespace || catalog.ExtensionMembership(live) != ext.Address() {
			return invalidSegGiSTBinding()
		}
		owner, acl, _ := access.DescriptorACL(live)
		releasedOwner, releasedACL, _ := access.DescriptorACL(released)
		if owner != releasedOwner || acl.Explicit != releasedACL.Explicit || !slices.Equal(acl.Entries, releasedACL.Entries) {
			return invalidSegGiSTBinding()
		}
		if proc, ok := live.(*catalog.Procedure); ok {
			original := released.(*catalog.Procedure)
			if proc.Comment != original.Comment || proc.Parallel != original.Parallel || proc.Cost != original.Cost ||
				proc.Rows != original.Rows || proc.Transforms != original.Transforms {
				return invalidSegGiSTBinding()
			}
		}
	}
	return validateSegGiSTStrategies(v, installation, class, predecessorReplay)
}

func validateSegGiSTStrategies(v catalog.Read, installation *catalog.Installation, class *catalog.OperatorClass, predecessorReplay bool) error {
	expected := len(segGiSTOperatorSlots)
	for i, slot := range segGiSTOperatorSlots {
		number := int16(i + 1)
		address := installation.Members[slot]
		op, exists := v.Operator(address)
		row, ok := v.FamilyOperator(class.Family, class.InputType, class.InputType, number, 's')
		// The predecessor could DROP an operator; the new AUTO member
		// then disappears too. A surviving operator still requires its row.
		if predecessorReplay && !ok && v.Get(address) == nil {
			expected--
			continue
		}
		if !ok || row.Family != class.Family || row.Left != class.InputType || row.Right != class.InputType ||
			row.Number != number || row.Purpose != 's' || row.Method != class.Method || row.SortFamily != 0 ||
			row.Operator != address.ObjectID || row.InternalOwner != (ids.ObjectAddress{}) || v.Get(row.Address()) != row {
			return invalidSegGiSTBinding()
		}
		if err := ValidateProviderHeader(v, row, ids.AccessMethodOperatorClassID); err != nil {
			return err
		}
		if !exists || !segGiSTDeclaration(op, installation, slot) || op.Left != class.InputType || op.Right != class.InputType ||
			op.Result != ids.OID(sqltype.Bool) || op.Function != installation.Members[segIntervalProcedureStart+slot-segIntervalOperatorStart].ObjectID {
			return invalidSegGiSTBinding()
		}
		if !predecessorReplay {
			installation.FamilyMembers[row.Address()] = row
		}
	}
	if len(installation.Members) == segReusedFamilyMemberCount {
		return nil // Ordinary families may already contain unrelated rows.
	}
	// Typed lookups cannot see extra rows at other type pairs or purposes.
	operators, supports := 0, 0
	for _, d := range v.Descriptors() {
		switch row := d.(type) {
		case *catalog.OperatorFamilyOperator:
			if row.Family == class.Family {
				operators++
			}
		case *catalog.OperatorFamilySupport:
			if row.Family == class.Family {
				supports++
			}
		}
	}
	if operators != expected || supports != len(segGiSTSupports) {
		return invalidSegGiSTBinding()
	}
	return nil
}

func validateLegacySegGiST(v catalog.Read, ext *catalog.Extension) error {
	if err := validateInstallationHeader(v, ext, StockSeg); err != nil {
		return err
	}
	return validateSegGiSTRecipe(v, ext, true)
}
