package view

import (
	"slices"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/typedef"
)

func appendNormalDep(direct *[]table.DomainDependency, dep table.DomainDependency) {
	dep.Normal = true
	*direct = append(*direct, dep)
}

func (dc *dropClosure) visitRelation(a, target, root ids.ObjectAddress, d *catalog.Relation, direct *[]table.DomainDependency) (error, bool) {
	if replacement, ok := dc.r.Replacement(a).(*catalog.Relation); ok {
		d = replacement
	}
	if d.Foreign != nil && d.Foreign.Server == target {
		appendNormalDep(direct, table.DomainDependency{
			Address:  a,
			Target:   target,
			Root:     root,
			OID:      a.ObjectID,
			Label:    stored.DependencyObject(dc.base, a, dc.path),
			Relation: d,
		})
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
		appendNormalDep(direct, table.DomainDependency{
			Address:  a,
			Target:   target,
			Root:     root,
			OID:      a.ObjectID,
			Relation: d,
			Label:    "table " + stored.DependencyRelationName(dc.base, d, dc.path),
		})
		return nil, false
	}
	if d.SQLIndex != nil {
		dc.visitIndexDependencies(a, target, root, d, direct)
		return nil, false
	}
	var name string
	name = dc.visitRuleAndTriggerDependencies(target, root, d, name, direct)
	if d.View != nil {
		if err := dc.visitViewDependencies(a, target, root, d, name, direct); err != nil {
			return err, true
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
		appendNormalDep(direct, table.DomainDependency{
			Address:  a,
			Target:   target,
			Root:     root,
			OID:      a.ObjectID,
			Label:    "table " + name,
			Relation: d,
		})
		return nil, false
	}
	if d.Inheritance != nil {
		for _, parent := range d.Inheritance.Parents {
			if parent.Relation == target {
				appendNormalDep(direct, table.DomainDependency{
					Address:  a,
					Target:   target,
					Root:     root,
					OID:      a.ObjectID,
					Label:    catalog.RelationDiagnosticKind(d) + " " + name,
					Relation: d,
				})
				break
			}
		}
	}
	for _, policy := range d.Security.Policies {
		if policyDepends(policy, target) {
			appendNormalDep(direct, table.DomainDependency{
				Address:  ids.ObjectAddress{ClassID: ids.PolicyClassID, ObjectID: policy.OID},
				Target:   target,
				Root:     root,
				OID:      policy.OID,
				Label:    "policy " + catalog.DependencyIdentifier(policy.Name) + " on table " + name,
				Relation: d,
			})
		}
	}
	dc.visitColumnAndDefaultDependencies(a, target, root, d, name, direct)
	dc.visitConstraintDependencies(a, target, root, d, name, direct)
	return nil, false
}

func (dc *dropClosure) visitIndexDependencies(a, target, root ids.ObjectAddress, d *catalog.Relation, direct *[]table.DomainDependency) {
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
}

func (dc *dropClosure) visitRuleAndTriggerDependencies(target, root ids.ObjectAddress, d *catalog.Relation, name string, direct *[]table.DomainDependency) string {
	for _, rule := range stored.RulesOf(d) {
		if RuleDepends(dc.base, rule, target) {
			if name == "" {
				name = stored.DependencyRelationName(dc.base, d, dc.path)
			}
			appendNormalDep(direct, table.DomainDependency{
				Address:  ids.ObjectAddress{ClassID: ids.RuleClassID, ObjectID: rule.OID},
				Target:   target,
				Root:     root,
				OID:      rule.OID,
				Label:    "rule " + catalog.DependencyIdentifier(rule.Name) + " on " + catalog.RelationDiagnosticKind(d) + " " + name,
				Relation: d,
			})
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
					Address:   ids.ObjectAddress{ClassID: ids.TriggerClassID, ObjectID: trigger.OID()},
					Target:    target,
					Root:      root,
					OID:       trigger.OID(),
					Automatic: automatic,
					Normal:    stored.TriggerDepends(trigger, target) && p.Relation.Address != target && p.Parent != target,
					Label:     "trigger " + catalog.DependencyIdentifier(trigger.Name()) + " on table " + name,
					Relation:  d,
				},
			)
		}
	}
	return name
}

