package table

import (
	"fmt"
	"slices"
	"strings"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ddl"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/sqlstate"
)

// StageInheritance records the INHERITS parents of the new table d: column,
// NOT NULL and CHECK provenance, the inherited defaults and generations, and
// the merged CHECK set.
func StageInheritance(h Host, auth ddl.Authority, d *catalog.Relation, b analyze.Binding) error {
	view := h.AccessView(auth)
	if len(b.Create.Inheritance) == 0 {
		return nil
	}
	graph := &catalog.TableInheritance{
		Columns: make(map[int32]catalog.InheritedColumn, len(d.Columns)),
		Checks:  make(map[string]catalog.InheritedConstraint),
		NotNull: make(map[int32]catalog.InheritedConstraint),
	}
	d.Inheritance = graph
	for slot, c := range d.Columns {
		declaration := b.Create.Declarations[slot]
		graph.Columns[d.Attributes[slot]] = catalog.InheritedColumn{
			Local:              b.Create.LocalColumns[c.Name],
			ExplicitDefault:    declaration.DefaultExpr != nil || declaration.Serial || declaration.CopiedDefault,
			ExplicitGeneration: declaration.Generation != nil || declaration.CopiedGeneration,
		}
	}
	for _, c := range d.Constraints.NotNull {
		graph.NotNull[c.Attribute] = catalog.InheritedConstraint{Local: true}
	}
	var defaultConflicts, generationConflicts map[int32]bool
	for _, in := range b.Create.Inheritance {
		graph.Parents = append(graph.Parents, catalog.InheritanceParent{Relation: in.Source.Address(), Seqno: int32(len(graph.Parents) + 1)})
		h.TableStage().CaptureLikeSource(in.Source)
		mapper := analyze.LikeInput{Ref: in.Ref, Source: in.Source, TargetSlots: make([]int, len(in.Source.Columns))}
		for slot, c := range in.Source.Columns {
			targetSlot := d.Index[c.Name]
			mapper.TargetSlots[slot] = targetSlot
			target := d.Attributes[targetSlot]
			provenance := graph.Columns[target]
			provenance.Origins = append(provenance.Origins, catalog.InheritanceOrigin{Parent: in.Source.Address(), Attribute: in.Source.Attributes[slot]})
			graph.Columns[target] = provenance
		}
		for _, c := range in.Source.Constraints.NotNull {
			if c.NoInherit {
				continue
			}
			sourceSlot := slices.Index(in.Source.Attributes, c.Attribute)
			targetSlot := mapper.TargetSlots[sourceSlot]
			target := d.Attributes[targetSlot]
			provenance := graph.NotNull[target]
			provenance.Origins = append(provenance.Origins, catalog.InheritanceOrigin{Parent: in.Source.Address(), Attribute: c.Attribute, Constraint: c.OID})
			graph.NotNull[target] = provenance
			if !slices.ContainsFunc(d.Constraints.NotNull, func(n catalog.NotNullConstraint) bool { return n.Attribute == target }) {
				d.Constraints.NotNull = append(d.Constraints.NotNull, catalog.NotNullConstraint{Name: c.Name, Attribute: target})
			}
			d.Columns[targetSlot].Nullable = false
		}
		for sourceSlot, sourceAttribute := range in.Source.Attributes {
			target := d.Attributes[mapper.TargetSlots[sourceSlot]]
			// LIKE expressions arrive after inherited conflicts are checked; only a
			// raw child DEFAULT (including serial) can resolve a parent conflict.
			declaration := b.Create.Declarations[mapper.TargetSlots[sourceSlot]]
			if old, ok := in.Source.ColumnMeta.Defaults[sourceAttribute]; ok && declaration.DefaultExpr == nil && !declaration.Serial {
				if incumbent, ok := d.ColumnMeta.Defaults[target]; ok && !analyze.SameGroupExpression(incumbent.Expression, old.Expression) {
					if defaultConflicts == nil {
						defaultConflicts = make(map[int32]bool)
					}
					defaultConflicts[target] = true
				}
				copied := old
				copied.OID = 0
				if err := validateCookedDefaultTemporary(copied.Expression, view.Catalog.MustNamespace(d.Namespace()).Temporary); err != nil {
					return err
				}
				if d.ColumnMeta.Defaults == nil {
					d.ColumnMeta.Defaults = make(map[int32]catalog.ColumnDefault)
				}
				d.ColumnMeta.Defaults[target] = copied
			}
			if old, ok := in.Source.ColumnMeta.Generations[sourceAttribute]; ok && declaration.Generation == nil {
				node, err := stored.RemapLikeExpression(&mapper, old.Expression, d, view.Catalog)
				if err != nil {
					return err
				}
				planned, err := stored.RemapLikeExpression(&mapper, old.Planned, d, view.Catalog)
				if err != nil {
					return err
				}
				if incumbent, ok := d.ColumnMeta.Generations[target]; ok && !analyze.SameGroupExpression(incumbent.Expression, node) {
					if generationConflicts == nil {
						generationConflicts = make(map[int32]bool)
					}
					generationConflicts[target] = true
				}
				copied := catalog.ColumnGeneration{Kind: old.Kind, Expression: node, Planned: planned}
				if _, err := (stored.ScalarRenderer{
					ACLOutput:       regobj.ACLItemOutput{CatalogOwner: view.CatalogOwner, Roles: view.Roles},
					Owner:           d,
					Dependencies:    &copied.Dependencies,
					CommentSnapshot: &copied.CatalogSnapshot,
				}).SQL(
					h.Context(),
					view.Catalog,
					node,
				); err != nil {
					return err
				}
				if d.ColumnMeta.Generations == nil {
					d.ColumnMeta.Generations = make(map[int32]catalog.ColumnGeneration)
				}
				d.ColumnMeta.Generations[target] = copied
			}
		}
		for _, old := range OrderedChecks(in.Source) {
			if old.NoInherit {
				continue
			}
			node, err := stored.RemapLikeExpression(&mapper, old.Expression, d, view.Catalog)
			if err != nil {
				return err
			}
			provenance := graph.Checks[old.Name]
			provenance.Origins = append(provenance.Origins, catalog.InheritanceOrigin{Parent: in.Source.Address(), Constraint: old.OID})
			graph.Checks[old.Name] = provenance
			incumbent := slices.IndexFunc(d.Constraints.Check, func(c catalog.CheckConstraint) bool { return c.Name == old.Name })
			if incumbent >= 0 {
				if !analyze.SameGroupExpression(d.Constraints.Check[incumbent].Expression, node) {
					return sqlstate.New("42710", fmt.Sprintf(`check constraint name "%s" appears multiple times but with different expressions`, old.Name))
				}
				if !old.NotEnforced {
					d.Constraints.Check[incumbent].NotEnforced = false
					d.Constraints.Check[incumbent].NotValid = false
				}
				continue
			}
			copied := catalog.CheckConstraint{
				Name:        old.Name,
				Ordinal:     len(d.Constraints.Check),
				Expression:  node,
				NotEnforced: old.NotEnforced,
				NotValid:    old.NotEnforced,
			}
			var dependencies []ids.ObjectRef
			if _, err := (stored.ScalarRenderer{
				ACLOutput:          regobj.ACLItemOutput{CatalogOwner: view.CatalogOwner, Roles: view.Roles},
				Owner:              d,
				Dependencies:       &dependencies,
				CommentSnapshot:    &copied.CommentSnapshot,
				VisibilitySnapshot: &copied.VisibilitySnapshot,
			}).SQL(
				h.Context(),
				view.Catalog,
				node,
			); err != nil {
				return err
			}
			for _, ref := range dependencies {
				dependency := catalog.ExpressionDependency{Ref: ref, Revision: d.Revision()}
				// Row remapping does not recapture external declarations. Keep
				// their original hard manifest, including a routine's captured
				// revision across lawful identity/owner COW publications.
				captured := false
				for _, original := range old.Dependencies {
					if original.Ref == ref {
						dependency = original
						captured = true
						break
					}
				}
				if !captured {
					if ref.Address.ClassID == ids.ProcedureClassID {
						return fmt.Errorf("stuntgres: missing inherited check routine dependency")
					}
					address := ref.Address
					address.SubID = 0
					if provider, ok := view.Catalog.Descriptor(address); ok {
						dependency.Revision = provider.Revision()
					}
				}
				copied.Dependencies = append(copied.Dependencies, dependency)
			}
			d.Constraints.Check = append(d.Constraints.Check, copied)
		}
	}
	for slot, attribute := range d.Attributes {
		if defaultConflicts[attribute] {
			diagnostic := sqlstate.New("42611", fmt.Sprintf(`column "%s" inherits conflicting default values`, d.Columns[slot].Name))
			diagnostic.Hint = "To resolve the conflict, specify a default explicitly."
			return diagnostic
		}
		if generationConflicts[attribute] {
			diagnostic := sqlstate.New("42611", fmt.Sprintf(`column "%s" inherits conflicting generation expressions`, d.Columns[slot].Name))
			diagnostic.Hint = "To resolve the conflict, specify a generation expression explicitly."
			return diagnostic
		}
	}
	used := make(map[string]bool)
	for _, constraint := range d.Constraints.Check {
		used[constraint.Name] = true
	}
	for _, constraint := range d.Constraints.NotNull {
		if graph.NotNull[constraint.Attribute].Local && constraint.Name != "" {
			used[constraint.Name] = true
		}
	}
	for i := range d.Constraints.NotNull {
		constraint := &d.Constraints.NotNull[i]
		if graph.NotNull[constraint.Attribute].Local {
			continue
		}
		if used[constraint.Name] {
			constraint.Name = ""
		} else {
			used[constraint.Name] = true
		}
	}
	slices.SortFunc(d.Constraints.Check, func(a, b catalog.CheckConstraint) int { return strings.Compare(a.Name, b.Name) })
	return nil
}
