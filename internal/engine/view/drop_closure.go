package view

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/sqlstate"
)

type dropRootOrder uint8

const (
	dropOrderAutomatic dropRootOrder = iota // default traversal order
	dropOrderColumn
	dropOrderDomain
	dropOrderProcedure
	dropOrderExtension
)

type dropPolicy struct {
	order                  dropRootOrder
	compositeAttributeRoot bool
	compositeDefaultOrder  bool // late traversal trigger, set by type visit
	mergedDescriptors      bool
}

func (p dropPolicy) extensionOrder() bool     { return p.order == dropOrderExtension }
func (p dropPolicy) columnRootOrder() bool    { return p.order == dropOrderColumn }
func (p dropPolicy) domainRootOrder() bool    { return p.order == dropOrderDomain }
func (p dropPolicy) procedureRootOrder() bool { return p.order == dropOrderProcedure }
func (p dropPolicy) reversesOrder() bool {
	return p.order != dropOrderAutomatic || p.compositeDefaultOrder
}

// dropClosure owns one discovery walk; recursive edge buffers remain local.
type dropClosure struct {
	r              DropReader
	targets        []ids.ObjectAddress
	ctx            context.Context
	base           catalog.Read
	path           []ids.ObjectAddress
	retirementRead catalog.Read
	domains        map[ids.ObjectAddress]bool
	droppedColumns map[ids.ObjectAddress]bool
	seen           map[ids.ObjectAddress]bool
	visits         map[ids.ObjectAddress]dropClosureVisitState
	resultSlots    map[ids.ObjectAddress]int
	result         []table.DomainDependency
	roots          map[ids.ObjectAddress]bool
	postorder      []int
	newer          bool
	policy         dropPolicy
	unseeded       []dropClosureEntry
	unseededReady  bool
}

type dropClosureEntry struct {
	address    ids.ObjectAddress
	descriptor catalog.Descriptor
}

func (dc *dropClosure) unseededEntries() []dropClosureEntry {
	if !dc.unseededReady {
		for a, descriptor := range dc.r.UnseededDescriptors() {
			if dc.policy.mergedDescriptors {
				if replacement := dc.r.Replacement(a); replacement != nil {
					descriptor = replacement
				}
			}
			dc.unseeded = append(dc.unseeded, dropClosureEntry{address: a, descriptor: descriptor})
		}
		dc.unseededReady = true
	}
	return dc.unseeded
}

func (dc *dropClosure) edgeLabel(a ids.ObjectAddress) string {
	if dc.seen[a] {
		return ""
	}
	return stored.DependencyObject(dc.base, a, dc.path)
}

// Each address retains independent expansion and NORMAL provenance.
type dropClosureVisitState struct {
	expanded bool
	normal   bool
}