func (dc *dropClosure) visitViewDependencies(a, target, root ids.ObjectAddress, d *catalog.Relation, name string, direct *[]table.DomainDependency) error {
	if ViewDepends(d, target) {
		passive := false
		if dc.policy.compositeDefaultOrder || dc.policy.domainRootOrder() || dc.policy.extensionOrder() {
			var err error
			passive, err = PassiveTypeDependency(dc.r, d, target, dc.policy.extensionOrder())
			if err != nil {
				return err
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
			rule := ids.ObjectAddress{ClassID: ids.RuleClassID, ObjectID: d.View.RuleOID()}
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
	if dc.policy.domainRootOrder() || dc.policy.extensionOrder() {
		for i, c := range d.Columns {
			if typedef.UsageDependsOn(c.Usage, target) {
				column := a
				column.SubID = d.Attributes[i]
				appendNormalDep(direct, table.DomainDependency{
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
				})
			}
		}
	}
	return nil
}

func (dc *dropClosure) visitColumnAndDefaultDependencies(a, target, root ids.ObjectAddress, d *catalog.Relation, name string, direct *[]table.DomainDependency) {
	for i, c := range d.Columns {
		column := a
		column.SubID = d.Attributes[i]
		if typedef.UsageDependsOn(c.Usage, target) {
			appendNormalDep(direct, table.DomainDependency{
				Address:  column,
				Target:   target,
				Root:     root,
				OID:      a.ObjectID,
				Ordinal:  column.SubID,
				Label:    "column " + catalog.DependencyIdentifier(c.Name) + " of " + catalog.RelationDiagnosticKind(d) + " " + name,
				Relation: d,
				Column:   c.Name,
			})
		}
		if definition, ok := d.ColumnMeta.Defaults[column.SubID]; ok {
			for _, ref := range definition.Dependencies {
				if ref.Address == target {
					dc.markNormal(ids.ObjectAddress{ClassID: ids.AttrDefClassID, ObjectID: definition.OID})
					if dc.droppedColumns[column] {
						break
					}
					appendNormalDep(direct, table.DomainDependency{
						Address:   ids.ObjectAddress{ClassID: ids.AttrDefClassID, ObjectID: definition.OID},
						Target:    target,
						Root:      root,
						OID:       definition.OID,
						Label:     "default value for column " + catalog.DependencyIdentifier(c.Name) + " of table " + name,
						Relation:  d,
						Automatic: target == column || dc.seen[column] || dc.seen[a],
					})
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
					dc.markNormal(ids.ObjectAddress{ClassID: ids.AttrDefClassID, ObjectID: definition.OID})
					dc.markNormal(column)
					if dc.droppedColumns[column] {
						break
					}
					appendNormalDep(direct, table.DomainDependency{
						Address:  column,
						Target:   target,
						Root:     root,
						OID:      a.ObjectID,
						Ordinal:  column.SubID,
						Label:    "column " + catalog.DependencyIdentifier(c.Name) + " of table " + name,
						Relation: d,
						Column:   c.Name,
					})
					break
				}
			}
		}
	}
}

func (dc *dropClosure) visitConstraintDependencies(a, target, root ids.ObjectAddress, d *catalog.Relation, name string, direct *[]table.DomainDependency) {
	for _, check := range d.Constraints.Check {
		automatic := false
		depends := false
		for _, dep := range check.Dependencies {
			automatic = automatic || dc.droppedColumns[dep.Ref.Address]
			depends = depends || dep.Ref.Address == target
		}
		if depends {
			localColumn := target.ClassID == a.ClassID && target.ObjectID == a.ObjectID && target.SubID != 0
			address := ids.ObjectAddress{ClassID: ids.ConstraintClassID, ObjectID: check.OID}
			dc.markNormal(address)
			if automatic {
				continue
			}
			appendNormalDep(direct, table.DomainDependency{
				Address:   address,
				Target:    target,
				Root:      root,
				OID:       check.OID,
				Ordinal:   int32(check.Ordinal),
				Label:     "constraint " + catalog.DependencyIdentifier(check.Name) + " on table " + name,
				Relation:  d,
				Automatic: localColumn,
			})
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
			automatic = automatic || target == (ids.ObjectAddress{ClassID: ids.ConstraintClassID, ObjectID: f.ParentOID})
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
					Address:   ids.ObjectAddress{ClassID: ids.ConstraintClassID, ObjectID: f.OID},
					Target:    target,
					Root:      root,
					OID:       f.OID,
					Label:     "constraint " + catalog.DependencyIdentifier(f.Name) + " on table " + name,
					Relation:  d,
					Automatic: automatic,
					Normal:    depends,
				},
			)
		}
	}
}
