package view

import (
	"fmt"
	"slices"
	"sort"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/sqlstate"
)

func (dc *dropClosure) visit(target, root ids.ObjectAddress) error {
	if err := dc.ctx.Err(); err != nil {
		return err
	}
	// Pin admission belongs to discovery, before either RESTRICT reporting
	// or CASCADE effects. Use the current definition input: a bootstrap
	// object can acquire a genuine dependency on a user provider.
	if stored.DependPinned(dc.base, dc.r.DefinitionInput(), target) {
		return sqlstate.New("2BP01", "cannot drop "+stored.DependencyObject(dc.base, target, dc.path)+" because it is required by the database system")
	}
	// Incoming flags are merged by the caller before this expansion guard.
	// Root/effect membership does not imply that outgoing edges were read.
	state := dc.visits[target]
	if state.expanded {
		return nil
	}
	// A generated array is INTERNAL to its element type. Reached before
	// that owner is entered, even while the owner is a pending root, the
	// walk enters the owner instead. Its walk expands a root array in
	// place; any other array expands once the owner returns.
	if dc.extensionOrder {
		if owner, ok := generatedArrayOwner(dc.r, target); ok && !dc.visits[owner].expanded {
			ownerRoot := root
			if dc.roots[owner] {
				ownerRoot = owner
			}
			if err := dc.visit(owner, ownerRoot); err != nil {
				return err
			}
			if state = dc.visits[target]; state.expanded {
				return nil
			}
		}
	}
	state.expanded = true
	dc.visits[target] = state
	if relation, ok := dc.r.RetirementDescriptor(target).(*catalog.Relation); ok && target.SubID == 0 && relation.RowType != 0 {
		if err := dc.visit(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(relation.RowType)}, root); err != nil {
			return err
		}
		row, ok := dc.r.RetirementDescriptor(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(relation.RowType)}).(*catalog.Type)
		if !ok || row.OwningRelation != relation.Address() {
			return fmt.Errorf("stuntgres: missing row type dependency owner")
		}
		// Whole relation retirement owns its row type and array even while
		// preparation keeps their real descriptors and labels live.
		if row.Array != 0 {
			if err := dc.visit(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(row.Array)}, root); err != nil {
				return err
			}
		}
	}
	if relation, ok := dc.r.RetirementDescriptor(target).(*catalog.Relation); ok && relation.Partition != nil {
		for _, child := range relation.Partition.Children {
			if dc.r.Removed(child) {
				if err := dc.visit(child, root); err != nil {
					return err
				}
			}
		}
	}
	var direct []table.DomainDependency
	// Column effects need sequence descendants in this same preflight.
	// Whole-provider/whole-target pairs keep their explicit later owned
	// phase, including whole retirement roots added at the boundary.
	columnTraversal := target.ClassID == ids.RelationClassID && target.SubID > 0 || root.ClassID == ids.RelationClassID && root.SubID > 0
	if t, ok := dc.r.RetirementDescriptor(target).(*catalog.Type); ok && t.SQLType.IsMultirange() && t.SQLType.IsUserDefined() {
		owner := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(t.SQLType.RangeType().ID())}
		// INTERNAL reversal only redirects an independently reached member.
		// Returning from an owner's own member must not grant that owner's
		// incoming NORMAL edge automatic deletion permission.
		if !dc.seen[owner] {
			direct = append(
				direct,
				table.DomainDependency{
					Address:   owner,
					Target:    target,
					Root:      root,
					OID:       owner.ObjectID,
					Automatic: true,
					Label:     stored.DependencyObject(dc.base, owner, dc.path),
				},
			)
		}
	}
	if err := dc.visitDescriptors(target, root, &direct, columnTraversal); err != nil {
		return err
	}
	// An extension member reached through another dependency cannot retire
	// independently of its owning extension. Redirect the incoming edge to
	// that owner; visiting it discovers the complete reciprocal e closure.
	// This is ownership traversal, not diagnostic label substitution.
	for i := range direct {
		edge := &direct[i]
		member := dc.r.RetirementDescriptor(edge.Address)
		owner := catalog.ExtensionMembership(member)
		if owner == (ids.ObjectAddress{}) || dc.seen[owner] || dc.r.Removed(owner) {
			continue
		}
		extension, ok := dc.r.RetirementDescriptor(owner).(*catalog.Extension)
		if !ok || !slices.Contains(extension.Members, edge.Address) {
			return fmt.Errorf("stuntgres: invalid reciprocal extension retirement owner")
		}
		edge.Address, edge.OID = owner, owner.ObjectID
		edge.Relation, edge.Column, edge.Ordinal = nil, "", 0
		edge.Label = stored.DependencyObject(dc.base, owner, dc.path)
	}
	reverse := dc.columnRootOrder || dc.compositeDefaultOrder || dc.domainRootOrder || dc.procedureRootOrder || dc.extensionOrder
	sort.Slice(direct, func(i, j int) bool {
		a, b := direct[i].Address, direct[j].Address
		if via := direct[i].Via; via != (ids.ObjectAddress{}) {
			a = via
		}
		if via := direct[j].Via; via != (ids.ObjectAddress{}) {
			b = via
		}
		if a.ObjectID != b.ObjectID {
			if reverse {
				return a.ObjectID > b.ObjectID
			}
			return a.ObjectID < b.ObjectID
		}
		if a.ClassID != b.ClassID {
			return a.ClassID < b.ClassID
		}
		return a.SubID < b.SubID
	})
	// Enforcement OIDs do not encode CHECK declaration order. Permute
	// only same-owner CHECK slots on this actual immediate target, leaving
	// every mixed dependent identity and reached-parent choice in place.
	for i := range direct {
		if !columnCheckEdge(direct[i]) {
			continue
		}
		first := i
		for j := i + 1; j < len(direct); j++ {
			if !columnCheckEdge(direct[j]) || direct[j].Relation.Address() != direct[i].Relation.Address() || direct[j].Target != direct[i].Target {
				continue
			}
			if !reverse && direct[j].Ordinal < direct[first].Ordinal || reverse && direct[j].Ordinal > direct[first].Ordinal {
				first = j
			}
		}
		direct[i], direct[first] = direct[first], direct[i]
	}
	for _, edge := range direct {
		edge.Normal = edge.Normal || dc.visits[edge.Address].normal
		if edge.Normal {
			dc.markNormal(edge.Address)
		}
		if dc.seen[edge.Address] {
			if slot, exists := dc.resultSlots[edge.Address]; exists {
				dc.result[slot].Normal = dc.result[slot].Normal || edge.Normal
			}
			if slot, exists := dc.resultSlots[edge.Address]; exists && edge.Automatic && !dc.result[slot].Automatic {
				dc.result[slot].Automatic = true
				dc.result[slot].Target = edge.Target
				dc.result[slot].Root = edge.Root
			}
			// A seeded root expands at its own root-loop turn. Reaching it
			// here still merges flags, but must not steal diagnostic parents
			// or move its consumers ahead of the incumbent root order.
			// Extension members are instead dependents of their extension,
			// walked depth first where reached, as PostgreSQL does.
			if dc.extensionOrder {
				if expand, ok := extensionRootExpansion(dc.r, dc.roots, func(a ids.ObjectAddress) bool { return dc.visits[a].expanded }, edge.Address); ok {
					if err := dc.visit(expand, expand); err != nil {
						return err
					}
				}
			}
			continue
		}
		owner := edge.Address
		owner.SubID = 0
		if edge.Relation != nil {
			owner = edge.Relation.Address()
		} else if edge.Domain != nil {
			owner = edge.Domain.Address()
		}
		slot := -1
		// A genuine selected whole owner subsumes its local payload without
		// pretending that physical removal has happened. Keep walking those
		// identities to discover external consumers. Owned indexes remain
		// explicit AUTO carriers for planning and ordinary grants.
		ownedIndex := edge.Automatic &&
			edge.Relation != nil &&
			edge.Relation.SQLIndex != nil &&
			edge.Relation.SQLIndex.Parent.ClassID == target.ClassID &&
			edge.Relation.SQLIndex.Parent.ObjectID == target.ObjectID
		if !dc.r.Removed(owner) && !dc.seen[owner] || ownedIndex {
			slot = len(dc.result)
			dc.resultSlots[edge.Address] = slot
			dc.result = append(dc.result, edge)
		}
		dc.seen[edge.Address] = true
		if edge.Address.ClassID == ids.TSConfigurationClassID || edge.Address.ClassID == ids.TSParserClassID || edge.Address.ClassID == ids.LanguageClassID {
			if err := dc.visit(edge.Address, root); err != nil {
				return err
			}
		}
		partitionFK := edge.Address.ClassID == 2606 && edge.Relation != nil && edge.Relation.Partition != nil &&
			slices.ContainsFunc(edge.Relation.Constraints.ForeignKeys, func(f catalog.ForeignKeyConstraint) bool {
				return f.OID == edge.Address.ObjectID && f.ParentOID == 0
			})
		if partitionFK || edge.Address.ClassID == 2620 ||
			edge.Address.ClassID == ids.OperatorClassCatalogID ||
			edge.Address.ClassID == ids.OperatorFamilyClassID ||
			edge.Address.ClassID == ids.TypeClassID ||
			edge.Address.ClassID == ids.RelationClassID ||
			edge.Address.ClassID == ids.ExtensionClassID ||
			edge.Address.ClassID == ids.ProcedureClassID ||
			edge.Address.ClassID == ids.TSTemplateClassID ||
			edge.Address.ClassID == ids.TSDictionaryClassID ||
			edge.Address.ClassID == ids.ForeignWrapperClassID ||
			edge.Address.ClassID == ids.ForeignServerClassID ||
			edge.Address.ClassID == ids.ForeignMappingClassID {
			if err := dc.visit(edge.Address, root); err != nil {
				return err
			}
		}
		if slot >= 0 && (dc.columnRootOrder || dc.compositeDefaultOrder || dc.domainRootOrder || dc.procedureRootOrder || dc.extensionOrder) {
			dc.postorder = append(dc.postorder, slot)
		}
	}
	return nil
}