// DropClosure returns each dependent once, retaining its actual reached target,
// root and diagnostic label. Attribute, procedure-only and domain root sets use
// descending discovery and reverse postorder.
func DropClosure(r DropReader, targets []ids.ObjectAddress) ([]table.DomainDependency, error) {
	dc := dropClosure{r: r, targets: targets}
	dc.ctx, dc.base, dc.path = r.Context(), r.BaseRead(), r.Path()
	if err := dc.ctx.Err(); err != nil {
		return nil, err
	}
	if err := dc.setup(); err != nil {
		return nil, err
	}
	dc.seen = make(map[ids.ObjectAddress]bool)
	for _, a := range dc.targets {
		dc.seen[a] = true
	}
	// Roots stay distinct from seen, which grows with the walk.
	extensionOrder := extensionRootOrder(dc.r, dc.targets)
	dc.policy = dc.buildPolicy(extensionOrder)
	if dc.policy.extensionOrder() {
		dc.roots = make(map[ids.ObjectAddress]bool, len(dc.targets))
		for _, a := range dc.targets {
			dc.roots[a] = true
		}
	}
	dc.resultSlots = make(map[ids.ObjectAddress]int)
	dc.visits = make(map[ids.ObjectAddress]dropClosureVisitState)
	for _, root := range dc.targets {
		if err := dc.visit(root, root); err != nil {
			return nil, err
		}
	}
	// Automatic extension retirement does not waive a clone's partition
	// dependency. A parent trigger or the clone's owning table must retire too.
	// No seeded relation has a partition trigger clone.
	relations := dc.r.Descriptors()
	if dc.newer {
		relations = dc.r.UnseededDescriptors()
	}
	for address, descriptor := range relations {
		relation, ok := descriptor.(*catalog.Relation)
		if !ok || dc.r.Removed(address) || dc.seen[address] {
			continue
		}
		if replacement, ok := dc.r.Replacement(address).(*catalog.Relation); ok {
			relation = replacement
		}
		for _, trigger := range stored.TriggersOf(relation) {
			parent := trigger.Parts().Parent
			if parent.ObjectID != 0 && dc.seen[ids.ObjectAddress{ClassID: 2620, ObjectID: trigger.OID()}] && !dc.seen[parent] {
				return nil, triggerPartitionDropError(dc.base, relation, trigger, dc.path)
			}
		}
	}
	if dc.policy.reversesOrder() {
		// Keep original slots throughout DFS so repeated/automatic edges use
		// the same authority. Then apply reverse postorder in place, without
		// a second dependency graph or duplicate descriptor/edge buffers.
		for position, slot := range dc.postorder {
			dc.resultSlots[dc.result[slot].Address] = len(dc.result) - 1 - position
		}
		for i := range dc.result {
			for destination := dc.resultSlots[dc.result[i].Address]; destination != i; destination = dc.resultSlots[dc.result[i].Address] {
				dc.result[i], dc.result[destination] = dc.result[destination], dc.result[i]
			}
		}
	}
	// A retired whole view subsumes its output columns. Keep their traversal
	// authority, but do not report or mutate them as independently surviving
	// columns. This is the same subobject rule as the catalog dependency walk.
	for i := range dc.result {
		edge := &dc.result[i]
		if edge.Relation != nil && edge.Relation.View != nil && edge.Address.SubID != 0 {
			if _, retired := dc.resultSlots[edge.Relation.Address()]; retired || dc.r.Removed(edge.Relation.Address()) {
				edge.Automatic = true
			}
		}
	}
	return dc.result, nil
}

// buildPolicy chooses the walk's ordering precedence once from the targets and
// extension-root result. Attribute roots, domain roots and procedure-only root
// sets use descending visitation/reverse postorder: besides ordering the
// output, this chooses the actual direct parent when a shared descendant is
// reachable by several paths.
func (dc *dropClosure) buildPolicy(extensionOrder bool) dropPolicy {
	policy := dropPolicy{
		order:             dropOrderAutomatic,
		mergedDescriptors: dc.r.DescriptorCount() != dc.base.DescriptorCount(),
	}
	switch {
	case extensionOrder:
		policy.order = dropOrderExtension
	case len(dc.targets) == 1 && dc.targets[0].ClassID == ids.RelationClassID && dc.targets[0].SubID > 0:
		policy.order = dropOrderColumn
		address := dc.targets[0]
		address.SubID = 0
		relation, ok := dc.r.Descriptor(address).(*catalog.Relation)
		policy.compositeAttributeRoot = ok && relation.RelationKind == catalog.CompositeRelation && relation.IndexForAttribute(dc.targets[0].SubID) >= 0
	default:
		for _, target := range dc.targets {
			if typ, ok := dc.r.RetirementDescriptor(target).(*catalog.Type); ok && typ.SQLType.IsDomain() {
				policy.order = dropOrderDomain
				break
			}
		}
		// A containing owner's mixed retirement roots retain that provider's
		// traversal; member procedures do not turn it into a procedure DROP.
		if policy.order == dropOrderAutomatic && len(dc.targets) != 0 {
			policy.order = dropOrderProcedure
			for _, target := range dc.targets {
				if target.ClassID != ids.ProcedureClassID {
					policy.order = dropOrderAutomatic
					break
				}
			}
		}
	}
	return policy
}

func columnCheckEdge(edge table.DomainDependency) bool {
	if edge.Address.ClassID != 2606 || edge.Relation == nil {
		return false
	}
	return slices.ContainsFunc(edge.Relation.Constraints.Check, func(check catalog.CheckConstraint) bool {
		return check.OID == edge.Address.ObjectID
	})
}

