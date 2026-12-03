package pgcatalog

import (
	"fmt"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
)

func (r *dependCollector) relationConstraints(d *catalog.Relation) error {
	for _, c := range d.Constraints.NotNull {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		r.add(ids.ObjectAddress{ClassID: 2606, ObjectID: c.OID}, r.attribute(d.Address(), c.Attribute), 'a')
	}
	for _, c := range d.Constraints.Unique {
		if c.Parent != 0 {
			r.add(ids.ObjectAddress{ClassID: 2606, ObjectID: c.OID}, ids.ObjectAddress{ClassID: 2606, ObjectID: c.Parent}, 'P')
			r.add(ids.ObjectAddress{ClassID: 2606, ObjectID: c.OID}, d.Address(), 'S')
		}
		for _, sub := range c.Attributes {
			if err := r.ctx.Err(); err != nil {
				return err
			}
			r.add(ids.ObjectAddress{ClassID: 2606, ObjectID: c.OID}, r.attribute(d.Address(), sub), 'a')
		}
		index, ok := r.catalog.Relation(c.Index)
		if !ok || index.SQLIndex == nil {
			return fmt.Errorf("stuntgres: missing unique dependency index")
		}
		for _, sub := range index.SQLIndex.Include {
			if err := r.ctx.Err(); err != nil {
				return err
			}
			r.add(ids.ObjectAddress{ClassID: 2606, ObjectID: c.OID}, r.attribute(d.Address(), sub), 'a')
		}
	}
	for _, f := range d.Constraints.ForeignKeys {
		owner := ids.ObjectAddress{ClassID: 2606, ObjectID: f.OID}
		if f.ParentOID != 0 {
			parent := ids.ObjectAddress{ClassID: 2606, ObjectID: f.ParentOID}
			if f.TriggerOIDs[0] != 0 {
				r.add(owner, parent, 'i')
			} else {
				r.add(owner, parent, 'P')
				r.add(owner, d.Address(), 'S')
			}
		}
		for _, sub := range f.Attributes {
			r.add(owner, r.attribute(d.Address(), sub), 'a')
		}
		for _, sub := range f.Referenced {
			r.add(owner, r.attribute(f.Target, sub), 'n')
		}
		r.add(owner, f.Index, 'n')
	}
	for _, c := range d.Constraints.Exclusion {
		index, ok := r.catalog.Relation(c.Index)
		if !ok || index.SQLIndex == nil {
			return fmt.Errorf("stuntgres: missing exclusion dependency index")
		}
		owner := ids.ObjectAddress{ClassID: 2606, ObjectID: c.OID}
		if c.Parent != 0 {
			r.add(owner, ids.ObjectAddress{ClassID: 2606, ObjectID: c.Parent}, 'P')
			r.add(owner, d.Address(), 'S')
		}
		for _, key := range index.SQLIndex.Keys {
			if key.Derived == nil {
				r.add(owner, r.attribute(d.Address(), key.Attribute), 'a')
				continue
			}
			refs, err := r.runtime.ExpressionReferences(r.ctx, r.catalog, key.Derived.Definition)
			if err != nil {
				return err
			}
			for _, ref := range refs {
				if ref.ClassID == ids.RelationClassID && ref.ObjectID == d.Address().ObjectID && ref.SubID != 0 {
					r.add(owner, ref, 'a')
				}
				r.add(owner, ref, 'n')
			}
		}
		for _, sub := range index.SQLIndex.Include {
			r.add(owner, r.attribute(d.Address(), sub), 'a')
		}
		if predicate := index.SQLIndex.Predicate; predicate != nil {
			refs, err := r.runtime.ExpressionReferences(r.ctx, r.catalog, predicate.Definition)
			if err != nil {
				return err
			}
			for _, ref := range refs {
				if ref.ClassID == ids.RelationClassID && ref.ObjectID == d.Address().ObjectID && ref.SubID != 0 {
					r.add(owner, ref, 'a')
				}
				r.add(owner, ref, 'n')
			}
		}
	}
	for _, c := range d.Constraints.Check {
		owner := ids.ObjectAddress{ClassID: 2606, ObjectID: c.OID}
		refs, err := r.runtime.ExpressionReferences(r.ctx, r.catalog, c.Expression)
		if err != nil {
			return err
		}
		columns := false
		for _, ref := range refs {
			if err := r.ctx.Err(); err != nil {
				return err
			}
			if ref.ClassID == ids.RelationClassID && ref.ObjectID == d.Address().ObjectID && ref.SubID != 0 {
				r.add(owner, ref, 'a')
				columns = true
			}
			r.add(owner, ref, 'n')
		}
		if !columns {
			r.add(owner, d.Address(), 'a')
		}
	}
	return nil
}

func (r *dependCollector) relationDefaults(d *catalog.Relation) error {
	for sub, definition := range d.ColumnMeta.Defaults {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		owner := ids.ObjectAddress{ClassID: 2604, ObjectID: definition.OID}
		r.add(owner, r.attribute(d.Address(), sub), 'a')
		if err := r.expression(owner, definition.Expression, d.Address(), 'n'); err != nil {
			return err
		}
	}
	for sub, definition := range d.ColumnMeta.Generations {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		owner := ids.ObjectAddress{ClassID: 2604, ObjectID: definition.OID}
		r.add(owner, r.attribute(d.Address(), sub), 'i')
		if err := r.expression(owner, definition.Expression, d.Address(), 'n'); err != nil {
			return err
		}
	}
	return nil
}

func (r *dependCollector) relationRulesAndTriggers(d *catalog.Relation) error {
	if err := d.VisitRules(func(rule catalog.RuleFact) error {
		owner := ids.ObjectAddress{ClassID: 2618, ObjectID: rule.OID}
		r.add(owner, d.Address(), 'a')
		for _, ref := range rule.References {
			r.add(owner, ref, 'n')
		}
		return nil
	}); err != nil {
		return err
	}
	if err := d.VisitTriggers(func(trigger catalog.TriggerFact) error {
		owner := ids.ObjectAddress{ClassID: 2620, ObjectID: trigger.OID}
		r.add(owner, d.Address(), 'a')
		if c := trigger.Constraint; c.OID != 0 {
			r.add(ids.ObjectAddress{ClassID: 2606, ObjectID: c.OID}, owner, 'i')
			r.add(ids.ObjectAddress{ClassID: 2606, ObjectID: c.OID}, d.Address(), 'a')
			if c.From != (ids.ObjectRef{}) {
				r.add(owner, c.From.Address, 'a')
			}
		}
		for _, reference := range trigger.References {
			r.add(owner, reference, 'n')
		}
		for _, extension := range trigger.AutoExtensions {
			r.add(owner, extension, 'x')
		}
		if trigger.Parent.ObjectID != 0 {
			r.add(owner, trigger.Parent, 'P')
			r.add(owner, d.Address(), 'S')
		}
		return nil
	}); err != nil {
		return err
	}
	if d.View != nil {
		owner := ids.ObjectAddress{ClassID: 2618, ObjectID: d.ReturnRuleOID()}
		refs, err := r.runtime.ViewReferences(r.ctx, r.catalog, d)
		if err != nil {
			return err
		}
		for _, ref := range refs {
			if err := r.ctx.Err(); err != nil {
				return err
			}
			r.add(owner, ref, 'n')
		}
	}
	return nil
}
