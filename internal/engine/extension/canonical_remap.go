package extension

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

func canonicalDeclarationRemapper(mapping map[ids.ObjectAddress]ids.ObjectAddress, body func(sqltype.StructuralTree) (sqltype.StructuralTree, error), types func(*sqltype.Descriptor) *sqltype.Descriptor) func(catalog.Descriptor) (catalog.Descriptor, error) {
	address := func(a ids.ObjectAddress) ids.ObjectAddress {
		if next, ok := mapping[a]; ok {
			return next
		}
		return a
	}
	return func(d catalog.Descriptor) (catalog.Descriptor, error) {
		if d == nil {
			return nil, nil
		}
		if t, ok := d.(*catalog.Type); ok {
			typ, namespace, extension, relation := types(t.SQLType), address(t.Namespace()), address(t.Extension), address(t.OwningRelation)
			array := sqltype.ID(address(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(t.Array)}).ObjectID)
			if typ == t.SQLType && namespace == t.Namespace() && extension == t.Extension && relation == t.OwningRelation && array == t.Array {
				return t, nil
			}
			n := *t
			n.SQLType = typ
			n.ObjectNamespace = namespace
			n.Extension = extension
			n.OwningRelation = relation
			n.Array = array
			return &n, nil
		}
		if foreign, ok := d.(*catalog.ForeignObject); ok {
			n := *foreign
			n.ObjectAddress = address(foreign.Address())
			n.Extension = address(foreign.Extension)
			n.Wrapper, n.Server = address(foreign.Wrapper), address(foreign.Server)
			n.Handler, n.Validator = address(foreign.Handler), address(foreign.Validator)
			if n.ObjectAddress == foreign.ObjectAddress &&
				n.Extension == foreign.Extension &&
				n.Wrapper == foreign.Wrapper &&
				n.Server == foreign.Server &&
				n.Handler == foreign.Handler &&
				n.Validator == foreign.Validator {
				return foreign, nil
			}
			return &n, nil
		}
		// Canonical snapshots have no origin. Their routine/operator/text-search
		// address-bearing declarations share the actual descriptor remap owner.
		return remapDeclarationBody(remapDescriptor(d, mapping, func(i *catalog.Installation) *catalog.Installation { return i }), body)
	}
}
