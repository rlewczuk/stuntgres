package stored

import (
	"context"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/sqltype"
)

// RemapTriggers maps each identity and type exactly once into the destination
// catalog, leaving every source descriptor, recipe and frame untouched.
func RemapTriggers(
	read catalog.Read,
	d *catalog.Relation,
	mapping map[ids.ObjectAddress]ids.ObjectAddress,
	ref func(ids.ObjectRef) ids.ObjectRef,
	typ func(*sqltype.Descriptor) *sqltype.Descriptor,
	collation typedef.CollationRemapper,
	procedure catalog.ProcedureRemapper,
) (*catalog.Relation, error) {
	p := remapPolicy{ctx: context.Background(), read: read, mapping: mapping, ref: ref, typ: typ, collation: collation, procedure: procedure}
	return p.triggers(d, false)
}

func (p remapPolicy) triggers(d *catalog.Relation, typeEvolution bool) (*catalog.Relation, error) {
	p.ctx = nonNilContext(p.ctx)
	if !d.HasTriggers() {
		return d, nil
	}
	original := TriggersOf(d)
	var list []Trigger
	var slots map[int32]int
	var addressMapper func(ids.ObjectAddress) ids.ObjectAddress
	if p.mapping != nil {
		addressMapper = objectAddressMapper(p.mapping)
	}
	for i, t := range original {
		parts := t.Parts()
		if !typeEvolution {
			parts.Relation, parts.Procedure = p.ref(parts.Relation), p.ref(parts.Procedure)
			if parts.Constraint.OID != 0 {
				if address, ok := p.mapping[ids.ObjectAddress{ClassID: 2606, ObjectID: parts.Constraint.OID}]; ok {
					parts.Constraint.OID = address.ObjectID
				}
				if parts.Constraint.From != (ids.ObjectRef{}) {
					parts.Constraint.From = p.ref(parts.Constraint.From)
				}
			}
			if parts.Parent.ObjectID != 0 {
				parts.Parent = remapAddress(parts.Parent, p.ref, addressMapper)
			}
			parts.References = slices.Clone(parts.References)
			for j, a := range parts.References {
				parts.References[j] = remapAddress(a, p.ref, addressMapper)
			}
			parts.AutoExtensions = slices.Clone(parts.AutoExtensions)
			for j, a := range parts.AutoExtensions {
				parts.AutoExtensions[j] = remapAddress(a, p.ref, addressMapper)
			}
		}
		for _, address := range parts.AutoExtensions {
			ext, ok := p.read.Extension(address)
			if !ok {
				return nil, ids.ErrCatalogReplaced
			}
			if err := extension.ValidateProviderHeader(p.read, ext, ids.ExtensionClassID); err != nil {
				return nil, err
			}
		}
		if typeEvolution {
			if parts.When == nil {
				continue
			}
			changed, err := triggerConditionChanged(p.read, d, parts, p.typ, p.procedure)
			if err != nil {
				return nil, err
			}
			if !changed {
				continue
			}
		}
		if parts.When != nil {
			var err error
			if slots == nil {
				slots = make(map[int32]int, len(d.Attributes))
				for slot, attribute := range d.Attributes {
					slots[attribute] = slot
				}
			}
			mapper := p.ruleMapper(0, addressMapper)
			parts.When, err = mapper.scalar(parts.When, ScalarRemap{RowRef: p.ref, Slots: slots, Query: mapper.Nested})
			if err != nil {
				return nil, err
			}
			parts.Presentation, err = p.frozenViewIn(parts.Presentation, mapper)
			if err != nil {
				return nil, err
			}
			binding, err := p.ruleBinding(*parts.Binding, mapper)
			if err != nil {
				return nil, err
			}
			parts.Binding = &binding
		}
		var next Trigger
		if typeEvolution {
			if err := validateTriggerParts(parts); err != nil {
				return nil, err
			}
			next = Trigger{parts: parts}
		} else {
			var err error
			next, err = NewTrigger(parts)
			if err != nil {
				return nil, err
			}
		}
		if list == nil {
			list = slices.Clone(original)
		}
		list[i] = next
	}
	if err := p.ctx.Err(); err != nil {
		return nil, err
	}
	if list == nil {
		return d, nil
	}
	copy := *d
	copy.Triggers = TriggersPayload(list)
	return &copy, nil
}

