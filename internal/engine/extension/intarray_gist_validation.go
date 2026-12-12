package extension

import (
	"fmt"
	"slices"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

func invalidIntarrayGiSTBinding() error {
	return fmt.Errorf("stuntgres: invalid installed intarray GiST class binding")
}

func intarrayGiSTDeclaration(d catalog.Descriptor, installed *catalog.Installation, slot int) bool {
	origin := catalog.DescriptorOrigin(d)
	return origin != nil && origin.Installation == installed && origin.Declaration == slot && origin.Valid(d.Address())
}

func intarrayGiSTBase(v catalog.Read, installed *catalog.Installation, slot int) bool {
	base, ok := v.Type(installed.Members[slot])
	return ok && intarrayGiSTDeclaration(base, installed, slot) && ValidateTypeOrigin(v, base) == nil
}

func intarrayGiSTProcedureIdentity(in identityInput, id procedureIdentity) (procedureIdentity, bool) {
	big := in.slot >= intarrayGiSTBigProcedure
	start := intarrayGiSTProcedureStart
	if big {
		start = intarrayGiSTBigProcedure
	}
	spec := intarrayGiSTSupports[in.slot-start]
	id.name, id.signature, id.result = spec.rangeName, spec.signature, spec.result
	id.strict = spec.number != 10
	key := intarrayGiSTArray
	if big {
		id.name = spec.bigName
		if spec.signature == "" || spec.result == 0 {
			if !intarrayGiSTBase(in.v, in.ext, 3) {
				return id, false
			}
			key = in.ext.Members[3].ObjectID
		}
	}
	if id.signature == "" {
		var scratch [26]byte
		id.signature = in.ext.Declarations[in.slot].(*catalog.Procedure).Signature
		if id.signature != catalog.ProcedureSignature(appendIntarrayGiSTSameSignature(scratch[:0], key)) {
			return id, false
		}
	}
	if id.result == 0 {
		id.result = key
	}
	return id, true
}

// ValidateIntarrayGiSTClassBindings rejects corrupt hard bindings of a stock
// class; ordinary classes and independent loose membership remain legal.
func ValidateIntarrayGiSTClassBindings(v catalog.Read, class *catalog.OperatorClass, family *catalog.OperatorFamily) error {
	spec, err := intarrayGiSTClassBinding(v, class, family)
	if err != nil || spec.kind == 0 {
		return err
	}
	for i, support := range intarrayGiSTSupports {
		if support.hard && !intarrayGiSTSupport(v, class, spec, i) {
			return invalidIntarrayGiSTBinding()
		}
	}
	return nil
}

func intarrayGiSTClassBinding(v catalog.Read, class *catalog.OperatorClass, family *catalog.OperatorFamily) (intarrayGiSTClassSpec, error) {
	invalid := intarrayGiSTClassSpec{}
	if class == nil {
		return invalid, invalidIntarrayGiSTBinding()
	}
	origin := class.Origin
	if origin == nil || origin.Installation == nil || origin.Installation.Implementation != StockIntarray {
		// A surviving sealed family can identify the released class when its
		// origin has been stripped. A different class using that family is legal.
		if family != nil {
			if installed, ok := catalog.OriginInstallation(family); ok && installed.Implementation == StockIntarray && len(installed.Members) >= intarrayGiSTMemberCount {
				for _, spec := range intarrayGiSTClasses {
					if class.Address() == installed.Members[spec.classSlot] {
						return invalid, invalidIntarrayGiSTBinding()
					}
				}
			}
		}
		return invalid, nil
	}
	installed := origin.Installation
	if !origin.Valid(class.Address()) || installed.Provider != "intarray" || installed.Version != StockIntarray.control.Version || !ValidIntarrayMemberCount(len(installed.Members)) {
		return invalid, invalidIntarrayGiSTBinding()
	}
	var spec intarrayGiSTClassSpec
	switch origin.Declaration {
	case intarrayGiSTRangeClass:
		spec = intarrayGiSTClasses[0]
	case intarrayGiSTBigClass:
		spec = intarrayGiSTClasses[1]
	default:
		return invalid, invalidIntarrayGiSTBinding()
	}
	if ext, exists := v.Extension(installed.Cohort); exists && ext.Installation != installed {
		return invalid, invalidIntarrayGiSTBinding()
	}
	method, ok := v.AccessMethod(class.Method)
	if !ok || class.Method != intarrayGiSTMethod || method.Native != catalog.GistAccessMethod ||
		class.InputType != intarrayGiSTArray || class.StorageType != spec.storage(installed.Members) || class.Default != (spec.kind == IntarrayGiSTRange) ||
		family == nil || family.Address().ObjectID != class.Family || family.Method != class.Method || !intarrayGiSTDeclaration(family, installed, spec.familySlot) {
		return invalid, invalidIntarrayGiSTBinding()
	}
	if err := (catalog.OperatorClassProvider{}).Validate(v, class); err != nil {
		return invalid, err
	}
	if err := (catalog.OperatorFamilyProvider{Class: ids.OperatorFamilyClassID}).Validate(v, family); err != nil {
		return invalid, err
	}
	if err := (catalog.AccessMethodProvider{}).Validate(v, method); err != nil {
		return invalid, err
	}
	if spec.kind == IntarrayGiSTSignature && !intarrayGiSTBase(v, installed, 3) {
		return invalid, invalidIntarrayGiSTBinding()
	}
	return spec, nil
}

func intarrayGiSTSupport(v catalog.Read, class *catalog.OperatorClass, spec intarrayGiSTClassSpec, i int) bool {
	installed := class.Origin.Installation
	slot := spec.procedureSlot + i
	address := installed.Members[slot]
	support := intarrayGiSTSupports[i]
	var owner ids.ObjectAddress
	if support.hard {
		owner = class.Address()
	}
	row, ok := v.FamilySupport(class.Family, class.InputType, class.InputType, support.number)
	if !ok || row.Family != class.Family || row.Left != class.InputType || row.Right != class.InputType ||
		row.Number != support.number || row.Function != address.ObjectID || row.InternalOwner != owner || !row.CatalogVisible || v.Get(row.Address()) != row ||
		(catalog.OperatorFamilyProvider{Class: ids.AccessMethodProcedureClassID}).Validate(v, row) != nil {
		return false
	}
	proc, ok := v.Procedure(address)
	if !ok || !intarrayGiSTDeclaration(proc, installed, slot) {
		return false
	}
	_, err := ProcedureSymbol(v, proc)
	return err == nil
}

func intarrayGiSTClassInView(v catalog.Read, class sqltype.IndexClass) (*catalog.OperatorClass, intarrayGiSTClassSpec) {
	if !class.IsGiST() || class.MethodOID() != uint32(intarrayGiSTMethod) || class.InputOID() != uint32(intarrayGiSTArray) {
		return nil, intarrayGiSTClassSpec{}
	}
	fact, ok := v.OperatorClass(ids.OID(class.OID()))
	if !ok || fact.Origin == nil || fact.Method != ids.OID(class.MethodOID()) || fact.Family != ids.OID(class.FamilyOID()) ||
		fact.InputType != ids.OID(class.InputOID()) || fact.StorageType != ids.OID(class.StorageOID()) {
		return nil, intarrayGiSTClassSpec{}
	}
	family, _ := v.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: fact.Family})
	spec, err := intarrayGiSTClassBinding(v, fact, family)
	if err != nil || spec.kind == 0 {
		return nil, intarrayGiSTClassSpec{}
	}
	return fact, spec
}

