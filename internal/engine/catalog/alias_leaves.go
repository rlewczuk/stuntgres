package catalog

import (
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// ContainsAliasLeaf reports whether a datum of d can hold a reg* identity.
func ContainsAliasLeaf(d *sqltype.Descriptor) bool {
	return d != nil && (d.ContainsRegclass() || d.ContainsRegtype() || d.ContainsRegObject() || d.ContainsRegproc() ||
		d.ContainsOperatorAlias() || d.ContainsRegTS() || d.ContainsRegrole())
}

// AliasLeafAddress is the catalog identity a reg* scalar spells, owned or not.
func AliasLeafAddress(value sqltype.Value) (ids.ObjectAddress, error) {
	var class ids.OID
	var id uint32
	var err error
	switch value.Type().BaseType().ID() {
	case sqltype.Regclass:
		class = ids.RelationClassID
		id, err = value.ClassOID()
	case sqltype.Regproc, sqltype.Regprocedure:
		class = ids.ProcedureClassID
		id, err = value.ProcedureOID()
	case sqltype.Regoper, sqltype.Regoperator:
		class = ids.OperatorClassID
		id, err = value.OperatorOID()
	case sqltype.Regconfig:
		class = ids.TSConfigurationClassID
		id, err = value.RegTSOID()
	case sqltype.Regdictionary:
		class = ids.TSDictionaryClassID
		id, err = value.RegTSOID()
	case sqltype.Regrole:
		class = ids.RoleClassID
		id, err = value.RoleOID()
	default:
		return AliasAddress(value)
	}
	return ids.ObjectAddress{ClassID: class, ObjectID: ids.OID(id)}, err
}

// VisitAliasLeaves visits every non-NULL reg* leaf of value depth first. The
// visit order numbers the leaves: it is the same for any remapped datum of the
// same shape, so a leaf number is a stable provenance coordinate.
func VisitAliasLeaves(value sqltype.Value, visit func(ids.ObjectAddress) error) error {
	if value.IsNull() || !ContainsAliasLeaf(value.Type()) {
		return nil
	}
	base := value.Type().BaseType()
	if base.RangeType() != nil {
		return value.VisitRangeEndpoints(func(leaf sqltype.Value) error { return VisitAliasLeaves(leaf, visit) })
	}
	if base.IsComposite() {
		for i := range value.CompositeLen() {
			if err := VisitAliasLeaves(value.CompositeField(i), visit); err != nil {
				return err
			}
		}
		return nil
	}
	if base.IsArray() {
		for i := range value.ArrayLen() {
			if err := VisitAliasLeaves(value.ArrayElement(i), visit); err != nil {
				return err
			}
		}
		return nil
	}
	address, err := AliasLeafAddress(value)
	if err != nil {
		return err
	}
	return visit(address)
}

// UnownedAliasLeaves numbers the leaves whose nonzero identity names no object
// of the captured definition catalog: they are numbers, not object references.
// A nil role inquiry leaves role identities owned.
func UnownedAliasLeaves(view Read, reader DefinitionReader, role func(ids.OID) bool, value sqltype.Value) ([]int, error) {
	var unowned []int
	ordinal := -1
	err := VisitAliasLeaves(value, func(address ids.ObjectAddress) error {
		ordinal++
		if address.ObjectID == 0 {
			return nil
		}
		if address.ClassID == ids.RoleClassID {
			if role != nil && !role(address.ObjectID) {
				unowned = append(unowned, ordinal)
			}
			return nil
		}
		if _, ok := DescriptorAt(view, reader, address); ok {
			return nil
		}
		if address.ClassID == ids.ProcedureClassID {
			if _, ok := BuiltinRoutineIdentityByOID(address.ObjectID); ok {
				return nil
			}
		}
		unowned = append(unowned, ordinal)
		return nil
	})
	return unowned, err
}