// Ordinary type evolution cannot remap object references or dependency stamps.
// Check the executable, synthetic SELECT recipes and presentation occurrences
// without reminting them. A changed input still takes the full remap path.
func triggerConditionChanged(
	read catalog.Read, d *catalog.Relation, p TriggerParts,
	typ func(*sqltype.Descriptor) *sqltype.Descriptor, procedure catalog.ProcedureRemapper,
) (bool, error) {
	retag := ScalarRetag{Type: typ, Procedure: func(captured *catalog.Procedure) (*catalog.Procedure, error) {
		mapped, err := procedure(captured)
		if err == nil && captured != nil {
			current, _ := read.Procedure(captured.Address())
			if routine.SameRoutineDeclaration(current, captured) {
				// The operation remapper also copies unchanged declarations.
				return captured, nil
			}
		}
		return mapped, err
	}}
	slotsChanged := false
	_, changed, err := MapExpression(read, p.When, retag, nil, func(node expr.Expr) (expr.Expr, bool, error) {
		if column, ok := node.(plan.ColumnExpr); ok {
			slot := d.IndexForAttribute(column.Origin.Address.SubID)
			slotsChanged = slotsChanged || slot < 0 || slot != column.Slot ||
				column.Virtual != nil && (column.RowStart != 0 || column.RowWidth != len(d.Attributes))
		}
		return node, false, nil
	})
	if err != nil || changed || slotsChanged {
		return changed || slotsChanged, err
	}

	frozen := &p.Presentation.parts
	for _, column := range frozen.Capture.Columns {
		if column.RuleSide != 0 {
			address := column.RuleRef.Address
			address.SubID = 0
			if relation, ok := read.Relation(address); ok && relation.IndexForAttribute(column.RuleRef.Address.SubID) != column.Slot {
				return true, nil
			}
		}
	}
	for _, usage := range frozen.Capture.CastUsages {
		if typ(usage.Type) != usage.Type {
			return true, nil
		}
	}
	for _, occurrence := range frozen.Capture.Composites {
		if typ(occurrence.Base.Type) != occurrence.Base.Type {
			return true, nil
		}
	}
	for _, usages := range [][]sqltype.Usage{frozen.RoutineInputs, p.Binding.Parameters.Types} {
		for _, usage := range usages {
			if typ(usage.Type) != usage.Type {
				return true, nil
			}
		}
	}
	for _, literal := range frozen.Capture.Literals {
		if _, changed, err := MapExpression(read, literal, retag, nil, nil); changed || err != nil {
			return changed, err
		}
	}

	// A trigger WHEN has no DML target or query sources. Any other input
	// shape must go through the general binding/view remappers.
	if p.Binding.Relation != nil || len(p.Binding.QuerySources) != 0 || len(p.Binding.CTEs) != 0 || len(frozen.Sources) != 0 {
		return true, nil
	}
	for i, query := range [2]*plan.Query{frozen.Query, p.Binding.Query} {
		if i != 0 && query == frozen.Query {
			break
		}
		project, ok := query.Root.(*plan.ProjectNode)
		if !ok {
			return true, nil
		}
		child, ok := project.Child.(*plan.SingletonNode)
		if !ok {
			return true, nil
		}
		for _, schema := range [2][]catalog.Column{project.Schema(), child.Schema()} {
			for _, column := range schema {
				if typ(column.Usage.Type) != column.Usage.Type {
					return true, nil
				}
			}
		}
		for _, nodes := range [2][]expr.Expr{project.Expressions, project.AnalysisExpressions} {
			for _, node := range nodes {
				if _, changed, err := MapExpression(read, node, retag, nil, nil); changed || err != nil {
					return changed, err
				}
			}
		}
	}
	return false, nil
}
