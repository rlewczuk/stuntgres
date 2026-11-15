package pgcatalog

import (
	"fmt"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
)

func (r *dependCollector) procedure(d *catalog.Procedure, procedureReferences map[ids.ObjectAddress]struct{}) ([]DependEdge, error, bool) {
	r.add(d.Address(), catalog.RangeConstructorOwner(d), 'i')
	if constructor := d.RangeConstructor; constructor != nil {
		if err := catalog.ValidateRangeConstructor(r.catalog, d); err != nil {
			return nil, err, true
		}
		r.add(d.Address(), catalog.RangeConstructorOwner(d), 'n')
		switch constructor.Form {
		case catalog.RangeConstructorTwo, catalog.RangeConstructorThree:
			definition, _ := constructor.Type.RangeDefinition()
			r.add(d.Address(), ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(definition.Subtype.Type.ID())}, 'n')
		case catalog.MultirangeConstructorOne:
			r.add(d.Address(), ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(constructor.Type.RangeType().ID())}, 'n')
		case catalog.MultirangeConstructorMany:
			array, ok := r.catalog.LookupArray(constructor.Type.RangeType())
			if !ok {
				return nil, fmt.Errorf("missing generated constructor array dependency"), true
			}
			r.add(d.Address(), ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(array.ID())}, 'n')
		}
	}
	clear(procedureReferences)
	declaration := func(address ids.ObjectAddress) bool {
		if _, exists := procedureReferences[address]; !exists {
			procedureReferences[address] = struct{}{}
			r.add(d.Address(), address, 'n')
		}
		return true
	}
	catalog.VisitProcedureDeclarationDependencies(d, declaration)
	if !catalog.VisitProcedureCapturedDefinitionDependencies(r.catalog, r.catalog, d, func(address ids.ObjectAddress) bool {
		r.add(d.Address(), address, 'n')
		return true
	}) {
		return nil, ids.ErrCatalogReplaced, true
	}
	if r.runtime.InstalledProcedure(d) {
		if !d.Origin.Valid(d.Address()) || d.Implementation == nil || d.Origin.Installation.Implementation != d.Implementation {
			return nil, fmt.Errorf("stuntgres: missing installed codec authority"), true
		}
		if err := catalog.VisitInstalledProcedureTypes(d, declaration); err != nil {
			return nil, err, true
		}
	}
	return nil, nil, false
}