// IntarrayGiSTClassKind recognizes the sealed class independently of its loose
// support and search rows. It is an admission fact, not a callback capability.
func IntarrayGiSTClassKind(view catalog.Read, class sqltype.IndexClass) IntarrayGiSTKind {
	_, spec := intarrayGiSTClassInView(view, class)
	return spec.kind
}

// IntarrayGiSTSupportKind authenticates one actual support row and its exact
// released routine. Missing or substituted loose callbacks grant no capability.
func IntarrayGiSTSupportKind(view catalog.Read, class sqltype.IndexClass, slot int16) IntarrayGiSTKind {
	i := int(slot) - 1
	if slot == 10 {
		i = len(intarrayGiSTSupports) - 1
	} else if slot < 1 || slot > 7 {
		return 0
	}
	fact, spec := intarrayGiSTClassInView(view, class)
	if fact == nil || !intarrayGiSTSupport(view, fact, spec, i) {
		return 0
	}
	return spec.kind
}

// IntarrayGiSTStrategy returns the genuine operator reached by the matching
// current search row, not an operator found by name or operand alias.
func IntarrayGiSTStrategy(view catalog.Read, class sqltype.IndexClass, strategy int16) (*catalog.Operator, bool) {
	for _, search := range intarrayGiSTSearch {
		if search.number == strategy {
			fact, _ := intarrayGiSTClassInView(view, class)
			if fact != nil {
				return intarrayGiSTStrategy(view, fact, search)
			}
			break
		}
	}
	return nil, false
}

