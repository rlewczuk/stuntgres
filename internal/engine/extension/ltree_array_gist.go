package extension

import (
	"errors"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

const (
	// Seven new array GiST procedures (support 4 reuses LtreeGiSTDecompressSlot),
	// followed by the array GiST operator family and class.
	ltreeArrayGiSTConsistentSlot = LtreeGiSTClassSlot + 1
	ltreeArrayGiSTOptionsSlot    = ltreeArrayGiSTConsistentSlot + 6
	LtreeArrayGiSTFamilySlot     = ltreeArrayGiSTOptionsSlot + 1
	LtreeArrayGiSTClassSlot      = LtreeArrayGiSTFamilySlot + 1
	LtreeMemberCount             = LtreeArrayGiSTClassSlot + 1
)

const ltreeArrayGiSTClassName = "gist__ltree_ops"

var errInvalidLtreeArrayGiSTBinding = errors.New("stuntgres: invalid installed ltree array GiST class binding")

var ltreeArrayGiSTSupports = [...]struct {
	ltreeGiSTProcedureSpec
	slot   int
	number int16
	hard   bool
}{
	{ltreeGiSTProcedureSpec{"_ltree_consistent", []ltreeGiSTFormal{ltreeGiSTInternal, ltreeGiSTInput, 21, 26, ltreeGiSTInternal}, 16}, ltreeArrayGiSTConsistentSlot, 1, true},
	{ltreeGiSTProcedureSpec{"_ltree_union", []ltreeGiSTFormal{ltreeGiSTInternal, ltreeGiSTInternal}, ltreeGiSTStorage}, ltreeArrayGiSTConsistentSlot + 1, 2, true},
	{ltreeGiSTProcedureSpec{"_ltree_compress", []ltreeGiSTFormal{ltreeGiSTInternal}, ltreeGiSTInternal}, ltreeArrayGiSTConsistentSlot + 2, 3, false},
	{ltreeGiSTProcedureSpec{"ltree_decompress", []ltreeGiSTFormal{ltreeGiSTInternal}, ltreeGiSTInternal}, LtreeGiSTDecompressSlot, 4, false},
	{ltreeGiSTProcedureSpec{"_ltree_penalty", []ltreeGiSTFormal{ltreeGiSTInternal, ltreeGiSTInternal, ltreeGiSTInternal}, ltreeGiSTInternal}, ltreeArrayGiSTConsistentSlot + 3, 5, true},
	{ltreeGiSTProcedureSpec{"_ltree_picksplit", []ltreeGiSTFormal{ltreeGiSTInternal, ltreeGiSTInternal}, ltreeGiSTInternal}, ltreeArrayGiSTConsistentSlot + 4, 6, true},
	{ltreeGiSTProcedureSpec{"_ltree_same", []ltreeGiSTFormal{ltreeGiSTStorage, ltreeGiSTStorage, ltreeGiSTInternal}, ltreeGiSTInternal}, ltreeArrayGiSTConsistentSlot + 5, 7, true},
	{ltreeGiSTProcedureSpec{"_ltree_gist_options", []ltreeGiSTFormal{ltreeGiSTInternal}, 2278}, ltreeArrayGiSTOptionsSlot, 10, false},
}

type ltreeArrayGiSTOperand int

const (
	ltreeArrayGiSTArray ltreeArrayGiSTOperand = iota
	ltreeArrayGiSTPath
	ltreeArrayGiSTQuery
	ltreeArrayGiSTTextQuery
	ltreeArrayGiSTQueryArray
)

var ltreeArrayGiSTStrategies = [...]struct {
	number       int16
	operatorSlot int
	left, right  ltreeArrayGiSTOperand
}{
	{10, LtreeArrayOperatorStart + 2, ltreeArrayGiSTArray, ltreeArrayGiSTPath},       // <@(ltree[],ltree)
	{11, LtreeArrayOperatorStart + 3, ltreeArrayGiSTPath, ltreeArrayGiSTArray},       // @>(ltree,ltree[])
	{12, LtreeArrayOperatorStart + 4, ltreeArrayGiSTArray, ltreeArrayGiSTQuery},      // ~(ltree[],lquery)
	{13, LtreeArrayOperatorStart + 5, ltreeArrayGiSTQuery, ltreeArrayGiSTArray},      // ~(lquery,ltree[])
	{14, LtreeArrayOperatorStart + 10, ltreeArrayGiSTArray, ltreeArrayGiSTTextQuery}, // @(ltree[],ltxtquery)
	{15, LtreeArrayOperatorStart + 11, ltreeArrayGiSTTextQuery, ltreeArrayGiSTArray}, // @(ltxtquery,ltree[])
	{16, LtreeArrayOperatorStart + 8, ltreeArrayGiSTArray, ltreeArrayGiSTQueryArray}, // ?(ltree[],lquery[])
	{17, LtreeArrayOperatorStart + 9, ltreeArrayGiSTQueryArray, ltreeArrayGiSTArray}, // ?(lquery[],ltree[])
}

func (p *ltreeProvider) stageArrayGiST(stage Stage, ext *catalog.Extension, owner authorization.PrincipalRef, operands [5]ids.OID) error {
	input, storage := operands[ltreeArrayGiSTArray], ext.Members[LtreeGiSTStorageTypeSlot].ObjectID
	for _, spec := range ltreeArrayGiSTSupports {
		if spec.slot == LtreeGiSTDecompressSlot {
			continue // Shared ltree_decompress is already staged by stageGiST.
		}
		if err := p.stageGiSTProcedure(stage, ext, owner, spec.slot, spec.ltreeGiSTProcedureSpec, input, storage); err != nil {
			return err
		}
	}
	revision, err := stage.Revision()
	if err != nil {
		return err
	}
	family := &catalog.OperatorFamily{
		ObjectAddress: ext.Members[LtreeArrayGiSTFamilySlot], ObjectNamespace: ext.TargetNamespace, Extension: ext.Address(),
		ObjectRevision: revision, ObjectName: ltreeArrayGiSTClassName, Method: ltreeGiSTMethodOID, Owner: owner,
	}
	revision, err = stage.Revision()
	if err != nil {
		return err
	}
	class := &catalog.OperatorClass{
		ObjectAddress: ext.Members[LtreeArrayGiSTClassSlot], ObjectNamespace: ext.TargetNamespace, Extension: ext.Address(),
		ObjectRevision: revision, ObjectName: ltreeArrayGiSTClassName, Method: ltreeGiSTMethodOID, Owner: owner,
		Family: family.Address().ObjectID, InputType: input, StorageType: storage, Default: true,
	}
	if stage.LookupName(catalog.DescriptorNameKey(class)) != (ids.ObjectAddress{}) {
		return sqlstate.New("42710", `operator class "gist__ltree_ops" for access method "gist" already exists`)
	}
	if err := stage.Create(family); err != nil {
		return err
	}
	if err := stage.Create(class); err != nil {
		return err
	}
	for _, spec := range ltreeArrayGiSTStrategies {
		oid, err := stage.AllocateOID()
		if err != nil {
			return err
		}
		revision, err := stage.Revision()
		if err != nil {
			return err
		}
		if err := stage.Create(&catalog.OperatorFamilyOperator{
			ObjectAddress: ids.ObjectAddress{ClassID: ids.AccessMethodOperatorClassID, ObjectID: oid}, ObjectRevision: revision,
			Family: class.Family, Left: operands[spec.left], Right: operands[spec.right], Operator: ext.Members[spec.operatorSlot].ObjectID,
			Method: ltreeGiSTMethodOID, Number: spec.number, Purpose: 's',
		}); err != nil {
			return err
		}
	}
	for _, spec := range ltreeArrayGiSTSupports {
		oid, err := stage.AllocateOID()
		if err != nil {
			return err
		}
		revision, err := stage.Revision()
		if err != nil {
			return err
		}
		var internalOwner ids.ObjectAddress
		if spec.hard {
			internalOwner = class.Address()
		}
		if err := stage.Create(&catalog.OperatorFamilySupport{
			ObjectAddress: ids.ObjectAddress{ClassID: ids.AccessMethodProcedureClassID, ObjectID: oid}, ObjectRevision: revision,
			Family: class.Family, Left: input, Right: input, Function: ext.Members[spec.slot].ObjectID,
			InternalOwner: internalOwner, Number: spec.number, CatalogVisible: true,
		}); err != nil {
			return err
		}
	}
	return nil
}

func ltreeArrayGiSTInputOID(installation *catalog.Installation) (ids.OID, bool) {
	path, ok := installation.Declarations[3].(*catalog.Type)
	if !ok || path.Array == 0 {
		return 0, false
	}
	return ids.OID(path.Array), true
}

func ltreeArrayGiSTProcedureIdentity(in identityInput) (procedureIdentity, bool) {
	id := procedureIdentity{count: LtreeMemberCount, kind: catalog.FunctionRoutine, volatility: expr.Immutable, strict: in.slot != ltreeArrayGiSTOptionsSlot}
	if !isLtreeGiSTInstallation(in.ext) {
		return id, false
	}
	var spec ltreeGiSTProcedureSpec
	found := false
	for _, s := range ltreeArrayGiSTSupports {
		if s.slot != LtreeGiSTDecompressSlot && s.slot == in.slot {
			spec = s.ltreeGiSTProcedureSpec
			found = true
			break
		}
	}
	if !found {
		return id, false
	}
	usesInput, usesStorage := spec.result == ltreeGiSTInput, spec.result == ltreeGiSTStorage
	for _, arg := range spec.args {
		usesInput = usesInput || arg == ltreeGiSTInput
		usesStorage = usesStorage || arg == ltreeGiSTStorage
	}
	inputOID, ok := ltreeArrayGiSTInputOID(in.ext)
	if !ok {
		return id, false
	}
	storage := in.ext.Members[LtreeGiSTStorageTypeSlot]
	if usesInput {
		typ, err := ltreeRoleType(in.v, in.ext, "ltree[]")
		if err != nil || ids.OID(typ.ID()) != inputOID {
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
		in.p.Signature != catalog.ProcedureSignature(spec.appendSignature(signature[:0], inputOID, storage.ObjectID)) {
		return id, false
	}
	id.name, id.signature, id.result = spec.name, in.p.Signature, spec.result.oid(inputOID, storage.ObjectID)
	return id, true
}

func ltreeArrayGiSTReleasedClass(d catalog.Descriptor, address ids.ObjectAddress) bool {
	installation, ok := catalog.OriginInstallation(d)
	return ok && isLtreeGiSTInstallation(installation) && installation.Members[LtreeArrayGiSTClassSlot] == address
}

func validateLtreeArrayGiSTClassHeader(v catalog.Read, class *catalog.OperatorClass, family *catalog.OperatorFamily) (*sqltype.Descriptor, error) {
	installation, ok := catalog.OriginInstallation(class)
	if !ok || !isLtreeGiSTInstallation(installation) || class.Origin.Declaration != LtreeArrayGiSTClassSlot ||
		class.Method != ltreeGiSTMethodOID || !class.Default ||
		class.StorageType != installation.Members[LtreeGiSTStorageTypeSlot].ObjectID {
		return nil, errInvalidLtreeArrayGiSTBinding
	}
	inputOID, ok := ltreeArrayGiSTInputOID(installation)
	if !ok || class.InputType != inputOID {
		return nil, errInvalidLtreeArrayGiSTBinding
	}
	if ext, exists := v.Extension(installation.Cohort); exists && ext.Installation != installation {
		return nil, errInvalidLtreeArrayGiSTBinding
	}
	method, ok := v.AccessMethod(class.Method)
	if !ok || method.Native != catalog.GistAccessMethod {
		return nil, errInvalidLtreeArrayGiSTBinding
	}
	if family == nil || family.Address() != installation.Members[LtreeArrayGiSTFamilySlot] || class.Family != family.Address().ObjectID ||
		family.Method != class.Method || !ltreeGiSTDeclaration(family, installation, LtreeArrayGiSTFamilySlot) {
		return nil, errInvalidLtreeArrayGiSTBinding
	}
	if err := (catalog.OperatorClassProvider{}).Validate(v, class); err != nil {
		return nil, err
	}
	if err := (catalog.OperatorFamilyProvider{Class: ids.OperatorFamilyClassID}).Validate(v, family); err != nil {
		return nil, err
	}
	input, err := ltreeRoleType(v, installation, "ltree[]")
	if err != nil || ids.OID(input.ID()) != inputOID {
		return nil, errInvalidLtreeArrayGiSTBinding
	}
	storage, ok := v.Type(installation.Members[LtreeGiSTStorageTypeSlot])
	if !ok || storage.SQLType == nil || !storage.SQLType.IsLtreeGiST() || !ltreeGiSTDeclaration(storage, installation, LtreeGiSTStorageTypeSlot) {
		return nil, errInvalidLtreeArrayGiSTBinding
	}
	if err := ValidateTypeOrigin(v, storage); err != nil {
		return nil, err
	}
	return input, nil
}

func validateLtreeArrayGiSTSupport(v catalog.Read, class *catalog.OperatorClass, i int) error {
	installation := class.Origin.Installation
	spec := ltreeArrayGiSTSupports[i]
	address := installation.Members[spec.slot]
	var owner ids.ObjectAddress
	if spec.hard {
		owner = class.Address()
	}
	row, ok := v.FamilySupport(class.Family, class.InputType, class.InputType, spec.number)
	if !ok || row.Family != class.Family || row.Left != class.InputType || row.Right != class.InputType || row.Number != spec.number ||
		row.Function != address.ObjectID || row.InternalOwner != owner || !row.CatalogVisible || v.Get(row.Address()) != row {
		return errInvalidLtreeArrayGiSTBinding
	}
	if err := (catalog.OperatorFamilyProvider{Class: ids.AccessMethodProcedureClassID}).Validate(v, row); err != nil {
		return err
	}
	proc, ok := v.Procedure(address)
	if !ok || !ltreeGiSTDeclaration(proc, installation, spec.slot) || proc.Installed != ltreeGiSTRoutineDeclaration {
		return errInvalidLtreeArrayGiSTBinding
	}
	_, err := ProcedureSymbol(v, proc)
	return err
}

func validateLtreeArrayGiSTClassBindings(v catalog.Read, class *catalog.OperatorClass, family *catalog.OperatorFamily) error {
	if _, err := validateLtreeArrayGiSTClassHeader(v, class, family); err != nil {
		return err
	}
	for i, spec := range ltreeArrayGiSTSupports {
		if spec.hard {
			if err := validateLtreeArrayGiSTSupport(v, class, i); err != nil {
				return err
			}
		}
	}
	return nil
}

// LtreeArrayGiSTHasOptions recognizes only an authenticated stock gist__ltree_ops
// class and its genuine loose slot-10 options callback.
func LtreeArrayGiSTHasOptions(v catalog.Read, class sqltype.IndexClass) bool {
	if !class.IsGiST() || class.MethodOID() != ltreeGiSTMethodOID {
		return false
	}
	fact, ok := v.OperatorClass(ids.OID(class.OID()))
	if !ok || fact.Origin == nil || fact.Origin.Declaration != LtreeArrayGiSTClassSlot || !isLtreeGiSTInstallation(fact.Origin.Installation) {
		return false
	}
	current, ok := v.IndexClass(fact.Address().ObjectID)
	if !ok || !class.SameIdentity(current) {
		return false
	}
	family, _ := v.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: fact.Family})
	if _, err := validateLtreeArrayGiSTClassHeader(v, fact, family); err != nil {
		return false
	}
	return validateLtreeArrayGiSTSupport(v, fact, len(ltreeArrayGiSTSupports)-1) == nil
}

// LtreeArrayGiSTBinding authenticates the stock gist__ltree_ops class and its
// compression callback, returning the genuine ltree[] input descriptor.
func LtreeArrayGiSTBinding(v catalog.Read, class sqltype.IndexClass) (*sqltype.Descriptor, bool) {
	if !class.IsGiST() || class.MethodOID() != ltreeGiSTMethodOID {
		return nil, false
	}
	fact, ok := v.OperatorClass(ids.OID(class.OID()))
	if !ok || fact.Origin == nil || fact.Origin.Declaration != LtreeArrayGiSTClassSlot || !isLtreeGiSTInstallation(fact.Origin.Installation) {
		return nil, false
	}
	current, ok := v.IndexClass(fact.Address().ObjectID)
	if !ok || !class.SameIdentity(current) {
		return nil, false
	}
	family, _ := v.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: fact.Family})
	input, err := validateLtreeArrayGiSTClassHeader(v, fact, family)
	if err != nil {
		return nil, false
	}
	for i, spec := range ltreeArrayGiSTSupports {
		if spec.hard || spec.number == 3 {
			if err := validateLtreeArrayGiSTSupport(v, fact, i); err != nil {
				return nil, false
			}
		}
	}
	return input, true
}

