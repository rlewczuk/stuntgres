package extension

import (
	"errors"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

var errInvalidLtreeGiSTBinding = errors.New("stuntgres: invalid installed ltree GiST class binding")

func isLtreeGiSTInstallation(installation *catalog.Installation) bool {
	return installation.Valid() && installation.Implementation == StockLtree && installation.Provider == "ltree" &&
		installation.Version == StockLtree.control.Version && len(installation.Members) == LtreeMemberCount
}

func ltreeGiSTDeclaration(d catalog.Descriptor, installation *catalog.Installation, slot int) bool {
	origin := catalog.DescriptorOrigin(d)
	return origin != nil && origin.Installation == installation && origin.Declaration == slot && origin.Valid(d.Address())
}

func ltreeGiSTProcedureIdentity(in identityInput) (procedureIdentity, bool) {
	if in.slot >= ltreeArrayGiSTConsistentSlot {
		return ltreeArrayGiSTProcedureIdentity(in)
	}
	id := procedureIdentity{count: LtreeMemberCount, kind: catalog.FunctionRoutine, volatility: expr.Immutable, strict: in.slot != ltreeGiSTOptionsSlot}
	if !isLtreeGiSTInstallation(in.ext) {
		return id, false
	}
	var spec ltreeGiSTProcedureSpec
	switch {
	case in.slot >= LtreeGiSTStorageInputSlot && in.slot <= LtreeGiSTStorageOutputSlot:
		spec = ltreeGiSTCodecs[in.slot-LtreeGiSTStorageInputSlot]
	case in.slot >= ltreeGiSTConsistentSlot && in.slot <= ltreeGiSTOptionsSlot:
		spec = ltreeGiSTSupports[in.slot-ltreeGiSTConsistentSlot].ltreeGiSTProcedureSpec
	default:
		return id, false
	}
	// The internal-only procedures can survive independently. Authenticate
	// only the installed types this procedure actually mentions.
	usesInput, usesStorage := spec.result == ltreeGiSTInput, spec.result == ltreeGiSTStorage
	for _, arg := range spec.args {
		usesInput = usesInput || arg == ltreeGiSTInput
		usesStorage = usesStorage || arg == ltreeGiSTStorage
	}
	input, storage := in.ext.Members[3], in.ext.Members[LtreeGiSTStorageTypeSlot]
	if usesInput {
		base, ok := in.v.Type(input)
		if !ok || base.SQLType == nil || !base.SQLType.IsLtree() || !ltreeGiSTDeclaration(base, in.ext, 3) || ValidateProviderHeader(in.v, base, ids.TypeClassID) != nil {
			return id, false
		}
	}
	if usesStorage {
		base, ok := in.v.Type(storage)
		if !ok || base.SQLType == nil || !base.SQLType.IsLtreeGiST() || !ltreeGiSTDeclaration(base, in.ext, LtreeGiSTStorageTypeSlot) || ValidateProviderHeader(in.v, base, ids.TypeClassID) != nil {
			return id, false
		}
	}
	var signature [ltreeGiSTSignatureSize]byte
	if in.p.Display != spec.display() || in.p.Installed != ltreeGiSTRoutineDeclaration ||
		in.p.Language != (ids.ObjectAddress{}) || in.p.SQLBody != nil || in.p.SQLDefaults != nil || len(in.p.Body) != 0 ||
		in.p.Signature != catalog.ProcedureSignature(spec.appendSignature(signature[:0], input.ObjectID, storage.ObjectID)) {
		return id, false
	}
	id.name, id.signature, id.result = spec.name, in.p.Signature, spec.result.oid(input.ObjectID, storage.ObjectID)
	return id, true
}

// ValidateLtreeGiSTClassBindings checks the released class's hard callbacks.
// Loose members, including options, may be independently replaced or dropped.
// Unrelated classes do not acquire stock authority by sharing names or a family.
func ValidateLtreeGiSTClassBindings(v catalog.Read, class *catalog.OperatorClass, family *catalog.OperatorFamily) error {
	if class.Origin != nil && class.Origin.Installation != nil && class.Origin.Installation.Implementation == StockLtree {
		if class.Origin.Declaration == LtreeArrayGiSTClassSlot {
			return validateLtreeArrayGiSTClassBindings(v, class, family)
		}
		return validateLtreeGiSTClassBindings(v, class, family)
	}
	// The family and input still identify the released class if its origin
	// was stripped. A custom class over the same input has a different address.
	if family != nil && (ltreeGiSTReleasedClass(family, class.Address()) || ltreeArrayGiSTReleasedClass(family, class.Address())) {
		return errInvalidLtreeGiSTBinding
	}
	if input, ok := v.Type(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: class.InputType}); ok {
		if ltreeGiSTReleasedClass(input, class.Address()) || ltreeArrayGiSTReleasedClass(input, class.Address()) {
			return errInvalidLtreeGiSTBinding
		}
		if input.SQLType != nil && input.SQLType.IsArray() && input.SQLType.Element() != nil {
			if elem, ok := v.Type(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(input.SQLType.Element().ID())}); ok && ltreeArrayGiSTReleasedClass(elem, class.Address()) {
				return errInvalidLtreeArrayGiSTBinding
			}
		}
	}
	return nil
}

