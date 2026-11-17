package view

import (
	"slices"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/table"
)

func (dc *dropClosure) visitDescriptors(target, root ids.ObjectAddress, direct *[]table.DomainDependency, columnTraversal bool) error {
	// Every edge below needs a stored reference to target (or target is the
	// descriptor itself), which no seeded descriptor holds for a newer one.
	dependents := dc.r.Descriptors()
	if !dc.r.SeedMayReference(target) {
		dependents = dc.r.UnseededDescriptors()
	}
	for a, descriptor := range dependents {
		if dc.mergedDescriptors {
			if replacement := dc.r.Replacement(a); replacement != nil {
				descriptor = replacement
			}
		}
		// Owned indexes are AUTO dependents of the table and every referenced
		// stable attribute. Retire them in this closure, before their column
		// types disappear and before generation reownership sees live indexes.
		// Already removed indexes still expose their external consumers.
		if idx, ok := descriptor.(*catalog.Relation); ok &&
			idx.SQLIndex != nil &&
			idx.SQLIndex.Parent.ClassID == target.ClassID &&
			idx.SQLIndex.Parent.ObjectID == target.ObjectID &&
			(target.SubID == 0 || index.UniqueIndexTypeAffected(idx.SQLIndex, []index.ColumnTransformation{{Attribute: target.SubID}})) {
			*direct = append(*direct, table.DomainDependency{Address: a, Target: target, Root: root, OID: a.ObjectID, Automatic: true, Relation: idx})
			continue
		}
		if sequence, ok := descriptor.(*catalog.Relation); ok && columnTraversal && table.SequenceOwnedBy(sequence, target) {
			*direct = append(*direct, table.DomainDependency{Address: a, Target: target, Root: root, OID: a.ObjectID, Automatic: true, Relation: sequence})
		}
		if target.ClassID == ids.NamespaceClassID && descriptor.Namespace() == target && access.OwnershipRoot(dc.base, descriptor, routine.OperatorSeeded) {
			edge := table.DomainDependency{Address: a, Target: target, Root: root, OID: a.ObjectID, Label: stored.DependencyObject(dc.base, a, dc.path)}
			edge.Normal = true
			edge.Relation, _ = descriptor.(*catalog.Relation)
			*direct = append(*direct, edge)
			continue
		}
		if membership := catalog.ExtensionMembership(descriptor); membership != (ids.ObjectAddress{}) && membership == target {
			*direct = append(*direct, table.DomainDependency{Address: a, Target: target, Root: root, OID: a.ObjectID, Automatic: true})
			continue
		}
		switch d := descriptor.(type) {
		case *catalog.Transform:
			d.Dependencies(func(address ids.ObjectAddress) bool {
				if address == target {
					*direct = append(
						*direct,
						table.DomainDependency{Address: a, Target: target, Root: root, OID: a.ObjectID, Normal: true, Label: stored.DependencyObject(dc.base, a, dc.path)},
					)
				}
				return true
			})
		case interface {
			VisitDependencies(func(ids.ObjectAddress, byte))
		}:
			d.VisitDependencies(func(dependency ids.ObjectAddress, kind byte) {
				matches := dependency == target || target.SubID == 0 && dependency.ClassID == target.ClassID && dependency.ObjectID == target.ObjectID
				if matches {
					*direct = append(
						*direct,
						table.DomainDependency{
							Address:   a,
							Target:    target,
							Root:      root,
							OID:       a.ObjectID,
							Automatic: kind == 'a',
							Normal:    kind == 'n',
							Label:     stored.DependencyObject(dc.base, a, dc.path),
						},
					)
				}
			})
		case *catalog.Language:
			if d.Procedural && (d.Call == target || d.Inline == target || d.Validator == target) {
				*direct = append(
					*direct,
					table.DomainDependency{Address: a, Target: target, Root: root, OID: a.ObjectID, Normal: true, Label: stored.DependencyObject(dc.base, a, dc.path)},
				)
			}
		case *catalog.EventTrigger:
			if d.Function.Address == target {
				*direct = append(
					*direct,
					table.DomainDependency{Address: a, Target: target, Root: root, OID: a.ObjectID, Label: stored.DependencyObject(dc.base, a, dc.path)},
				)
				(*direct)[len(*direct)-1].Normal = true
			}
		case *catalog.AccessMethod:
			for _, dependency := range catalog.AccessMethodDependencies(d) {
				if dependency.Address == target {
					*direct = append(
						*direct,
						table.DomainDependency{Address: a, Target: target, Root: root, OID: a.ObjectID, Label: stored.DependencyObject(dc.base, a, dc.path)},
					)
					(*direct)[len(*direct)-1].Normal = true
					break
				}
			}
		case *catalog.Cast:
			for _, dependency := range catalog.CastDependencies(d) {
				if dependency == target {
					*direct = append(
						*direct,
						table.DomainDependency{
							Address:   a,
							Target:    target,
							Root:      root,
							OID:       a.ObjectID,
							Automatic: catalog.CastDependencyKind(d) == 'i',
							Label:     stored.DependencyObject(dc.base, a, dc.path),
						},
					)
					(*direct)[len(*direct)-1].Normal = catalog.CastDependencyKind(d) == 'n'
					break
				}
			}
		case *catalog.OperatorClass, *catalog.OperatorFamily, *catalog.OperatorFamilyOperator, *catalog.OperatorFamilySupport:
			if err, done := dc.visitOperatorFamily(a, target, root, d, direct); done {
				return err
			}
		case *catalog.Operator:
			if routine.OperatorDependsOn(dc.base, d, target) {
				*direct = append(
					*direct,
					table.DomainDependency{Address: a, Target: target, Root: root, OID: a.ObjectID, Label: stored.DependencyObject(dc.base, a, dc.path)},
				)
				(*direct)[len(*direct)-1].Normal = true
			}
		case *catalog.ForeignObject:
			for _, dependency := range pgcatalog.ForeignDependencies(d) {
				if dependency == (ids.ObjectAddress{}) {
					continue
				}
				if dependency == target {
					*direct = append(
						*direct,
						table.DomainDependency{Address: a, Target: target, Root: root, OID: a.ObjectID, Label: stored.DependencyObject(dc.base, a, dc.path)},
					)
					(*direct)[len(*direct)-1].Normal = true
					break
				}
			}
		case *catalog.Extension:
			if err, done := dc.visitExtension(a, target, root, d, direct); done {
				return err
			}
		case *catalog.Procedure:
			if err, done := dc.visitProcedure(a, target, root, d, direct); done {
				return err
			}
		case *catalog.TSParser:
			if slices.Contains(d.Dependencies(), target) {
				*direct = append(
					*direct,
					table.DomainDependency{Address: a, Target: target, Root: root, OID: a.ObjectID, Label: stored.DependencyObject(dc.base, a, dc.path)},
				)
				(*direct)[len(*direct)-1].Normal = true
			}
		case *catalog.TSConfiguration:
			if slices.Contains(d.Dependencies(), target) {
				*direct = append(
					*direct,
					table.DomainDependency{Address: a, Target: target, Root: root, OID: a.ObjectID, Label: stored.DependencyObject(dc.base, a, dc.path)},
				)
				(*direct)[len(*direct)-1].Normal = true
			}
		case *catalog.TSDictionary:
			if d.Template == target || d.Namespace() == target {
				*direct = append(
					*direct,
					table.DomainDependency{Address: a, Target: target, Root: root, OID: a.ObjectID, Label: stored.DependencyObject(dc.base, a, dc.path)},
				)
				(*direct)[len(*direct)-1].Normal = true
			}
			if d.Extension == target {
				*direct = append(*direct, table.DomainDependency{Address: a, Target: target, Root: root, OID: a.ObjectID, Automatic: true})
			}
		case *catalog.TSTemplate:
			if replacement, ok := dc.r.Replacement(a).(*catalog.TSTemplate); ok {
				d = replacement
			}
			if d.Namespace() == target || d.Init == target || d.Lexize == target {
				*direct = append(
					*direct,
					table.DomainDependency{Address: a, Target: target, Root: root, OID: a.ObjectID, Label: stored.DependencyObject(dc.base, a, dc.path)},
				)
				(*direct)[len(*direct)-1].Normal = true
			}
			if d.Extension == target {
				*direct = append(*direct, table.DomainDependency{Address: a, Target: target, Root: root, OID: a.ObjectID, Automatic: true})
			}
		case *catalog.Type:
			if err, done := dc.visitType(a, target, root, d, direct); done {
				return err
			}
		case *catalog.Relation:
			if err, done := dc.visitRelation(a, target, root, d, direct); done {
				return err
			}
		}
	}
	return nil
}