// LtreeArrayGiSTStrategy checks whether operator is an active, authenticated
// search strategy (10..17) in the given gist__ltree_ops class's family.
func LtreeArrayGiSTStrategy(v catalog.Read, class sqltype.IndexClass, operator *catalog.Operator) (strategy int16, commuted bool, ok bool) {
	if operator == nil || !class.IsGiST() || class.MethodOID() != ltreeGiSTMethodOID {
		return 0, false, false
	}
	fact, exists := v.OperatorClass(ids.OID(class.OID()))
	if !exists || fact.Origin == nil || fact.Origin.Declaration != LtreeArrayGiSTClassSlot || !isLtreeGiSTInstallation(fact.Origin.Installation) {
		return 0, false, false
	}
	installation := fact.Origin.Installation
	inputOID, hasInput := ltreeArrayGiSTInputOID(installation)
	if !hasInput || fact.InputType != inputOID {
		return 0, false, false
	}
	query, hasQuery := installation.Declarations[0].(*catalog.Type)
	if !hasQuery || query.Array == 0 {
		return 0, false, false
	}
	operands := [5]ids.OID{
		ltreeArrayGiSTArray:      inputOID,
		ltreeArrayGiSTPath:       installation.Members[3].ObjectID,
		ltreeArrayGiSTQuery:      installation.Members[0].ObjectID,
		ltreeArrayGiSTTextQuery:  installation.Members[6].ObjectID,
		ltreeArrayGiSTQueryArray: ids.OID(query.Array),
	}
	for _, spec := range ltreeArrayGiSTStrategies {
		if installation.Members[spec.operatorSlot] != operator.Address() {
			continue
		}
		left, right := operands[spec.left], operands[spec.right]
		if operator.Left != left || operator.Right != right || !ltreeGiSTDeclaration(operator, installation, spec.operatorSlot) {
			return 0, false, false
		}
		row, found := v.FamilyOperator(fact.Family, left, right, spec.number, 's')
		if !found || row.Operator != operator.Address().ObjectID || row.Method != fact.Method || row.SortFamily != 0 || row.InternalOwner != (ids.ObjectAddress{}) {
			return 0, false, false
		}
		if err := ValidateProviderHeader(v, row, ids.AccessMethodOperatorClassID); err != nil {
			return 0, false, false
		}
		return spec.number, spec.number%2 == 1, true
	}
	return 0, false, false
}

