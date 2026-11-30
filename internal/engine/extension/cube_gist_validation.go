package extension

import (
	"fmt"
	"slices"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
)

func invalidCubeGiSTBinding() error {
	return fmt.Errorf("stuntgres: invalid installed cube GiST class binding")
}

// ValidateCubeGiSTClassBindings authenticates the stock class while allowing
// ordinary classes and their normal GiST family bindings. The stock family's
// origin still identifies the released class if its own origin was stripped.
func ValidateCubeGiSTClassBindings(v catalog.Read, class *catalog.OperatorClass, family *catalog.OperatorFamily) error {
	if class.Origin != nil && class.Origin.Installation != nil && class.Origin.Installation.Implementation == StockCube {
		return validateCubeGiSTClassBindings(v, class, family)
	}
	if installation, ok := catalog.OriginInstallation(family); ok &&
		installation.Implementation == StockCube && len(installation.Members) == CubeMemberCount &&
		class.Address() == installation.Members[cubeGiSTClassSlot] {
		return invalidCubeGiSTBinding()
	}
	return nil
}

// Cube has a single release. Its class, family, type and supports must share
// the same sealed recipe, not just allocator numbers from matching catalogs.
func cubeGiSTDeclaration(d catalog.Descriptor, installation *catalog.Installation, slot int) bool {
	origin := catalog.DescriptorOrigin(d)
	return origin != nil && origin.Installation == installation && origin.Declaration == slot && origin.Valid(d.Address())
}

func validateCubeGiSTClassBindings(v catalog.Read, class *catalog.OperatorClass, family *catalog.OperatorFamily) error {
	installation, ok := catalog.OriginInstallation(class)
	if !ok || installation.Implementation != StockCube || installation.Version != StockCube.control.Version ||
		len(installation.Members) != CubeMemberCount || class.Origin.Declaration != cubeGiSTClassSlot ||
		class.Method != cubeGiSTMethodOID || class.StorageType != 0 || !class.Default {
		return invalidCubeGiSTBinding()
	}
	if ext, exists := v.Extension(installation.Cohort); exists && ext.Installation != installation {
		return invalidCubeGiSTBinding()
	}
	method, ok := v.AccessMethod(class.Method)
	if !ok || method.Native != catalog.GistAccessMethod {
		return invalidCubeGiSTBinding()
	}
	if err := (catalog.OperatorClassProvider{}).Validate(v, class); err != nil {
		return err
	}
	if family == nil || family.Address() != installation.Members[cubeGiSTFamilySlot] || family.Address().ObjectID != class.Family ||
		family.Method != class.Method || !cubeGiSTDeclaration(family, installation, cubeGiSTFamilySlot) {
		return invalidCubeGiSTBinding()
	}
	if err := (catalog.OperatorFamilyProvider{Class: ids.OperatorFamilyClassID}).Validate(v, family); err != nil {
		return err
	}
	base, ok := v.Type(installation.Members[0])
	if !ok || base.Address() != installation.Members[0] || class.InputType != base.Address().ObjectID ||
		!cubeGiSTDeclaration(base, installation, 0) || ValidateTypeOrigin(v, base) != nil {
		return invalidCubeGiSTBinding()
	}
	// Loose strategies and the distance callback can change independently of
	// the class. Only the five INTERNAL callbacks are its runtime authority.
	for i, spec := range cubeGiSTSupports {
		if spec.number == 8 {
			continue
		}
		if err := validateCubeGiSTSupport(v, class, i, class.Address()); err != nil {
			return err
		}
	}
	return nil
}

func validateCubeGiSTSupport(v catalog.Read, class *catalog.OperatorClass, i int, owner ids.ObjectAddress) error {
	installation := class.Origin.Installation
	number := cubeGiSTSupports[i].number
	slot := cubeGiSTProcedureStart + i
	address := installation.Members[slot]
	row, ok := v.FamilySupport(class.Family, class.InputType, class.InputType, number)
	if !ok || row.Family != class.Family || row.Left != class.InputType || row.Right != class.InputType ||
		row.Number != number || row.Function != address.ObjectID || row.InternalOwner != owner || !row.CatalogVisible ||
		v.Get(row.Address()) != row {
		return invalidCubeGiSTBinding()
	}
	if err := (catalog.OperatorFamilyProvider{Class: ids.AccessMethodProcedureClassID}).Validate(v, row); err != nil {
		return err
	}
	proc, ok := v.Procedure(address)
	if !ok || proc.Address() != address || !cubeGiSTDeclaration(proc, installation, slot) {
		return invalidCubeGiSTBinding()
	}
	_, err := ProcedureSymbol(v, proc)
	return err
}

