package regobj

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// Dump names ordinary types by their qualified catalog identity. A reciprocal
// associated array uses element[] so replay does not depend on generated names.
func regtypeReference(view catalog.Read, id uint32) string {
	if id == 0 {
		return "-"
	}
	address := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(id)}
	if typ, ok := view.LookupType(sqltype.ID(id)); ok && typ.IsArray() {
		if array, associated := view.LookupArray(typ.Element()); associated && array == typ {
			return regtypeReference(view, uint32(typ.Element().ID())) + "[]"
		}
	}
	if d, ok := view.Find(address); ok {
		return catalog.QuoteIdentifier(view.Get(d.Namespace()).Name()) + "." + catalog.QuoteIdentifier(d.Name())
	}
	return TypeSpelling(view, nil, ids.OID(id))
}

type DumpAliasOutput struct{ Catalog catalog.Read }

func (r DumpAliasOutput) FormatRegtype(id uint32) (string, error) {
	return regtypeReference(r.Catalog, id), nil
}
func (r DumpAliasOutput) FormatRegcollation(id uint32) (string, error) {
	return ObjectSpelling(r.Catalog, nil, ids.CollationClassID, ids.OID(id)), nil
}
func (r DumpAliasOutput) FormatRegnamespace(id uint32) (string, error) {
	return ObjectSpelling(r.Catalog, nil, ids.NamespaceClassID, ids.OID(id)), nil
}

func RemapAliasDatum(value sqltype.Value, destination func(ids.ObjectAddress) ids.ObjectAddress) (sqltype.Value, error) {
	if value.IsNull() || !value.Type().ContainsRegtype() && !value.Type().ContainsRegObject() {
		return value, nil
	}
	if value.Type().BaseType().RangeType() != nil {
		mapped, err := value.MapRange(value.Type(), sqltype.RangeMapIdentity, func(leaf sqltype.Value, _ *sqltype.Descriptor) (sqltype.Value, error) {
			return RemapAliasDatum(leaf, destination)
		})
		return preserveMapped(value, mapped, err)
	}
	if value.Type().BaseType().IsComposite() {
		mapped, err := value.MapComposite(value.Type(), func(member sqltype.Value, _ *sqltype.Descriptor) (sqltype.Value, error) {
			return RemapAliasDatum(member, destination)
		})
		return preserveMapped(value, mapped, err)
	}
	if value.Type().BaseType().IsArray() {
		mapped, err := value.MapArray(value.Type(), func(element sqltype.Value, _ *sqltype.Descriptor) (sqltype.Value, error) {
			return RemapAliasDatum(element, destination)
		})
		return preserveMapped(value, mapped, err)
	}
	address, err := catalog.AliasAddress(value)
	if err != nil {
		return sqltype.Value{}, err
	}
	target := destination(address)
	if target == address {
		return value, nil
	}
	var physical sqltype.Value
	if address.ClassID == ids.TypeClassID {
		physical, err = sqltype.RegtypeValue(value.Type().BaseType(), uint32(target.ObjectID))
	} else {
		physical, err = sqltype.RegObjectValue(value.Type().BaseType(), uint32(target.ObjectID))
	}
	if err != nil {
		return sqltype.Value{}, err
	}
	if value.Type().IsDomain() {
		return value.Type().Wrap(physical)
	}
	return physical, nil
}