func validateLtreeArrayGiSTRecipe(v catalog.Read, ext *catalog.Extension, base *catalog.Type, predecessorReplay bool) error {
	installation := ext.Installation
	members := installation.Members
	class, ok := v.OperatorClass(members[LtreeArrayGiSTClassSlot].ObjectID)
	if !ok || !ltreeGiSTDeclaration(class, installation, LtreeArrayGiSTClassSlot) {
		return errInvalidLtreeArrayGiSTBinding
	}
	family, _ := v.OperatorFamily(members[LtreeArrayGiSTFamilySlot])
	if err := validateLtreeArrayGiSTClassBindings(v, class, family); err != nil {
		return err
	}
	if class.Name() != ltreeArrayGiSTClassName || family.Name() != ltreeArrayGiSTClassName ||
		class.Owner != base.Owner || family.Owner != base.Owner {
		return errInvalidLtreeArrayGiSTBinding
	}
	for slot := ltreeArrayGiSTConsistentSlot; slot < LtreeMemberCount; slot++ {
		d := v.Get(members[slot])
		if d == nil || !ltreeGiSTDeclaration(d, installation, slot) || d.Address().ClassID != ltreeMemberClass(slot) ||
			d.Name() != installation.Declarations[slot].Name() || d.Namespace() != ext.TargetNamespace || catalog.ExtensionMembership(d) != ext.Address() {
			return errInvalidLtreeArrayGiSTBinding
		}
		if proc, ok := d.(*catalog.Procedure); ok {
			if proc.Owner != base.Owner || proc.Parallel != 0 {
				return errInvalidLtreeArrayGiSTBinding
			}
			for i, spec := range ltreeArrayGiSTSupports {
				if spec.slot != slot {
					continue
				}
				if proc.Name() != spec.name {
					return errInvalidLtreeArrayGiSTBinding
				}
				if !spec.hard {
					if err := validateLtreeArrayGiSTSupport(v, class, i); err != nil {
						return err
					}
				}
				break
			}
		}
	}
	// Validate shared ltree_decompress (support 4) row in array family.
	if err := validateLtreeArrayGiSTSupport(v, class, 3); err != nil {
		return err
	}
	return validateLtreeArrayGiSTStrategies(v, class, predecessorReplay)
}