func (dc *dropClosure) visitOperatorFamily(a, target, root ids.ObjectAddress, d catalog.Descriptor, direct *[]table.DomainDependency) (error, bool) {
	for _, dependency := range catalog.OperatorFamilyDependencies(dc.base, d) {
		if dependency.Address == target {
			address := a
			automatic := dependency.Kind == 'a' || dependency.Kind == 'i'
			// Reaching a hard member through its implementation/type
			// means deleting its owning class, not detaching the member.
			// Traversing that class then discovers all INTERNAL members
			// and its external consumers through the ordinary closure.
			if owner := catalog.OperatorFamilyMemberOwner(d); owner != (ids.ObjectAddress{}) && dependency.Kind == 'n' {
				address = owner
			}
			*direct = append(
				*direct,
				table.DomainDependency{
					Address:   address,
					Target:    target,
					Root:      root,
					OID:       address.ObjectID,
					Automatic: automatic,
					Label:     stored.DependencyObject(dc.base, address, dc.path),
				},
			)
			(*direct)[len(*direct)-1].Normal = dependency.Kind == 'n'
			break
		}
	}
	return nil, false
}

func (dc *dropClosure) visitExtension(a, target, root ids.ObjectAddress, d *catalog.Extension, direct *[]table.DomainDependency) (error, bool) {
	if d.TargetNamespace == target {
		*direct = append(
			*direct,
			table.DomainDependency{Address: a, Target: target, Root: root, OID: a.ObjectID, Label: stored.DependencyObject(dc.base, a, dc.path)},
		)
		(*direct)[len(*direct)-1].Normal = true
	}
	required, err := catalog.ExtensionPrerequisites(dc.base, d)
	if err != nil {
		return err, true
	}
	for _, prerequisite := range required {
		if prerequisite == target {
			*direct = append(
				*direct,
				table.DomainDependency{Address: a, Target: target, Root: root, OID: a.ObjectID, Label: stored.DependencyObject(dc.base, a, dc.path)},
			)
			(*direct)[len(*direct)-1].Normal = true
		}
	}
	return nil, false
}

