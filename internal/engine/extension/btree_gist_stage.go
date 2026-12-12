package extension

import (
	"fmt"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func (p *btreeGiSTProvider) Stage(stage Stage, e *catalog.Extension, owner authorization.PrincipalRef) error {
	e.Members = make([]ids.ObjectAddress, len(btreeGiSTCatalog.declarations))
	for i, d := range btreeGiSTCatalog.declarations {
		oid, err := stage.AllocateOID()
		if err != nil {
			return err
		}
		e.Members[i] = ids.ObjectAddress{ClassID: d.class, ObjectID: oid}
	}
	for key := range btreeGiSTKeys {
		if err := stageBtreeGiSTKey(stage, e, owner, key); err != nil {
			return err
		}
	}
	acl := stage.CreationRoutineACL(owner, e.TargetNamespace)
	for i, d := range btreeGiSTCatalog.declarations {
		if d.class != ids.ProcedureClassID {
			continue
		}
		rev, err := stage.Revision()
		if err != nil {
			return err
		}
		var buf [54]byte
		signature, result := d.signature(buf[:0], e.Members)
		procedure := &catalog.Procedure{
			ObjectAddress: e.Members[i], ObjectNamespace: e.TargetNamespace, Extension: e.Address(),
			ObjectRevision: rev, ObjectName: d.name, Owner: owner, ACL: acl,
			Signature: catalog.ProcedureSignature(signature), Result: result, RoutineKind: catalog.FunctionRoutine,
			Volatility: expr.Immutable, Strict: true, Implementation: p, Display: d.display(),
			Installed: catalog.InstalledRoutineDeclaration{Parallel: d.parallel},
		}
		if stage.LookupName(catalog.DescriptorNameKey(procedure)) != (ids.ObjectAddress{}) {
			return sqlstate.New("42723", fmt.Sprintf(`function "%s" already exists with same argument types`, procedure.Name()))
		}
		if err := stage.Create(procedure); err != nil {
			return err
		}
	}
	for i, c := range btreeGiSTClasses {
		if err := stageBtreeGiSTClass(stage, e, owner, c, btreeGiSTCatalog.classes[i]); err != nil {
			return err
		}
	}
	return nil
}

func stageBtreeGiSTKey(stage Stage, e *catalog.Extension, owner authorization.PrincipalRef, key int) error {
	spec := btreeGiSTKeys[key]
	ns := e.TargetNamespace
	available, err := stage.DisplaceAssociatedArray(ns, spec.name)
	if err != nil {
		return err
	}
	view := stage.CurrentRead()
	if !available || catalog.RelationTypeNameOccupied(view, ns, spec.name) {
		return sqlstate.New("42710", fmt.Sprintf(`type "%s" already exists`, spec.name))
	}
	name := catalog.DependencyIdentifier(view.MustNamespace(ns).Name()) + "." + spec.name
	typ, err := sqltype.GiSTStorageKey(sqltype.ID(e.Members[btreeGiSTKeySlot(key)].ObjectID), spec.name, name, spec.length)
	if err != nil {
		return err
	}
	arrayOID, err := stage.AllocateOID()
	if err != nil {
		return err
	}
	array, err := sqltype.Array(sqltype.ID(arrayOID), stage.AssociatedArrayName(ns, spec.name), typ)
	if err != nil {
		return err
	}
	rev, err := stage.Revision()
	if err != nil {
		return err
	}
	acl, synthetic := stage.CreationTypeACL(owner, ns)
	if err := stage.Create(&catalog.Type{
		SQLType: typ, ObjectNamespace: ns, Extension: e.Address(), ObjectRevision: rev,
		Owner: owner, ACL: acl, ACLSyntheticDefault: synthetic, Array: array.ID(),
	}); err != nil {
		return err
	}
	return stage.Create(&catalog.Type{
		SQLType: array, ObjectNamespace: ns, ObjectRevision: rev, Owner: owner,
		ACL: authorization.DefaultBaseline(owner, authorization.DefaultTypes, false), ACLSyntheticDefault: true,
	})
}

func stageBtreeGiSTClass(stage Stage, e *catalog.Extension, owner authorization.PrincipalRef, spec btreeGiSTClassSpec, slots btreeGiSTClassSlots) error {
	newIdentity := func(class ids.OID) (ids.ObjectAddress, ids.DefinitionRevision, error) {
		oid, err := stage.AllocateOID()
		if err != nil {
			return ids.ObjectAddress{}, 0, err
		}
		rev, err := stage.Revision()
		return ids.ObjectAddress{ClassID: class, ObjectID: oid}, rev, err
	}
	var distance ids.OID
	if slots.distanceOperator != 0 {
		address := e.Members[slots.distanceOperator]
		rev, err := stage.Revision()
		if err != nil {
			return err
		}
		distance = address.ObjectID
		op := &catalog.Operator{
			ObjectAddress: address, ObjectNamespace: e.TargetNamespace, Extension: e.Address(),
			ObjectRevision: rev, ObjectName: "<->", Owner: owner, Left: spec.input, Right: spec.input,
			Result: spec.distanceResult(), Function: e.Members[slots.distance].ObjectID, Commutator: distance,
		}
		if stage.LookupName(catalog.DescriptorNameKey(op)) != (ids.ObjectAddress{}) {
			failure := sqlstate.New("42723", "operator <-> already exists")
			failure.Context = spec.operatorContext()
			return failure
		}
		if err := stage.Create(op); err != nil {
			return err
		}
	}
	name := btreeGiSTCatalog.declarations[slots.class].name
	if stage.LookupName(catalog.ClassNameKey(e.TargetNamespace, btreeGiSTMethod, name)) != (ids.ObjectAddress{}) {
		failure := sqlstate.New("42710", fmt.Sprintf(`operator class "%s" for access method "gist" already exists`, name))
		failure.Context = spec.classContext()
		return failure
	}
	familyAddress := stage.LookupName(catalog.FamilyNameKey(e.TargetNamespace, btreeGiSTMethod, name))
	view := stage.CurrentRead()
	if old, ok := view.AnyDefaultOperatorClass(btreeGiSTMethod, spec.input); ok {
		failure := sqlstate.New("42710", fmt.Sprintf(`could not make operator class "%s" be default for type %s`, name, spec.scriptType()))
		failure.Detail = fmt.Sprintf(`Operator class "%s" already is the default.`, old.Name())
		failure.Context = spec.classContext()
		return failure
	}
	type operatorIdentity struct {
		oid     ids.OID
		purpose byte
	}
	var existingOperators map[operatorIdentity]bool
	if familyAddress == (ids.ObjectAddress{}) {
		address, rev, err := newIdentity(ids.OperatorFamilyClassID)
		if err != nil {
			return err
		}
		family := &catalog.OperatorFamily{
			ObjectAddress: address, ObjectNamespace: e.TargetNamespace, Extension: e.Address(),
			ObjectRevision: rev, ObjectName: name, Owner: owner, Method: btreeGiSTMethod,
		}
		if err := stage.Create(family); err != nil {
			return err
		}
		familyAddress = address
		e.Members = append(e.Members, address)
	} else {
		family, ok := view.OperatorFamily(familyAddress)
		if !ok || family.Method != btreeGiSTMethod {
			return InvalidProviderDescriptor()
		}
		// Like CREATE OPERATOR CLASS without FAMILY, keep the existing family's
		// ownership and membership. Only the new declarations belong to us.
		existingOperators = make(map[operatorIdentity]bool)
		searchInput := spec.searchType()
		for _, m := range catalog.OfKind[*catalog.OperatorFamilyOperator](view.Descriptors()) {
			if m.Family == familyAddress.ObjectID &&
				(m.Left == searchInput && m.Right == searchInput || m.Left == spec.input && m.Right == spec.input) {
				existingOperators[operatorIdentity{m.Operator, m.Purpose}] = true
			}
		}
	}
	rev, err := stage.Revision()
	if err != nil {
		return err
	}
	class := &catalog.OperatorClass{
		ObjectAddress: e.Members[slots.class], ObjectNamespace: e.TargetNamespace, Extension: e.Address(),
		ObjectRevision: rev, ObjectName: name, Owner: owner,
		Method: btreeGiSTMethod, Family: familyAddress.ObjectID, InputType: spec.input,
		StorageType: e.Members[btreeGiSTKeySlot(spec.key)].ObjectID, Default: true,
	}
	if err := stage.Create(class); err != nil {
		return err
	}
	addOperator := func(input ids.OID, number int16, purpose byte, operator, sortFamily ids.OID) error {
		address, rev, err := newIdentity(ids.AccessMethodOperatorClassID)
		if err != nil {
			return err
		}
		member := &catalog.OperatorFamilyOperator{
			ObjectAddress: address, ObjectRevision: rev, Family: class.Family, Left: input, Right: input,
			Operator: operator, Method: class.Method, Number: number, Purpose: purpose, SortFamily: sortFamily,
		}
		if _, ok := view.FamilyOperator(class.Family, input, input, number, 's'); ok {
			return catalog.OperatorFamilyMemberCollision(member, false)
		}
		if _, ok := view.FamilyOperator(class.Family, input, input, number, 'o'); ok {
			return catalog.OperatorFamilyMemberCollision(member, false)
		}
		if existingOperators[operatorIdentity{operator, purpose}] {
			return catalog.OperatorFamilyMemberCollision(member, true)
		}
		return stage.Create(member)
	}
	searchInput := spec.searchType()
	for i, operator := range spec.search {
		if err := addOperator(searchInput, int16(i+1), 's', operator, 0); err != nil {
			return err
		}
	}
	if distance != 0 {
		if err := addOperator(spec.input, 15, 'o', distance, spec.sortFamily); err != nil {
			return err
		}
	}
	for i, slot := range slots.support {
		if slot == 0 {
			continue
		}
		address, rev, err := newIdentity(ids.AccessMethodProcedureClassID)
		if err != nil {
			return err
		}
		input := spec.input
		if i == 12 {
			input = btreeGiSTAny
		}
		memberOwner := catalog.FamilyMemberInternalOwner(view, class.Method, class.Family, input, input, int16(i), true, class)
		member := &catalog.OperatorFamilySupport{
			ObjectAddress: address, ObjectRevision: rev, Family: class.Family, Left: input, Right: input,
			Function: e.Members[slot].ObjectID, Number: int16(i), InternalOwner: memberOwner, CatalogVisible: true,
		}
		if _, ok := view.FamilySupport(class.Family, input, input, int16(i)); ok {
			return catalog.OperatorFamilyMemberCollision(member, false)
		}
		if err := stage.Create(member); err != nil {
			return err
		}
	}
	return nil
}
