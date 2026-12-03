package view

import (
	"slices"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/typedef"
)

func (dc *dropClosure) visitRelation(a, target, root ids.ObjectAddress, d *catalog.Relation, direct *[]table.DomainDependency) (error, bool) {
	if replacement, ok := dc.r.Replacement(a).(*catalog.Relation); ok {
		d = replacement
	}
	if d.Foreign != nil && d.Foreign.Server == target {
		*direct = append(
			*direct,
			table.DomainDependency{Address: a, Target: target, Root: root, OID: a.ObjectID, Label: stored.DependencyObject(dc.base, a, dc.path), Relation: d},
		)
		(*direct)[len(*direct)-1].Normal = true
	}
	if d.RelationKind == catalog.CompositeRelation && target == (ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(d.RowType)}) {
		*direct = append(*direct, table.DomainDependency{Address: a, Target: target, Root: root, OID: a.ObjectID, Relation: d, Automatic: true})
		return nil, false
	}
	if MaterializedExtensionDepends(d, target) {
		*direct = append(
			*direct,
			table.DomainDependency{
				Address:   a,
				Target:    target,
				Root:      root,
				OID:       a.ObjectID,
				Relation:  d,
				Automatic: true,
				Label:     "materialized view " + stored.DependencyRelationName(dc.base, d, dc.path),
			},
		)
	}
	if d.Membership != nil && d.Membership.Parent == target {
		*direct = append(*direct, table.DomainDependency{Address: a, Target: target, Root: root, OID: a.ObjectID, Relation: d, Automatic: true})
	}
	if catalog.PartitionKeyDependsOn(d, target) {
		*direct = append(
			*direct,
			table.DomainDependency{
				Address:  a,
				Target:   target,
				Root:     root,
				OID:      a.ObjectID,
				Relation: d,
				Label:    "table " + stored.DependencyRelationName(dc.base, d, dc.path),
			},
		)
		(*direct)[len(*direct)-1].Normal = true
		return nil, false
	}
	if d.SQLIndex != nil {
		depends, automatic := false, false
		for _, key := range d.SQLIndex.Keys {
			depends = depends || target == (ids.ObjectAddress{ClassID: ids.CollationClassID, ObjectID: ids.OID(key.Collation)})
			depends = depends || target == (ids.ObjectAddress{ClassID: ids.OperatorClassCatalogID, ObjectID: ids.OID(key.Class.OID())})
			if key.Derived != nil {
				for _, dep := range key.Derived.Dependencies {
					depends = depends || dep.Address == target
					automatic = automatic || dc.droppedColumns[dep.Address]
				}
			}
		}
		if predicate := d.SQLIndex.Predicate; predicate != nil {
			for _, dep := range predicate.Dependencies {
				depends = depends || dep.Address == target
				automatic = automatic || dc.droppedColumns[dep.Address]
			}
		}
		if depends {
			// Same-index relation references are AUTO; external
			// expression/type providers are independently NORMAL.
			normal := target.ClassID != d.SQLIndex.Parent.ClassID || target.ObjectID != d.SQLIndex.Parent.ObjectID
			if normal {
				dc.markNormal(a)
			}
			if !automatic {
				*direct = append(
					*direct,
					table.DomainDependency{
						Address:  a,
						Target:   target,
						Root:     root,
						OID:      a.ObjectID,
						Label:    "index " + stored.DependencyRelationName(dc.base, d, dc.path),
						Relation: d,
						Normal:   normal,
					},
				)
			}
		}
		return nil, false
	}
	var name string
	for _, rule := range stored.RulesOf(d) {
		if RuleDepends(dc.base, rule, target) {
			if name == "" {
				name = stored.DependencyRelationName(dc.base, d, dc.path)
			}
			*direct = append(
				*direct,
				table.DomainDependency{
					Address:  ids.ObjectAddress{ClassID: 2618, ObjectID: rule.OID},
					Target:   target,
					Root:     root,
					OID:      rule.OID,
					Label:    "rule " + catalog.DependencyIdentifier(rule.Name) + " on " + catalog.RelationDiagnosticKind(d) + " " + name,
					Relation: d,
				},
			)
			(*direct)[len(*direct)-1].Normal = true
		}
	}
	for _, trigger := range stored.TriggersOf(d) {
		p := trigger.Parts()
		automatic := p.Relation.Address == target || p.Parent == target || p.Constraint.From.Address == target || slices.Contains(p.AutoExtensions, target)
		if automatic || stored.TriggerDepends(trigger, target) {
			if name == "" {
				name = stored.DependencyRelationName(dc.base, d, dc.path)
			}
			*direct = append(
				*direct,
				table.DomainDependency{
					Address:   ids.ObjectAddress{ClassID: 2620, ObjectID: trigger.OID()},
					Target:    target,
					Root:      root,
					OID:       trigger.OID(),
					Automatic: automatic,
					Label:     "trigger " + catalog.DependencyIdentifier(trigger.Name()) + " on table " + name,
					Relation:  d,
				},
			)
			(*direct)[len(*direct)-1].Normal = stored.TriggerDepends(trigger, target) && p.Relation.Address != target && p.Parent != target
		}
	}
	if d.View != nil {
		if ViewDepends(d, target) {
			passive := false
			if dc.compositeDefaultOrder || dc.domainRootOrder || dc.extensionOrder {
				var err error
				passive, err = PassiveTypeDependency(dc.r, d, target, dc.extensionOrder)
				if err != nil {
					return err, true
				}
			}
			// Lifetime captures retain selected-column datatypes,
			// but only explicit SQL type references own a direct
			// type-to-view dependency. Passive captures must not
			// preempt the real output/source-column owner paths.
			if !passive {
				if name == "" {
					name = stored.DependencyRelationName(dc.base, d, dc.path)
				}
				// The NORMAL edge is on _RETURN; its INTERNAL owner
				// reverses to this view. The rule's own identity,
				// remintable apart from the view's, orders the reach.
				// Namespace/AUTO view reaches do not confer the
				// rule's independent NORMAL flag.
				rule := ids.ObjectAddress{ClassID: 2618, ObjectID: d.View.RuleOID()}
				*direct = append(
					*direct,
					table.DomainDependency{
						Address:  a,
						Target:   target,
						Root:     root,
						OID:      a.ObjectID,
						Label:    catalog.RelationDiagnosticKind(d) + " " + name,
						Relation: d,
						Normal:   true,
						Via:      rule,
					},
				)
				dc.markNormal(rule)
			}
		}
		// Output columns have their own datatype dependencies, just
		// like table columns. Visiting them can reach another view's
		// _RETURN owner before that owner's source table is visited.
		// Do not flatten these paths into a whole-view type edge.
		if dc.domainRootOrder || dc.extensionOrder {
			for i, c := range d.Columns {
				if typedef.UsageDependsOn(c.Usage, target) {
					column := a
					column.SubID = d.Attributes[i]
					*direct = append(
						*direct,
						table.DomainDependency{
							Address: column,
							Target:  target,
							Root:    root,
							OID:     a.ObjectID,
							Ordinal: column.SubID,
							Label: "column " + catalog.DependencyIdentifier(c.Name) + " of " + catalog.RelationDiagnosticKind(d) + " " + stored.DependencyRelationName(
								dc.base,
								d,
								dc.path,
							),
							Relation: d,
							Column:   c.Name,
						},
					)
					(*direct)[len(*direct)-1].Normal = true
				}
			}
		}
		return nil, false
	}
	if d.RelationKind != catalog.TableRelation &&
		d.RelationKind != catalog.PartitionedRelation &&
		d.RelationKind != catalog.CompositeRelation &&
		d.RelationKind != catalog.ForeignRelation {
		return nil, false
	}
	if name == "" {
		name = stored.DependencyRelationName(dc.base, d, dc.path)
	}
	if d.OfType == target {
		*direct = append(*direct, table.DomainDependency{Address: a, Target: target, Root: root, OID: a.ObjectID, Label: "table " + name, Relation: d})
		(*direct)[len(*direct)-1].Normal = true
		return nil, false
	}
	if d.Inheritance != nil {
		for _, parent := range d.Inheritance.Parents {
			if parent.Relation == target {
				*direct = append(
					*direct,
					table.DomainDependency{Address: a, Target: target, Root: root, OID: a.ObjectID, Label: catalog.RelationDiagnosticKind(d) + " " + name, Relation: d},
				)
				(*direct)[len(*direct)-1].Normal = true
				break
			}
		}
	}
	for _, policy := range d.Security.Policies {
		if policyDepends(policy, target) {
			*direct = append(
				*direct,
				table.DomainDependency{
					Address:  ids.ObjectAddress{ClassID: ids.PolicyClassID, ObjectID: policy.OID},
					Target:   target,
					Root:     root,
					OID:      policy.OID,
					Label:    "policy " + catalog.DependencyIdentifier(policy.Name) + " on table " + name,
					Relation: d,
				},
			)
			(*direct)[len(*direct)-1].Normal = true
		}
	}
	for i, c := range d.Columns {
		column := a
		column.SubID = d.Attributes[i]
		if typedef.UsageDependsOn(c.Usage, target) {
			*direct = append(
				*direct,
				table.DomainDependency{
					Address:  column,
					Target:   target,
					Root:     root,
					OID:      a.ObjectID,
					Ordinal:  column.SubID,
					Label:    "column " + catalog.DependencyIdentifier(c.Name) + " of " + catalog.RelationDiagnosticKind(d) + " " + name,
					Relation: d,
					Column:   c.Name,
				},
			)
			(*direct)[len(*direct)-1].Normal = true
		}
		if definition, ok := d.ColumnMeta.Defaults[column.SubID]; ok {
			for _, ref := range definition.Dependencies {
				if ref.Address == target {
					dc.markNormal(ids.ObjectAddress{ClassID: 2604, ObjectID: definition.OID})
					if dc.droppedColumns[column] {
						break
					}
					*direct = append(
						*direct,
						table.DomainDependency{
							Address:   ids.ObjectAddress{ClassID: 2604, ObjectID: definition.OID},
							Target:    target,
							Root:      root,
							OID:       definition.OID,
							Label:     "default value for column " + catalog.DependencyIdentifier(c.Name) + " of table " + name,
							Relation:  d,
							Automatic: target == column || dc.seen[column] || dc.seen[a],
						},
					)
					(*direct)[len(*direct)-1].Normal = true
					break
				}
			}
		}
		if definition, generated := d.ColumnMeta.Generations[column.SubID]; generated &&
			target != (ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(c.Usage.Type.ID())}) {
			for _, ref := range definition.Dependencies {
				if ref.Address == target {
					// The recorded edge belongs to the attrdef;
					// INTERNAL ownership reverses to its column.
					dc.markNormal(ids.ObjectAddress{ClassID: 2604, ObjectID: definition.OID})
					dc.markNormal(column)
					if dc.droppedColumns[column] {
						break
					}
					*direct = append(
						*direct,
						table.DomainDependency{
							Address:  column,
							Target:   target,
							Root:     root,
							OID:      a.ObjectID,
							Ordinal:  column.SubID,
							Label:    "column " + catalog.DependencyIdentifier(c.Name) + " of table " + name,
							Relation: d,
							Column:   c.Name,
						},
					)
					(*direct)[len(*direct)-1].Normal = true
					break
				}
			}
		}
	}
	for _, check := range d.Constraints.Check {
		automatic := false
		depends := false
		for _, dep := range check.Dependencies {
			automatic = automatic || dc.droppedColumns[dep.Ref.Address]
			depends = depends || dep.Ref.Address == target
		}
		if depends {
			localColumn := target.ClassID == a.ClassID && target.ObjectID == a.ObjectID && target.SubID != 0
			address := ids.ObjectAddress{ClassID: 2606, ObjectID: check.OID}
			dc.markNormal(address)
			if automatic {
				continue
			}
			*direct = append(
				*direct,
				table.DomainDependency{
					Address:   ids.ObjectAddress{ClassID: 2606, ObjectID: check.OID},
					Target:    target,
					Root:      root,
					OID:       check.OID,
					Ordinal:   int32(check.Ordinal),
					Label:     "constraint " + catalog.DependencyIdentifier(check.Name) + " on table " + name,
					Relation:  d,
					Automatic: localColumn,
				},
			)
			(*direct)[len(*direct)-1].Normal = true
		}
	}
	for _, f := range d.Constraints.ForeignKeys {
		depends := target == f.Index || target == f.Target
		if target.ClassID == f.Target.ClassID && target.ObjectID == f.Target.ObjectID && target.SubID != 0 {
			depends = slices.Contains(f.Referenced, target.SubID)
		}
		automatic := target.ClassID == d.Address().ClassID &&
			target.ObjectID == d.Address().ObjectID &&
			(target.SubID == 0 || slices.Contains(f.Attributes, target.SubID))
		if f.ParentOID != 0 {
			automatic = automatic || target == (ids.ObjectAddress{ClassID: 2606, ObjectID: f.ParentOID})
			if f.TriggerOIDs[0] == 0 {
				// Check-side dependency on the target belongs to the logical FK.
				depends = false
			} else if depends {
				// A referenced-side clone is internal to the logical FK. A
				// drop reaching it through the referenced leaf reaches its owner.
				if parent, ok := f.PartitionParent(dc.base, d); ok {
					f = parent
				}
			}
		}
		if depends || automatic {
			*direct = append(
				*direct,
				table.DomainDependency{
					Address:   ids.ObjectAddress{ClassID: 2606, ObjectID: f.OID},
					Target:    target,
					Root:      root,
					OID:       f.OID,
					Label:     "constraint " + catalog.DependencyIdentifier(f.Name) + " on table " + name,
					Relation:  d,
					Automatic: automatic,
				},
			)
			(*direct)[len(*direct)-1].Normal = depends
		}
	}
	return nil, false
}
