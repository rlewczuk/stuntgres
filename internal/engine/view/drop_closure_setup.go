package view

import (
	"iter"
	"slices"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/sqlstate"
)

func (dc *dropClosure) setup() error {
	// An explicit extension or hard-member deletion cannot bypass its owner,
	// even under CASCADE. A containing owner already retiring consumes it.
	for _, target := range dc.targets {
		// A pinned target is rejected before inspecting extension ownership,
		// including a seeded parser with a lawful mutable e-link.
		if stored.DependPinned(dc.base, dc.r.DefinitionInput(), target) {
			return sqlstate.New("2BP01", "cannot drop "+stored.DependencyObject(dc.base, target, dc.path)+" because it is required by the database system")
		}
		descriptor := dc.r.RetirementDescriptor(target)
		var owner ids.ObjectAddress
		if target.SubID == 0 {
			owner = catalog.ExtensionMembership(descriptor)
		}
		if owner == (ids.ObjectAddress{}) {
			owner = catalog.OperatorFamilyMemberOwner(descriptor)
		}
		if owner != (ids.ObjectAddress{}) && !slices.Contains(dc.targets, owner) && !dc.r.Removed(owner) {
			object := stored.DependencyObject(dc.base, target, dc.path)
			owning := stored.DependencyObject(dc.base, owner, dc.path)
			return &sqlstate.Error{
				Severity:            "ERROR",
				SeverityUnlocalized: "ERROR",
				Code:                "2BP01",
				Message:             "cannot drop " + object + " because " + owning + " requires it",
				Hint:                "You can drop " + owning + " instead.",
			}
		}
	}
	// While every domain-set member is newer than the seed, no seeded
	// descriptor can depend on one, so the input walks skip seeded entries.
	dc.domains = make(map[ids.ObjectAddress]bool, len(dc.targets))
	dc.newer = true
	procedureTargets := false
	for _, a := range dc.targets {
		dc.domains[a] = true
		dc.newer = dc.newer && !dc.r.SeedMayReference(a)
		procedureTargets = procedureTargets || a.ClassID == ids.ProcedureClassID
	}
	for changed := true; changed; {
		changed = false
		for a, d := range dc.input() {
			t, ok := d.(*catalog.Type)
			if !ok || dc.domains[a] {
				continue
			}
			depends := t.SQLType.IsDomain() &&
				(dc.domains[ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(t.SQLType.DomainBase().Type.ID())}] ||
					dc.domains[ids.ObjectAddress{ClassID: ids.CollationClassID, ObjectID: ids.OID(t.SQLType.DomainBase().Collation.ID)}]) ||
				t.SQLType.IsArray() && dc.domains[ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(t.SQLType.Element().ID())}]
			for _, dependency := range catalog.RangeDependencies(t) {
				depends = depends || dc.domains[dependency]
			}
			if !depends && procedureTargets && !stored.DependPinned(dc.typeRead(), nil, a) {
				read := dc.typeRead()
				if err := pgcatalog.VisitTypeProcedureDependencies(dc.ctx, read, read.MustType(a), func(dependency ids.ObjectAddress) bool {
					depends = dc.domains[dependency]
					return !depends
				}); err != nil {
					return err
				}
			}
			if depends {
				dc.domains[a] = true
				changed = true
				dc.newer = dc.newer && !dc.r.SeedMayReference(a)
			}
		}
	}
	dc.droppedColumns = make(map[ids.ObjectAddress]bool)
	for a, d := range dc.input() {
		relation, ok := d.(*catalog.Relation)
		if !ok ||
			relation.RelationKind != catalog.TableRelation &&
				relation.RelationKind != catalog.PartitionedRelation &&
				relation.RelationKind != catalog.CompositeRelation &&
				relation.RelationKind != catalog.ForeignRelation {
			continue
		}
		for i, c := range relation.Columns {
			if dc.domains[ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(c.Usage.Type.ID())}] ||
				dc.domains[ids.ObjectAddress{ClassID: ids.CollationClassID, ObjectID: ids.OID(c.Usage.Collation.ID)}] {
				column := a
				column.SubID = relation.Attributes[i]
				dc.droppedColumns[column] = true
			}
		}
	}
	return nil
}

// Codec facts must read one owner-supplied graph, not pair an evolved
// descriptor with its predecessor catalog. Keep original AUTO payload
// discovery below separate from this retained metadata projection.
func (dc *dropClosure) typeRead() catalog.Read {
	if dc.retirementRead.State() == nil {
		dc.retirementRead = dc.r.RetirementRead()
	}
	return dc.retirementRead
}

func (dc *dropClosure) input() iter.Seq2[ids.ObjectAddress, catalog.Descriptor] {
	if dc.newer {
		return dc.r.UnseededInputDescriptors()
	}
	return dc.r.InputDescriptors()
}

// One local address state retains early provenance even if its effect is
// admitted only by a later AUTO reach. It owns no catalog authority.
func (dc *dropClosure) markNormal(address ids.ObjectAddress) {
	state := dc.visits[address]
	state.normal = true
	dc.visits[address] = state
	if slot, exists := dc.resultSlots[address]; exists {
		dc.result[slot].Normal = true
	}
	if recorder, ok := dc.r.(interface {
		MarkDrop(ids.ObjectAddress, catalog.DropProvenance)
	}); ok {
		recorder.MarkDrop(address, catalog.DropProvenance{Normal: true})
	}
}