func intarrayGiSTStrategy(v catalog.Read, class *catalog.OperatorClass, search intarrayGiSTSearchSpec) (*catalog.Operator, bool) {
	installed := class.Origin.Installation
	left, right, address := search.operands(installed.Members)
	row, ok := v.FamilyOperator(class.Family, left, right, search.number, 's')
	if !ok || row.Family != class.Family || row.Left != left || row.Right != right || row.Number != search.number ||
		row.Purpose != 's' || row.Method != class.Method || row.SortFamily != 0 || row.Operator != address.ObjectID ||
		row.InternalOwner != (ids.ObjectAddress{}) || v.Get(row.Address()) != row || ValidateProviderHeader(v, row, ids.AccessMethodOperatorClassID) != nil {
		return nil, false
	}
	op, ok := v.Operator(address)
	if !ok || op.Address() != address || op.Left != left || op.Right != right || op.Result != 16 || ValidateProviderHeader(v, op, ids.OperatorClassID) != nil {
		return nil, false
	}
	if search.operatorSlot < 0 {
		if !intarrayGiSTBuiltinEquality(v, op) {
			return nil, false
		}
	} else if !intarrayGiSTDeclaration(op, installed, search.operatorSlot) ||
		search.number == 20 && !intarrayGiSTBase(v, installed, 0) || catalog.ValidateInstalledClassOrigin(v, op) != nil {
		return nil, false
	}
	return op, true
}

func intarrayGiSTBuiltinEquality(v catalog.Read, op *catalog.Operator) bool {
	const routine ids.OID = 744
	ns := ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PGCatalogNamespaceOID}
	if op.Name() != "=" || op.Namespace() != ns || op.Origin != nil || op.Extension != (ids.ObjectAddress{}) || op.Function != routine {
		return false
	}
	proc, ok := v.Procedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: routine})
	if !ok || proc.Name() != "array_eq" || proc.Namespace() != ns || proc.Signature != "2277,2277" || proc.Result != 16 ||
		proc.Builtin == nil || proc.Builtin.Providers&functions.OperatorRoutineProvider == 0 {
		return false
	}
	provider := v.CatalogOwner().Provider(ids.ProcedureClassID)
	return provider != nil && provider.Validate(v, proc) == nil
}

func intarrayGiSTFamilySpec(family *catalog.OperatorFamily) (*catalog.Installation, intarrayGiSTClassSpec) {
	installed, ok := catalog.OriginInstallation(family)
	if ok && installed.Implementation == StockIntarray && len(installed.Members) >= intarrayGiSTMemberCount && family.Method == intarrayGiSTMethod {
		for _, spec := range intarrayGiSTClasses {
			if intarrayGiSTDeclaration(family, installed, spec.familySlot) {
				return installed, spec
			}
		}
	}
	return nil, intarrayGiSTClassSpec{}
}

// IsIntarrayGiSTFamily identifies a released family independently of any
// presentation changes or surviving class.
func IsIntarrayGiSTFamily(family *catalog.OperatorFamily) bool {
	installed, _ := intarrayGiSTFamilySpec(family)
	return installed != nil
}

// VisitIntarrayGiSTLooseMembers identifies the baseline rows of a sealed
// family. A nil stock row means the slot is absent or independently rebound.
// Recreated is false if installation replay retires its original dependency
// and thereby removes the row without an ALTER FAMILY DROP.
func VisitIntarrayGiSTLooseMembers(v catalog.Read, family *catalog.OperatorFamily, visit func(stock catalog.Descriptor, left, right ids.OID, number int16, support, recreated bool)) {
	installed, spec := intarrayGiSTFamilySpec(family)
	if installed == nil {
		return
	}
	familyID := family.Address().ObjectID
	for _, search := range intarrayGiSTSearch {
		left, right, address := search.operands(installed.Members)
		op, ok := v.Operator(address)
		recreated := ok
		if ok && search.operatorSlot >= 0 {
			recreated = intarrayGiSTDeclaration(op, installed, search.operatorSlot)
		} else if ok {
			recreated = intarrayGiSTBuiltinEquality(v, op)
		}
		var stock catalog.Descriptor
		if row, ok := v.FamilyOperator(familyID, left, right, search.number, 's'); recreated && ok &&
			row.Operator == address.ObjectID && row.InternalOwner == (ids.ObjectAddress{}) && row.Method == family.Method && row.SortFamily == 0 {
			stock = row
		}
		visit(stock, left, right, search.number, false, recreated)
	}
	for i, support := range intarrayGiSTSupports {
		if support.hard {
			continue
		}
		slot := spec.procedureSlot + i
		address := installed.Members[slot]
		proc, ok := v.Procedure(address)
		recreated := ok && intarrayGiSTDeclaration(proc, installed, slot)
		var stock catalog.Descriptor
		if row, ok := v.FamilySupport(familyID, intarrayGiSTArray, intarrayGiSTArray, support.number); recreated && ok &&
			row.Function == address.ObjectID && row.InternalOwner == (ids.ObjectAddress{}) && row.CatalogVisible {
			stock = row
		}
		visit(stock, intarrayGiSTArray, intarrayGiSTArray, support.number, true, recreated)
	}

}