func validateLtreeArrayGiSTStrategies(v catalog.Read, class *catalog.OperatorClass, predecessorReplay bool) error {
	installation := class.Origin.Installation
	query, ok := installation.Declarations[0].(*catalog.Type)
	if !ok || query.Array == 0 {
		return errInvalidLtreeArrayGiSTBinding
	}
	operands := [5]ids.OID{
		ltreeArrayGiSTArray:      class.InputType,
		ltreeArrayGiSTPath:       installation.Members[3].ObjectID,
		ltreeArrayGiSTQuery:      installation.Members[0].ObjectID,
		ltreeArrayGiSTTextQuery:  installation.Members[6].ObjectID,
		ltreeArrayGiSTQueryArray: ids.OID(query.Array),
	}
	roles := [5]string{"ltree[]", "ltree", "lquery", "ltxtquery", "lquery[]"}
	var checked [5]bool
	checked[ltreeArrayGiSTArray] = true // authenticated by the class header
	expected := len(ltreeArrayGiSTStrategies)
	for _, spec := range ltreeArrayGiSTStrategies {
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
			return errInvalidLtreeArrayGiSTBinding
		}
		if err := ValidateProviderHeader(v, row, ids.AccessMethodOperatorClassID); err != nil {
			return err
		}
		for _, role := range [2]ltreeArrayGiSTOperand{spec.left, spec.right} {
			if !checked[role] {
				typ, err := ltreeRoleType(v, installation, roles[role])
				if err != nil || ids.OID(typ.ID()) != operands[role] {
					return errInvalidLtreeArrayGiSTBinding
				}
				checked[role] = true
			}
		}
		op, ok := v.Operator(address)
		if !ok || op.Left != left || op.Right != right || op.Result != ids.OID(sqltype.Bool) || !ltreeGiSTDeclaration(op, installation, spec.operatorSlot) {
			return errInvalidLtreeArrayGiSTBinding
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
	if operators != expected || supports != len(ltreeArrayGiSTSupports) {
		return errInvalidLtreeArrayGiSTBinding
	}
	return nil
}

func ltreeArrayGiSTRecipeFamilyMember(installation *catalog.Installation, d catalog.Descriptor) bool {
	inputOID, ok := ltreeArrayGiSTInputOID(installation)
	if !ok {
		return false
	}
	switch m := d.(type) {
	case *catalog.OperatorFamilySupport:
		if m.Left != inputOID || m.Right != inputOID {
			return false
		}
		for _, spec := range ltreeArrayGiSTSupports {
			if m.Number == spec.number && m.Function == installation.Members[spec.slot].ObjectID {
				return true
			}
		}
	case *catalog.OperatorFamilyOperator:
		query, ok := installation.Declarations[0].(*catalog.Type)
		if !ok || query.Array == 0 {
			return false
		}
		operands := [5]ids.OID{
			ltreeArrayGiSTArray:      inputOID,
			ltreeArrayGiSTPath:       installation.Members[3].ObjectID,
			ltreeArrayGiSTQuery:      installation.Members[0].ObjectID,
			ltreeArrayGiSTTextQuery:  installation.Members[6].ObjectID,
			ltreeArrayGiSTQueryArray: ids.OID(query.Array),
		}
		for _, spec := range ltreeArrayGiSTStrategies {
			if m.Left == operands[spec.left] && m.Right == operands[spec.right] &&
				m.Number == spec.number && m.Purpose == 's' &&
				m.Operator == installation.Members[spec.operatorSlot].ObjectID {
				return true
			}
		}
	}
	return false
}

func ltreeArrayGiSTMissingLooseFamilyMembers(v catalog.Read, installation *catalog.Installation, missing []LtreeMissingFamilyMember) []LtreeMissingFamilyMember {
	inputOID, ok := ltreeArrayGiSTInputOID(installation)
	if !ok || v.Get(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: inputOID}) == nil {
		return missing
	}
	family, ok := v.OperatorFamily(installation.Members[LtreeArrayGiSTFamilySlot])
	if !ok || !ltreeGiSTDeclaration(family, installation, LtreeArrayGiSTFamilySlot) {
		return missing
	}
	familyOID := family.Address().ObjectID
	for _, spec := range ltreeArrayGiSTSupports {
		if spec.hard {
			continue
		}
		proc, ok := v.Procedure(installation.Members[spec.slot])
		if !ok || !ltreeGiSTDeclaration(proc, installation, spec.slot) {
			continue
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
		operands := [5]ids.OID{
			ltreeArrayGiSTArray:      inputOID,
			ltreeArrayGiSTPath:       installation.Members[3].ObjectID,
			ltreeArrayGiSTQuery:      installation.Members[0].ObjectID,
			ltreeArrayGiSTTextQuery:  installation.Members[6].ObjectID,
			ltreeArrayGiSTQueryArray: ids.OID(query.Array),
		}
		for _, spec := range ltreeArrayGiSTStrategies {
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
	return missing
}
