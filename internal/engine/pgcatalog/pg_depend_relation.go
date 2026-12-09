package pgcatalog

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
)

func (r *dependCollector) relation(d *catalog.Relation) ([]DependEdge, error, bool) {
	// Explicit return-rule ownership also belongs to virtual catalog
	// views; ordinary catalog-row dependency suppression follows it.
	if rule := d.ReturnRuleOID(); rule != 0 {
		r.add(ids.ObjectAddress{ClassID: 2618, ObjectID: rule}, d.Address(), 'i')
	}
	if d.Foreign != nil {
		r.add(d.Address(), d.Foreign.Server, 'n')
	}
	if d.RelationKind == catalog.CatalogRelation || catalog.IsCatalogIndex(d) {
		return nil, nil, false
	}
	for _, extension := range d.AutoExtensions {
		r.add(d.Address(), extension, 'x')
	}
	if err := r.relationPolicies(d); err != nil {
		return nil, err, true
	}
	r.add(d.Address(), d.OfType, 'n')
	if d.TableMethod != 0 {
		r.add(d.Address(), ids.ObjectAddress{ClassID: ids.AccessMethodClassID, ObjectID: d.TableMethod}, 'n')
	}
	if descriptorDone, err := r.relationIndexes(d); err != nil {
		return nil, err, true
	} else if descriptorDone {
		return nil, nil, false
	}
	if err := r.relationOwnership(d); err != nil {
		return nil, err, true
	}
	if err := r.relationColumns(d); err != nil {
		return nil, err, true
	}
	if err := r.relationConstraints(d); err != nil {
		return nil, err, true
	}
	if err := r.relationDefaults(d); err != nil {
		return nil, err, true
	}
	if err := r.relationRulesAndTriggers(d); err != nil {
		return nil, err, true
	}
	return nil, nil, false
}

func (r *dependCollector) relationPolicies(d *catalog.Relation) error {
	for _, policy := range d.Security.Policies {
		owner := ids.ObjectAddress{ClassID: ids.PolicyClassID, ObjectID: policy.OID}
		r.add(owner, d.Address(), 'a')
		if err := policy.VisitExpressions(func(condition expr.Expr) error {
			return r.expression(owner, condition, d.Address(), 'n')
		}); err != nil {
			return err
		}
	}
	return nil
}

func (r *dependCollector) relationIndexes(d *catalog.Relation) (descriptorDone bool, err error) {
	if d.SQLIndex != nil {
		definition := d.SQLIndex
		if definition.PartitionParent != (ids.ObjectAddress{}) {
			r.add(d.Address(), definition.PartitionParent, 'P')
			r.add(d.Address(), definition.Parent, 'S')
		}
		if definition.Constraint != nil {
			r.add(d.Address(), ids.ObjectAddress{ClassID: 2606, ObjectID: definition.Constraint.OID}, 'i')
			classes := make(map[uint32]bool)
			for _, key := range definition.Keys {
				if oid := key.Class.OID(); oid != 0 && !classes[oid] {
					classes[oid] = true
					r.add(d.Address(), ids.ObjectAddress{ClassID: ids.OperatorClassCatalogID, ObjectID: ids.OID(oid)}, 'n')
				}
			}
			return true, nil
		}
		// Simple/INCLUDE ownership is a separate pass from expressions.
		attrs := make(map[int32]struct{})
		for _, key := range definition.Keys {
			if err := r.ctx.Err(); err != nil {
				return false, err
			}
			if sub, simple := r.runtime.IndexSimpleAttribute(definition.Parent, key); simple {
				// Parenthesized direct Vars retain simple-key ownership.
				attrs[sub] = struct{}{}
			}
		}
		for _, sub := range definition.Include {
			if err := r.ctx.Err(); err != nil {
				return false, err
			}
			attrs[sub] = struct{}{}
		}
		if len(attrs) == 0 {
			r.add(d.Address(), definition.Parent, 'a')
		}
		for sub := range attrs {
			if err := r.ctx.Err(); err != nil {
				return false, err
			}
			r.add(d.Address(), r.attribute(definition.Parent, sub), 'a')
		}
		// All expression keys share one collection, so repeated inputs
		// across keys do not create repeated dependency records.
		addresses, err := r.runtime.IndexReferences(r.ctx, r.catalog, definition)
		if err != nil {
			return false, err
		}
		for _, ref := range addresses {
			if err := r.ctx.Err(); err != nil {
				return false, err
			}
			flavor := byte('n')
			if ref.ClassID == definition.Parent.ClassID && ref.ObjectID == definition.Parent.ObjectID {
				flavor = 'a'
				if _, exists := attrs[ref.SubID]; exists {
					continue
				}
			}
			r.add(d.Address(), ref, flavor)
		}
		return true, nil
	}
	return false, nil
}

func (r *dependCollector) relationOwnership(d *catalog.Relation) error {
	if d.RelationKind == catalog.CompositeRelation {
		r.add(d.Address(), ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(d.RowType)}, 'i')
	} else {
		r.add(d.Address(), d.Namespace(), 'n')
	}
	if d.Inheritance != nil {
		for _, parent := range d.Inheritance.Parents {
			r.add(d.Address(), parent.Relation, 'n')
		}
	}
	if d.Membership != nil {
		r.add(d.Address(), d.Membership.Parent, 'a')
	}
	if d.Partition != nil {
		addresses, err := r.runtime.PartitionReferences(r.ctx, r.catalog, d)
		if err != nil {
			return err
		}
		for _, referenced := range addresses {
			r.add(d.Address(), referenced, 'n')
		}
	}
	return nil
}

func (r *dependCollector) relationColumns(d *catalog.Relation) error {
	for i, column := range d.Columns {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		owner := r.attribute(d.Address(), d.Attributes[i])
		r.add(owner, ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(column.Usage.Type.ID())}, 'n')
		r.add(owner, ids.ObjectAddress{ClassID: ids.CollationClassID, ObjectID: ids.OID(column.Usage.Collation.ID)}, 'n')
	}
	if d.Sequence != nil && d.Sequence.Owned != (ids.ObjectAddress{}) {
		flavor := byte('a')
		if d.Sequence.Identity {
			flavor = 'i'
		}
		r.add(d.Address(), d.Sequence.Owned, flavor)
	}
	return nil
}
