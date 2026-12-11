package regobj

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// RemapAliasLeaves maps every reg* identity in value except role identities.
// Leaves carry the numbering of catalog.VisitAliasLeaves, so that a caller can
// keep a numeric leaf that names no object apart from an equal object identity.
func RemapAliasLeaves(value sqltype.Value, destination func(leaf int, address ids.ObjectAddress) ids.ObjectAddress) (sqltype.Value, error) {
	ordinal := -1
	return remapAliasLeaves(value, &ordinal, destination)
}

func preserveMapped(source, mapped sqltype.Value, err error) (sqltype.Value, error) {
	if err != nil {
		return sqltype.Value{}, err
	}
	return mapped.PreserveRepresentation(source), nil
}

func remapAliasLeaves(value sqltype.Value, ordinal *int, destination func(int, ids.ObjectAddress) ids.ObjectAddress) (sqltype.Value, error) {
	if value.IsNull() || !catalog.ContainsAliasLeaf(value.Type()) {
		return value, nil
	}
	child := func(member sqltype.Value, _ *sqltype.Descriptor) (sqltype.Value, error) {
		return remapAliasLeaves(member, ordinal, destination)
	}
	base := value.Type().BaseType()
	switch {
	case base.RangeType() != nil:
		mapped, err := value.MapRange(value.Type(), sqltype.RangeMapIdentity, child)
		return preserveMapped(value, mapped, err)
	case base.IsComposite():
		mapped, err := value.MapComposite(value.Type(), child)
		return preserveMapped(value, mapped, err)
	case base.IsArray():
		mapped, err := value.MapArray(value.Type(), child)
		return preserveMapped(value, mapped, err)
	}
	*ordinal++
	leaf := *ordinal
	address := func(old ids.ObjectAddress) ids.ObjectAddress { return destination(leaf, old) }
	oid := func(class ids.OID) func(ids.OID) ids.OID {
		return func(id ids.OID) ids.OID { return address(ids.ObjectAddress{ClassID: class, ObjectID: id}).ObjectID }
	}
	switch base.ID() {
	case sqltype.Regclass:
		return RemapClassDatum(value, oid(ids.RelationClassID))
	case sqltype.Regproc, sqltype.Regprocedure:
		return RemapRoutineDatum(value, oid(ids.ProcedureClassID))
	case sqltype.Regoper, sqltype.Regoperator:
		return RemapOperatorDatum(value, oid(ids.OperatorClassID))
	case sqltype.Regconfig, sqltype.Regdictionary:
		return RemapTextSearchDatum(value, address)
	case sqltype.Regrole:
		return value, nil
	}
	return RemapAliasDatum(value, address)
}