// RestrictError is the RESTRICT error for a DROP of targets with the
// dependency edges of DropClosure. A nonzero subject names the dropped
// object; otherwise a single primary target, if any, is named.
func RestrictError(r DropReader, targets []ids.ObjectAddress, edges []table.DomainDependency, originalRootCount int, subject ids.ObjectAddress) error {
	base, path := r.BaseRead(), r.Path()
	message := "cannot drop desired object(s) because other objects depend on them"
	primary := subject
	if primary == (ids.ObjectAddress{}) {
		for i, target := range targets {
			var owner ids.ObjectAddress
			switch descriptor := r.RetirementDescriptor(target).(type) {
			case *catalog.Type:
				owner = descriptor.OwningRelation
			case *catalog.Relation:
				if descriptor.Sequence != nil {
					owner = descriptor.Sequence.Owned
					owner.SubID = 0
				}
			}
			if owner != (ids.ObjectAddress{}) && (r.Removed(owner) || slices.Contains(targets, owner)) {
				target = owner
			}
			// Explicit roots remain distinct; only automatically retired members
			// share the subject of their selected or removed partition ancestry.
			if i >= originalRootCount {
				for {
					relation, ok := r.RetirementDescriptor(target).(*catalog.Relation)
					if !ok || relation.Membership == nil {
						break
					}
					parent := relation.Membership.Parent
					if !r.Removed(parent) && !slices.Contains(targets, parent) {
						break
					}
					target = parent
				}
			}
			if primary == (ids.ObjectAddress{}) {
				primary = target
			} else if primary != target {
				primary = ids.ObjectAddress{}
				break
			}
		}
	}
	if primary != (ids.ObjectAddress{}) {
		message = "cannot drop " + stored.DependencyObject(base, primary, path) + " because other objects depend on it"
	}
	// An extension reported as a dependent subsumes its owned implementation
	// members in DETAIL. Keep all closure edges for enforcement and retirement;
	// this changes presentation only, not which objects block or follow DROP.
	var reportedExtensions map[ids.ObjectAddress]bool
	for _, edge := range edges {
		if !edge.Automatic && edge.Address.ClassID == ids.ExtensionClassID {
			if reportedExtensions == nil {
				reportedExtensions = make(map[ids.ObjectAddress]bool)
			}
			reportedExtensions[edge.Address] = true
		}
	}
	details := make([]string, 0, len(edges))
	for _, edge := range edges {
		if !edge.Automatic {
			if len(reportedExtensions) != 0 && reportedExtensions[catalog.ExtensionMembership(r.RetirementDescriptor(edge.Address))] {
				continue
			}
			target := edge.Target
			// A rowtype field default carries both the named type and its
			// backing attribute. Preserve the SQL DROP subject even when
			// discovery reaches that attribute before its whole relation.
			if routine, ok := r.RetirementDescriptor(edge.Address).(*catalog.Procedure); ok && routine.SQLDefaults != nil {
				whole := target
				whole.SubID = 0
				if owner, ok := r.RetirementDescriptor(whole).(*catalog.Relation); ok && owner.RelationKind == catalog.CompositeRelation {
					named := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(owner.RowType)}
					if primary == owner.Address() || primary == named {
						target = named
					}
				}
				if typ, ok := r.RetirementDescriptor(target).(*catalog.Type); ok &&
					typ.OwningRelation == primary &&
					(r.Removed(primary) || slices.Contains(targets, primary)) {
					// A named composite's backing relation is not its SQL DROP
					// subject. Ordinary table rowtypes do report the table.
					if owner, ok := r.RetirementDescriptor(primary).(*catalog.Relation); ok && owner.RelationKind != catalog.CompositeRelation {
						for _, dependency := range routine.SQLDefaults.Dependencies() {
							address := dependency.Ref.Address
							if address.ClassID == primary.ClassID && address.ObjectID == primary.ObjectID && address.SubID != 0 {
								target = primary
								break
							}
						}
					}
				}
			}
			if edge.Address.ClassID == 2606 && edge.Relation != nil {
				for _, f := range edge.Relation.Constraints.ForeignKeys {
					if f.OID == edge.Address.ObjectID && edge.Root.ClassID == f.Target.ClassID && edge.Root.ObjectID == f.Target.ObjectID {
						target = edge.Root
						break
					}
				}
			}
			object := stored.DependencyObject(base, target, path)
			if index, ok := r.RetirementDescriptor(target).(*catalog.Relation); ok && index.SQLIndex != nil {
				object = "index " + stored.DependencyRelationName(base, index, path)
			}
			details = append(details, edge.Label+" depends on "+object)
		}
	}
	return &sqlstate.Error{
		Severity:            "ERROR",
		SeverityUnlocalized: "ERROR",
		Code:                "2BP01",
		Message:             message,
		Detail:              strings.Join(details, "\n"),
		Hint:                "Use DROP ... CASCADE to drop the dependent objects too.",
	}
}