func validateIntarrayGiSTRecipe(v catalog.Read, ext *catalog.Extension, predecessor bool) error {
	installed := ext.Installation
	var counts [len(intarrayGiSTClasses)]struct {
		family                        ids.OID
		expected, operators, supports int
	}
	for group, spec := range intarrayGiSTClasses {
		class, ok := v.OperatorClass(installed.Members[spec.classSlot].ObjectID)
		family, familyOK := v.OperatorFamily(installed.Members[spec.familySlot])
		if !ok || !familyOK || !intarrayGiSTDeclaration(class, installed, spec.classSlot) ||
			class.Name() != spec.name || class.Namespace() != ext.TargetNamespace || class.Extension != ext.Address() ||
			family.Name() != spec.name || family.Namespace() != ext.TargetNamespace || family.Extension != ext.Address() {
			return invalidIntarrayGiSTBinding()
		}
		if _, err := intarrayGiSTClassBinding(v, class, family); err != nil {
			return err
		}
		for i, support := range intarrayGiSTSupports {
			if !intarrayGiSTSupport(v, class, spec, i) {
				return invalidIntarrayGiSTBinding()
			}
			proc, _ := v.Procedure(installed.Members[spec.procedureSlot+i])
			name := support.rangeName
			if spec.kind == IntarrayGiSTSignature {
				name = support.bigName
			}
			if proc.Name() != name || proc.Namespace() != ext.TargetNamespace || proc.Extension != ext.Address() || proc.Parallel != 0 {
				return invalidIntarrayGiSTBinding()
			}
		}
		expectedOperators := len(intarrayGiSTSearch)
		for _, search := range intarrayGiSTSearch {
			if _, ok := intarrayGiSTStrategy(v, class, search); ok {
				continue
			}
			// Replay of a lawful old DROP removes the referencing AUTO row.
			// Do not grant this exception for a stale row or a substitute at
			// the released identity. The family inventory below rejects extras.
			if !predecessor || search.operatorSlot < 0 || !intarrayGiSTRetiredOperator(v, ext, search.operatorSlot) {
				return invalidIntarrayGiSTBinding()
			}
			expectedOperators--
		}
		counts[group].family = class.Family
		counts[group].expected = expectedOperators
	}
	// Count every member, including rows with unexpected operand types or
	// purpose that the exact recipe lookups did not select.
	for _, d := range v.Descriptors() {
		switch row := d.(type) {
		case *catalog.OperatorFamilyOperator:
			for i := range counts {
				if row.Family == counts[i].family {
					counts[i].operators++
					break
				}
			}
		case *catalog.OperatorFamilySupport:
			for i := range counts {
				if row.Family == counts[i].family {
					counts[i].supports++
					break
				}
			}
		}
	}
	for _, count := range counts {
		if count.operators != count.expected || count.supports != len(intarrayGiSTSupports) {
			return invalidIntarrayGiSTBinding()
		}
	}
	return nil
}

func intarrayGiSTRetiredOperator(v catalog.Read, ext *catalog.Extension, slot int) bool {
	installed := ext.Installation
	if v.Get(installed.Members[slot]) != nil {
		return false
	}
	key := catalog.DescriptorNameKey(installed.Declarations[slot])
	key.Namespace = ext.TargetNamespace
	if v.NameAddress(key) != (ids.ObjectAddress{}) {
		return false
	}
	if slot == IntarrayQueryOperatorStart && v.Get(installed.Members[0]) == nil {
		key = catalog.DescriptorNameKey(installed.Declarations[0])
		key.Namespace = ext.TargetNamespace
		return v.NameAddress(key) == (ids.ObjectAddress{})
	}
	return true
}

func validateLegacyIntarrayGiST(v catalog.Read, ext *catalog.Extension) error {
	if err := validateInstallationHeader(v, ext, StockIntarray); err != nil {
		return err
	}
	installed := ext.Installation
	if !ValidIntarrayMemberCount(len(installed.Members)) {
		return invalidIntarrayGiSTBinding()
	}
	if err := validateIntarrayGiSTRecipe(v, ext, true); err != nil {
		return err
	}
	for slot := intarrayGiSTProcedureStart; slot < intarrayGiSTMemberCount; slot++ {
		live, released := v.Get(installed.Members[slot]), installed.Declarations[slot]
		owner, acl, _ := access.DescriptorACL(live)
		releasedOwner, releasedACL, _ := access.DescriptorACL(released)
		if owner != releasedOwner || acl.Explicit != releasedACL.Explicit || !slices.Equal(acl.Entries, releasedACL.Entries) {
			return invalidIntarrayGiSTBinding()
		}
		if proc, ok := live.(*catalog.Procedure); ok {
			releasedProc := released.(*catalog.Procedure)
			if proc.Comment != releasedProc.Comment || proc.Cost != releasedProc.Cost ||
				proc.Rows != releasedProc.Rows || proc.Transforms != releasedProc.Transforms {
				return invalidIntarrayGiSTBinding()
			}
		}
	}
	return nil
}