func ltreeGiSTReleasedClass(d catalog.Descriptor, address ids.ObjectAddress) bool {
	installation, ok := catalog.OriginInstallation(d)
	return ok && isLtreeGiSTInstallation(installation) && installation.Members[LtreeGiSTClassSlot] == address
}

func validateLtreeGiSTClassHeader(v catalog.Read, class *catalog.OperatorClass, family *catalog.OperatorFamily) error {
	installation, ok := catalog.OriginInstallation(class)
	if !ok || !isLtreeGiSTInstallation(installation) || class.Origin.Declaration != LtreeGiSTClassSlot ||
		class.Method != ltreeGiSTMethodOID || !class.Default ||
		class.InputType != installation.Members[3].ObjectID || class.StorageType != installation.Members[LtreeGiSTStorageTypeSlot].ObjectID {
		return errInvalidLtreeGiSTBinding
	}
	if ext, exists := v.Extension(installation.Cohort); exists && ext.Installation != installation {
		return errInvalidLtreeGiSTBinding
	}
	method, ok := v.AccessMethod(class.Method)
	if !ok || method.Native != catalog.GistAccessMethod {
		return errInvalidLtreeGiSTBinding
	}
	if family == nil || family.Address() != installation.Members[LtreeGiSTFamilySlot] || class.Family != family.Address().ObjectID ||
		family.Method != class.Method || !ltreeGiSTDeclaration(family, installation, LtreeGiSTFamilySlot) {
		return errInvalidLtreeGiSTBinding
	}
	if err := (catalog.OperatorClassProvider{}).Validate(v, class); err != nil {
		return err
	}
	if err := (catalog.OperatorFamilyProvider{Class: ids.OperatorFamilyClassID}).Validate(v, family); err != nil {
		return err
	}
	input, ok := v.Type(installation.Members[3])
	if !ok || input.SQLType == nil || !input.SQLType.IsLtree() || !ltreeGiSTDeclaration(input, installation, 3) {
		return errInvalidLtreeGiSTBinding
	}
	if err := ValidateTypeOrigin(v, input); err != nil {
		return err
	}
	storage, ok := v.Type(installation.Members[LtreeGiSTStorageTypeSlot])
	if !ok || storage.SQLType == nil || !storage.SQLType.IsLtreeGiST() || !ltreeGiSTDeclaration(storage, installation, LtreeGiSTStorageTypeSlot) {
		return errInvalidLtreeGiSTBinding
	}
	return ValidateTypeOrigin(v, storage)
}