// PassiveTypeDependency reports whether relation, a view, depends on the
// domain target only through a passive capture. Lifetime captures include a
// selected column's datatype. SQL dependency recording does not turn that
// passive capture into a direct type-to-view edge. Domain-root and
// composite-default walks instead reach such a view through its genuine
// retiring columns; explicit SQL datatype references remain direct.
// anyType extends this from domains to every type, for extension-order walks,
// and classifies every view by its SQL-recorded references: a type reached only
// through a function or operator result is passive too. It also classifies a
// function target: an operator's implementing function is a lifetime capture,
// while pg_depend records only the operator.
func PassiveTypeDependency(r DropReader, relation *catalog.Relation, target ids.ObjectAddress, anyType bool) (bool, error) {
	base := r.BaseRead()
	routine := anyType && target.ClassID == ids.ProcedureClassID
	if target.ClassID != ids.TypeClassID && !routine {
		return false, nil
	}
	if !routine {
		domain, ok := r.RetirementDescriptor(target).(*catalog.Type)
		if !ok || !anyType && !domain.SQLType.IsDomain() {
			return false, nil
		}
	}
	storedView := stored.ViewOf(relation)
	if storedView == nil || storedView.Query() == nil {
		return false, nil
	}
	column := false
	for _, dependency := range storedView.Dependencies() {
		ref := dependency.Ref
		if ref.Address.ClassID != ids.RelationClassID || ref.Address.SubID <= 0 || ref.Domain() != base.CatalogOwner().Domain || ref.Epoch != base.Epoch() {
			continue
		}
		address := ref.Address
		address.SubID = 0
		source, ok := r.RetirementDescriptor(address).(*catalog.Relation)
		if !ok {
			continue
		}
		slot := source.IndexForAttribute(ref.Address.SubID)
		if slot >= 0 && typedef.UsageDependsOn(source.Columns[slot].Usage, target) {
			column = true
			break
		}
	}
	if !column && !anyType {
		return false, nil
	}
	reader := r.DefinitionInput()
	if reader == nil {
		return false, fmt.Errorf("stuntgres: missing view dependency projection")
	}
	refs, err := stored.QueryDependRefs(r.Context(), base, retirementDefinitions{DefinitionReader: reader, drop: r}, storedView.Query())
	if err != nil {
		return false, err
	}
	if slices.Contains(refs, target) {
		return false, nil
	}
	if !routine {
		return true, nil
	}
	return slices.ContainsFunc(refs, func(ref ids.ObjectAddress) bool {
		operator, ok := r.RetirementDescriptor(ref).(*catalog.Operator)
		return ok && ref.ClassID == ids.OperatorClassID && operator.Function == target.ObjectID
	}), nil
}

// Retained query recipes are validated against their entering definitions, not
// the live effect projection that has already consumed their providers/columns.
// This borrowed read exists only for dependency classification.
type retirementDefinitions struct {
	catalog.DefinitionReader
	drop DropReader
}

func (r retirementDefinitions) Descriptor(address ids.ObjectAddress) (catalog.Descriptor, bool) {
	descriptor := r.drop.RetirementDescriptor(address)
	return descriptor, descriptor != nil
}