func validateCubeGiSTRecipe(v catalog.Read, ext *catalog.Extension, predecessorReplay bool) error {
	installation := ext.Installation
	members := installation.Members
	class, ok := v.OperatorClass(members[cubeGiSTClassSlot].ObjectID)
	if !ok || class.Address() != members[cubeGiSTClassSlot] || !cubeGiSTDeclaration(class, installation, cubeGiSTClassSlot) {
		return invalidCubeGiSTBinding()
	}
	if class.Name() != cubeGiSTClassName || class.Namespace() != ext.TargetNamespace || class.Extension != ext.Address() {
		return invalidCubeGiSTBinding()
	}
	family, ok := v.OperatorFamily(members[cubeGiSTFamilySlot])
	if !ok || family.Name() != cubeGiSTClassName || family.Namespace() != ext.TargetNamespace || family.Extension != ext.Address() {
		return invalidCubeGiSTBinding()
	}
	if err := validateCubeGiSTClassBindings(v, class, family); err != nil {
		return err
	}
	for i, spec := range cubeGiSTSupports {
		address := members[cubeGiSTProcedureStart+i]
		proc, ok := v.Procedure(address)
		if !ok || proc.Name() != spec.name || proc.Namespace() != ext.TargetNamespace || proc.Extension != ext.Address() || proc.Parallel != 0 {
			return invalidCubeGiSTBinding()
		}
		if spec.number == 8 {
			if err := validateCubeGiSTSupport(v, class, i, ids.ObjectAddress{}); err != nil {
				return err
			}
		}
	}
	sortFamily, ok := v.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: cubeGiSTFloatFamily})
	if !ok || sortFamily.Method != 403 {
		return invalidCubeGiSTBinding()
	}
	expectedOperators := len(cubeGiSTStrategies)
	for _, spec := range cubeGiSTStrategies {
		right := cubeGiSTType(spec.right, class.InputType)
		purpose := byte('s')
		if spec.sortFamily != 0 {
			purpose = 'o'
		}
		address := installation.Members[spec.operatorSlot]
		row, ok := v.FamilyOperator(class.Family, class.InputType, right, spec.number, purpose)
		// Replaying a predecessor's DROP of the installed operator also
		// removes its new AUTO family row. A live operator still needs its row.
		if predecessorReplay && !ok && v.Get(address) == nil {
			expectedOperators--
			continue
		}
		if !ok || row.Family != class.Family || row.Left != class.InputType || row.Right != right ||
			row.Number != spec.number || row.Purpose != purpose || row.Method != class.Method || row.SortFamily != spec.sortFamily ||
			row.Operator != address.ObjectID || row.InternalOwner != (ids.ObjectAddress{}) || v.Get(row.Address()) != row {
			return invalidCubeGiSTBinding()
		}
		if err := ValidateProviderHeader(v, row, ids.AccessMethodOperatorClassID); err != nil {
			return err
		}
		op, ok := v.Operator(address)
		if !ok || op.Address() != address || op.Left != class.InputType || op.Right != right || op.Result != ids.OID(spec.result) ||
			!cubeGiSTDeclaration(op, installation, spec.operatorSlot) {
			return invalidCubeGiSTBinding()
		}
	}
	// Count the actual rows to reject extras, including a row with the wrong
	// purpose at a retired strategy, which the typed lookup would not return.
	operators, supports := 0, 0
	for _, descriptor := range v.Descriptors() {
		switch row := descriptor.(type) {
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
	if operators != expectedOperators || supports != len(cubeGiSTSupports) {
		return invalidCubeGiSTBinding()
	}
	return nil
}

// The predecessor never described these siblings. They must retain their
// released bindings, current extension placement and installer authority.
func validateLegacyCubeGiST(v catalog.Read, ext *catalog.Extension) error {
	if err := validateInstallationHeader(v, ext, StockCube); err != nil {
		return err
	}
	installation := ext.Installation
	if len(installation.Members) != CubeMemberCount {
		return invalidCubeGiSTBinding()
	}
	if err := validateCubeGiSTRecipe(v, ext, true); err != nil {
		return err
	}
	for slot := cubeGiSTProcedureStart; slot < CubeMemberCount; slot++ {
		live := v.Get(installation.Members[slot])
		released := installation.Declarations[slot]
		owner, acl, _ := access.DescriptorACL(live)
		releasedOwner, releasedACL, _ := access.DescriptorACL(released)
		if owner != releasedOwner || acl.Explicit != releasedACL.Explicit || !slices.Equal(acl.Entries, releasedACL.Entries) {
			return invalidCubeGiSTBinding()
		}
		if proc, ok := live.(*catalog.Procedure); ok {
			releasedProc := released.(*catalog.Procedure)
			if proc.Comment != releasedProc.Comment || proc.Cost != releasedProc.Cost ||
				proc.Rows != releasedProc.Rows || proc.Transforms != releasedProc.Transforms {
				return invalidCubeGiSTBinding()
			}
		}
	}
	return nil
}