func (dc *dropClosure) visitProcedure(a, target, root ids.ObjectAddress, d *catalog.Procedure, direct *[]table.DomainDependency) (error, bool) {
	if owner := catalog.RangeConstructorOwner(d); owner == target {
		*direct = append(*direct, table.DomainDependency{Address: a, Target: target, Root: root, OID: a.ObjectID, Automatic: true})
	}
	depends := false
	complete := catalog.VisitProcedureDefinitionDependencies(dc.base, dc.base, d, func(address ids.ObjectAddress) bool {
		if address == target || target.SubID == 0 && address.ClassID == target.ClassID && address.ObjectID == target.ObjectID {
			*direct = append(
				*direct,
				table.DomainDependency{Address: a, Target: target, Root: root, OID: a.ObjectID, Label: stored.DependencyObject(dc.base, a, dc.path)},
			)
			(*direct)[len(*direct)-1].Normal = true
			depends = true
			return false
		}
		return true
	})
	if !complete && !depends {
		return ids.ErrCatalogReplaced, true
	}
	// pg_depend also records an installed routine's signature types;
	// an extension-order walk reaches member routines through them.
	if dc.extensionOrder && !depends && d.Implementation != nil && target.ClassID == ids.TypeClassID {
		if err := catalog.VisitInstalledProcedureTypes(d, func(address ids.ObjectAddress) bool {
			depends = address == target
			return !depends
		}); err != nil {
			return err, true
		}
		if depends {
			*direct = append(
				*direct,
				table.DomainDependency{Address: a, Target: target, Root: root, OID: a.ObjectID, Label: stored.DependencyObject(dc.base, a, dc.path), Normal: true},
			)
		}
	}
	if d.Extension == target {
		*direct = append(*direct, table.DomainDependency{Address: a, Target: target, Root: root, OID: a.ObjectID, Automatic: true})
	}
	return nil, false
}
