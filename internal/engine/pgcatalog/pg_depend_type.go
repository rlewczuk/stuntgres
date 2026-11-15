package pgcatalog

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
)

func (r *dependCollector) typ(d *catalog.Type) ([]DependEdge, error, bool) {
	if r.runtime.Pinned(r.catalog, d.Address()) {
		return nil, nil, false
	}
	if err := VisitTypeProcedureDependencies(r.ctx, r.catalog, d, func(address ids.ObjectAddress) bool {
		r.add(d.Address(), address, 'n')
		return true
	}); err != nil {
		return nil, err, true
	}
	if d.SQLType.IsArray() && !d.SQLType.IsCatalogVector() {
		r.add(d.Address(), ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(d.SQLType.Element().ID())}, 'i')
	} else if d.OwningRelation != (ids.ObjectAddress{}) && !d.SQLType.IsComposite() {
		r.add(d.Address(), d.OwningRelation, 'i')
	} else if d.SQLType.IsComposite() && r.catalog.MustRelation(d.OwningRelation).RelationKind != catalog.CompositeRelation {
		r.add(d.Address(), d.OwningRelation, 'i')
	} else {
		r.add(d.Address(), d.Namespace(), 'n')
		for _, dependency := range catalog.RangeDependencies(d) {
			kind := byte('n')
			if d.SQLType.IsMultirange() {
				kind = 'i'
			}
			r.add(d.Address(), dependency, kind)
		}
		if d.SQLType.IsDomain() {
			r.add(d.Address(), ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(d.SQLType.DomainBase().Type.ID())}, 'n')
			r.add(d.Address(), ids.ObjectAddress{ClassID: ids.CollationClassID, ObjectID: ids.OID(d.SQLType.DomainBase().Collation.ID)}, 'n')
			if d.DomainDefault != nil {
				for _, ref := range d.DomainDefault.Dependencies {
					r.add(d.Address(), ref.Address, 'n')
				}
			}
		}
	}
	if d.DomainNotNull != nil {
		r.add(ids.ObjectAddress{ClassID: 2606, ObjectID: d.DomainNotNull.OID}, d.Address(), 'a')
	}
	for _, check := range d.DomainChecks {
		if err := r.ctx.Err(); err != nil {
			return nil, err, true
		}
		owner := ids.ObjectAddress{ClassID: 2606, ObjectID: check.OID}
		refs, err := r.runtime.ExpressionReferences(r.ctx, r.catalog, check.Expression)
		if err != nil {
			return nil, err, true
		}
		for _, ref := range refs {
			if err := r.ctx.Err(); err != nil {
				return nil, err, true
			}
			r.add(owner, ref, 'n')
		}
	}
	return nil, nil, false
}
