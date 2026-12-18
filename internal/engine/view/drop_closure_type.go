package view

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/typedef"
)

func (dc *dropClosure) visitType(a, target, root ids.ObjectAddress, d *catalog.Type, direct *[]table.DomainDependency) (error, bool) {
	if replacement, ok := dc.r.Replacement(a).(*catalog.Type); ok {
		d = replacement
	}
	if target.ClassID == ids.ProcedureClassID && !stored.DependPinned(dc.typeRead(), nil, a) {
		read := dc.typeRead()
		if err := pgcatalog.VisitTypeProcedureDependencies(dc.ctx, read, read.MustType(a), func(dependency ids.ObjectAddress) bool {
			if dependency == target {
				*direct = append(
					*direct,
					table.DomainDependency{
						Address: a,
						Target:  target,
						Root:    root,
						OID:     a.ObjectID,
						Label:   "type " + catalog.TypeDiagnosticNameAt(dc.base, nil, d, dc.path),
						Normal:  true,
					},
				)
				return false
			}
			return true
		}); err != nil {
			return err, true
		}
	}
	for _, dependency := range catalog.RangeDependencies(d) {
		if dependency == target {
			*direct = append(
				*direct,
				table.DomainDependency{
					Address:   a,
					Target:    target,
					Root:      root,
					OID:       a.ObjectID,
					Automatic: d.SQLType.IsMultirange(),
					Label:     "type " + catalog.TypeDiagnosticNameAt(dc.base, nil, d, dc.path),
				},
			)
			(*direct)[len(*direct)-1].Normal = !d.SQLType.IsMultirange()
		}
	}
	for _, check := range d.DomainChecks {
		for _, dep := range check.Dependencies {
			if dep.Ref.Address == target {
				address := ids.ObjectAddress{ClassID: 2606, ObjectID: check.OID}
				dc.markNormal(address)
				if !dc.domains[a] {
					*direct = append(
						*direct,
						table.DomainDependency{
							Address: address,
							Target:  target,
							Root:    root,
							OID:     check.OID,
							Label:   "constraint " + catalog.DependencyIdentifier(check.Name),
							Domain:  d,
							Normal:  true,
						},
					)
				}
				break
			}
		}
	}
	defaultDependency, defaultRootDependency := false, false
	if d.DomainDefault != nil {
		for _, ref := range d.DomainDefault.Dependencies {
			defaultDependency = defaultDependency || ref.Address == target
			defaultRootDependency = defaultRootDependency || ref.Address == root
			if defaultDependency && defaultRootDependency {
				break
			}
		}
	}
	if dc.policy.compositeAttributeRoot && target == root && defaultDependency {
		dc.policy.compositeDefaultOrder = true
	}
	if d.SQLType.IsDomain() && (typedef.UsageDependsOn(d.SQLType.DomainBase(), target) || defaultDependency) {
		dependencyTarget := target
		// DFS can reach an inherited recipe through its parent before
		// visiting its direct provider edge. Retain that genuine root
		// dependency instead of reporting merely the ancestry path.
		if defaultRootDependency {
			dependencyTarget = root
		}
		*direct = append(
			*direct,
			table.DomainDependency{
				Address: a,
				Target:  dependencyTarget,
				Root:    root,
				OID:     a.ObjectID,
				Label:   "type " + catalog.TypeDiagnosticNameAt(dc.base, nil, d, dc.path),
			},
		)
		(*direct)[len(*direct)-1].Normal = true
	}
	if d.SQLType.IsArray() && target == (ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(d.SQLType.Element().ID())}) {
		*direct = append(*direct, table.DomainDependency{Address: a, Target: target, Root: root, OID: a.ObjectID, Automatic: true})
	}
	return nil, false
}