func validateLtreeGiSTClassBindings(v catalog.Read, class *catalog.OperatorClass, family *catalog.OperatorFamily) error {
	if err := validateLtreeGiSTClassHeader(v, class, family); err != nil {
		return err
	}
	for i, spec := range ltreeGiSTSupports {
		if spec.hard {
			if err := validateLtreeGiSTSupport(v, class, i); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateLtreeGiSTSupport(v catalog.Read, class *catalog.OperatorClass, i int) error {
	installation := class.Origin.Installation
	spec := ltreeGiSTSupports[i]
	slot := ltreeGiSTConsistentSlot + i
	address := installation.Members[slot]
	var owner ids.ObjectAddress
	if spec.hard {
		owner = class.Address()
	}
	row, ok := v.FamilySupport(class.Family, class.InputType, class.InputType, spec.number)
	if !ok || row.Family != class.Family || row.Left != class.InputType || row.Right != class.InputType || row.Number != spec.number ||
		row.Function != address.ObjectID || row.InternalOwner != owner || !row.CatalogVisible || v.Get(row.Address()) != row {
		return errInvalidLtreeGiSTBinding
	}
	if err := (catalog.OperatorFamilyProvider{Class: ids.AccessMethodProcedureClassID}).Validate(v, row); err != nil {
		return err
	}
	proc, ok := v.Procedure(address)
	if !ok || !ltreeGiSTDeclaration(proc, installation, slot) || proc.Installed != ltreeGiSTRoutineDeclaration {
		return errInvalidLtreeGiSTBinding
	}
	_, err := ProcedureSymbol(v, proc)
	return err
}

// LtreeGiSTHasOptions recognizes only an authenticated stock class and its
// current, genuine loose options callback, not an OID or a class spelling alone.
func LtreeGiSTHasOptions(v catalog.Read, class sqltype.IndexClass) bool {
	if !class.IsGiST() || class.MethodOID() != ltreeGiSTMethodOID {
		return false
	}
	fact, ok := v.OperatorClass(ids.OID(class.OID()))
	if !ok || fact.Origin == nil || fact.Origin.Declaration != LtreeGiSTClassSlot || !isLtreeGiSTInstallation(fact.Origin.Installation) {
		return false
	}
	current, ok := v.IndexClass(fact.Address().ObjectID)
	if !ok || !class.SameIdentity(current) {
		return false
	}
	family, _ := v.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: fact.Family})
	return validateLtreeGiSTClassHeader(v, fact, family) == nil && validateLtreeGiSTSupport(v, fact, ltreeGiSTOptionsSlot-ltreeGiSTConsistentSlot) == nil
}

// validateLtreeGiSTRecipe checks the complete, unpublished recipe separately
// from live binding. Only legacy owner replay can encounter a previously
// dropped operator and its paired AUTO strategy row.
func validateLtreeGiSTRecipe(v catalog.Read, ext *catalog.Extension, predecessorReplay bool) error {
	if err := validateInstallationHeader(v, ext, StockLtree); err != nil {
		return err
	}
	installation := ext.Installation
	if !isLtreeGiSTInstallation(installation) {
		return errInvalidLtreeGiSTBinding
	}
	members := installation.Members
	class, ok := v.OperatorClass(members[LtreeGiSTClassSlot].ObjectID)
	if !ok || !ltreeGiSTDeclaration(class, installation, LtreeGiSTClassSlot) {
		return errInvalidLtreeGiSTBinding
	}
	family, _ := v.OperatorFamily(members[LtreeGiSTFamilySlot])
	// This checks the hard callbacks as well as class, family and nominal types.
	if err := validateLtreeGiSTClassBindings(v, class, family); err != nil {
		return err
	}
	base, _ := v.Type(members[LtreeGiSTStorageTypeSlot])
	array, ok := v.Type(members[LtreeGiSTStorageArraySlot])
	if !ok || array.SQLType == nil || !ltreeGiSTDeclaration(array, installation, LtreeGiSTStorageArraySlot) || base.Name() != ltreeGiSTTypeName ||
		base.Array != array.SQLType.ID() || !array.SQLType.IsArray() || !array.SQLType.Concrete() || array.SQLType.Element() != base.SQLType {
		return errInvalidLtreeGiSTBinding
	}
	if err := ValidateTypeOrigin(v, array); err != nil {
		return err
	}
	if class.Name() != ltreeGiSTClassName || family.Name() != ltreeGiSTClassName ||
		class.Owner != base.Owner || family.Owner != base.Owner || array.Owner != base.Owner {
		return errInvalidLtreeGiSTBinding
	}
	for slot := LtreeGiSTStorageTypeSlot; slot <= LtreeGiSTClassSlot; slot++ {
		d := v.Get(members[slot])
		if d == nil || !ltreeGiSTDeclaration(d, installation, slot) || d.Address().ClassID != ltreeMemberClass(slot) ||
			d.Name() != installation.Declarations[slot].Name() || d.Namespace() != ext.TargetNamespace || catalog.ExtensionMembership(d) != ext.Address() {
			return errInvalidLtreeGiSTBinding
		}
		if proc, ok := d.(*catalog.Procedure); ok {
			if proc.Owner != base.Owner || proc.Parallel != 0 {
				return errInvalidLtreeGiSTBinding
			}
			if slot <= LtreeGiSTStorageOutputSlot {
				name, err := ProcedureSymbol(v, proc)
				if err != nil || proc.Name() != name {
					return errInvalidLtreeGiSTBinding
				}
			} else {
				i := slot - ltreeGiSTConsistentSlot
				if proc.Name() != ltreeGiSTSupports[i].name {
					return errInvalidLtreeGiSTBinding
				}
				if !ltreeGiSTSupports[i].hard {
					if err := validateLtreeGiSTSupport(v, class, i); err != nil {
						return err
					}
				}
			}
		}
	}
	if err := validateLtreeGiSTStrategies(v, class, predecessorReplay); err != nil {
		return err
	}
	return validateLtreeArrayGiSTRecipe(v, ext, base, predecessorReplay)
}

func validateLtreeGiSTStrategies(v catalog.Read, class *catalog.OperatorClass, predecessorReplay bool) error {
	installation := class.Origin.Installation
	query, ok := installation.Declarations[0].(*catalog.Type)
	if !ok || query.Array == 0 {
		return errInvalidLtreeGiSTBinding
	}
	operands := [4]ids.OID{class.InputType, installation.Members[0].ObjectID, installation.Members[6].ObjectID, ids.OID(query.Array)}
	roles := [4]string{"ltree", "lquery", "ltxtquery", "lquery[]"}
	var checked [4]bool
	checked[ltreeGiSTPath] = true // authenticated by the class header
	expected := len(ltreeGiSTStrategies)
	for _, spec := range ltreeGiSTStrategies {
		left, right := operands[spec.left], operands[spec.right]
		address := installation.Members[spec.operatorSlot]
		row, found := v.FamilyOperator(class.Family, left, right, spec.number, 's')
		if predecessorReplay && !found && v.Get(address) == nil {
			expected--
			continue
		}
		if !found || row.Family != class.Family || row.Left != left || row.Right != right || row.Number != spec.number ||
			row.Purpose != 's' || row.Method != class.Method || row.SortFamily != 0 || row.Operator != address.ObjectID ||
			row.InternalOwner != (ids.ObjectAddress{}) || v.Get(row.Address()) != row {
			return errInvalidLtreeGiSTBinding
		}
		if err := ValidateProviderHeader(v, row, ids.AccessMethodOperatorClassID); err != nil {
			return err
		}
		for _, role := range [2]ltreeGiSTOperand{spec.left, spec.right} {
			if !checked[role] {
				typ, err := ltreeRoleType(v, installation, roles[role])
				if err != nil || ids.OID(typ.ID()) != operands[role] {
					return errInvalidLtreeGiSTBinding
				}
				checked[role] = true
			}
		}
		op, ok := v.Operator(address)
		if !ok || op.Left != left || op.Right != right || op.Result != ids.OID(sqltype.Bool) || !ltreeGiSTDeclaration(op, installation, spec.operatorSlot) {
			return errInvalidLtreeGiSTBinding
		}
		if err := (CatalogProvider{Class: ids.OperatorClassID}).Validate(v, op); err != nil {
			return err
		}
	}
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
	if operators != expected || supports != len(ltreeGiSTSupports) {
		return errInvalidLtreeGiSTBinding
	}
	return nil
}

// LtreeMissingFamilyMember pairs a surviving stock operator family with a loose
// recipe row that was dropped independently of its underlying declarations.
type LtreeMissingFamilyMember struct {
	Family *catalog.OperatorFamily
	Member catalog.Descriptor
}

// LtreeRecipeFamilyMember reports rows reconstructed by CREATE EXTENSION,
// rather than independently created ALTER OPERATOR FAMILY additions.
func LtreeRecipeFamilyMember(v catalog.Read, family *catalog.OperatorFamily, d catalog.Descriptor) bool {
	installation, ok := catalog.OriginInstallation(family)
	if !ok || !isLtreeGiSTInstallation(installation) {
		return false
	}
	input := installation.Members[3].ObjectID
	switch family.Origin.Declaration {
	case LtreeBtreeFamilySlot:
		return catalog.OperatorFamilyMemberOwner(d) == installation.Members[LtreeBtreeClassSlot]
	case LtreeHashFamilySlot:
		if catalog.OperatorFamilyMemberOwner(d) == installation.Members[LtreeHashClassSlot] {
			return true
		}
		m, ok := d.(*catalog.OperatorFamilySupport)
		return ok && m.Left == input && m.Right == input && m.Number == 2 &&
			m.Function == installation.Members[LtreeComparisonProcedureStart+8].ObjectID
	case LtreeGiSTFamilySlot:
		switch m := d.(type) {
		case *catalog.OperatorFamilySupport:
			if m.Left != input || m.Right != input {
				return false
			}
			for i, spec := range ltreeGiSTSupports {
				if m.Number == spec.number && m.Function == installation.Members[ltreeGiSTConsistentSlot+i].ObjectID {
					return true
				}
			}
		case *catalog.OperatorFamilyOperator:
			query, ok := installation.Declarations[0].(*catalog.Type)
			if !ok || query.Array == 0 {
				return false
			}
			operands := [4]ids.OID{input, installation.Members[0].ObjectID, installation.Members[6].ObjectID, ids.OID(query.Array)}
			for _, spec := range ltreeGiSTStrategies {
				if m.Left == operands[spec.left] && m.Right == operands[spec.right] &&
					m.Number == spec.number && m.Purpose == 's' &&
					m.Operator == installation.Members[spec.operatorSlot].ObjectID {
					return true
				}
			}
		}
	case LtreeArrayGiSTFamilySlot:
		return ltreeArrayGiSTRecipeFamilyMember(installation, d)
	}
	return false
}

// LtreeMissingLooseFamilyMembers returns loose stock operator-family rows that
// were dropped independently of their still surviving family and declarations.
func LtreeMissingLooseFamilyMembers(v catalog.Read, installation *catalog.Installation) []LtreeMissingFamilyMember {
	if !isLtreeGiSTInstallation(installation) {
		return nil
	}
	input, ok := v.Type(installation.Members[3])
	if !ok || input.SQLType == nil || !input.SQLType.IsLtree() || !ltreeGiSTDeclaration(input, installation, 3) {
		return nil
	}
	inputOID := input.Address().ObjectID
	var missing []LtreeMissingFamilyMember
	if family, ok := v.OperatorFamily(installation.Members[LtreeGiSTFamilySlot]); ok && ltreeGiSTDeclaration(family, installation, LtreeGiSTFamilySlot) {
		familyOID := family.Address().ObjectID
		for i, spec := range ltreeGiSTSupports {
			if spec.hard {
				continue
			}
			slot := ltreeGiSTConsistentSlot + i
			proc, ok := v.Procedure(installation.Members[slot])
			if !ok || !ltreeGiSTDeclaration(proc, installation, slot) {
				continue // Normal declaration retirement cascades to this row.
			}
			if _, exists := v.FamilySupport(familyOID, inputOID, inputOID, spec.number); !exists {
				missing = append(missing, LtreeMissingFamilyMember{
					Family: family,
					Member: &catalog.OperatorFamilySupport{
						Family: familyOID, Left: inputOID, Right: inputOID, Number: spec.number,
					},
				})
			}
		}
		if query, ok := installation.Declarations[0].(*catalog.Type); ok && query.Array != 0 {
			operands := [4]ids.OID{inputOID, installation.Members[0].ObjectID, installation.Members[6].ObjectID, ids.OID(query.Array)}
			for _, spec := range ltreeGiSTStrategies {
				op, ok := v.Operator(installation.Members[spec.operatorSlot])
				if !ok || !ltreeGiSTDeclaration(op, installation, spec.operatorSlot) {
					continue
				}
				left, right := operands[spec.left], operands[spec.right]
				if v.Get(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: left}) == nil ||
					v.Get(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: right}) == nil {
					continue
				}
				if _, exists := v.FamilyOperator(familyOID, left, right, spec.number, 's'); !exists {
					missing = append(missing, LtreeMissingFamilyMember{
						Family: family,
						Member: &catalog.OperatorFamilyOperator{
							Family: familyOID, Left: left, Right: right, Number: spec.number, Purpose: 's',
						},
					})
				}
			}
		}
	}
	if family, ok := v.OperatorFamily(installation.Members[LtreeHashFamilySlot]); ok && ltreeGiSTDeclaration(family, installation, LtreeHashFamilySlot) {
		slot := LtreeComparisonProcedureStart + 8
		if proc, ok := v.Procedure(installation.Members[slot]); ok && ltreeGiSTDeclaration(proc, installation, slot) {
			familyOID := family.Address().ObjectID
			if _, exists := v.FamilySupport(familyOID, inputOID, inputOID, 2); !exists {
				missing = append(missing, LtreeMissingFamilyMember{
					Family: family,
					Member: &catalog.OperatorFamilySupport{
						Family: familyOID, Left: inputOID, Right: inputOID, Number: 2,
					},
				})
			}
		}
	}
	missing = ltreeArrayGiSTMissingLooseFamilyMembers(v, installation, missing)
	return missing
}
