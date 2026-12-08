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
	return remapTriggers(context.Background(), read, d, mapping, ref, typ, collation, procedure, nil, false)
}

func remapTriggers(
	ctx context.Context,
	read catalog.Read,
	d *catalog.Relation,
	mapping map[ids.ObjectAddress]ids.ObjectAddress,
	ref func(ids.ObjectRef) ids.ObjectRef,
	typ func(*sqltype.Descriptor) *sqltype.Descriptor,
	collation typedef.CollationRemapper,
	procedure catalog.ProcedureRemapper,
	refresh dependencyRefresh,
	typeEvolution bool,
) (*catalog.Relation, error) {
	ctx = nonNilContext(ctx)
	if !d.HasTriggers() {
		return d, nil
	}
	original := TriggersOf(d)
	var list []Trigger
	var slots map[int32]int
	var addressMapper func(ids.ObjectAddress) ids.ObjectAddress
	if mapping != nil {
		addressMapper = objectAddressMapper(mapping)
	}
	for i, t := range original {
		p := t.Parts()
		if !typeEvolution {
			p.Relation, p.Procedure = ref(p.Relation), ref(p.Procedure)
			if p.Constraint.OID != 0 {
				if address, ok := mapping[ids.ObjectAddress{ClassID: 2606, ObjectID: p.Constraint.OID}]; ok {
					p.Constraint.OID = address.ObjectID
				}
				if p.Constraint.From != (ids.ObjectRef{}) {
					p.Constraint.From = ref(p.Constraint.From)
				}
			}
			if p.Parent.ObjectID != 0 {
				p.Parent = remapAddress(p.Parent, ref, addressMapper)
			}
			p.References = slices.Clone(p.References)
			for j, a := range p.References {
				p.References[j] = remapAddress(a, ref, addressMapper)
			}
			p.AutoExtensions = slices.Clone(p.AutoExtensions)
			for j, a := range p.AutoExtensions {
				p.AutoExtensions[j] = remapAddress(a, ref, addressMapper)
			}
		}
		for _, address := range p.AutoExtensions {
			ext, ok := read.Extension(address)
			if !ok {
				return nil, ids.ErrCatalogReplaced
			}
			if err := extension.ValidateProviderHeader(read, ext, ids.ExtensionClassID); err != nil {
				return nil, err
			}
		}
		if typeEvolution {
			if p.When == nil {
				continue
			}
			changed, err := triggerConditionChanged(read, d, p, typ, procedure)
			if err != nil {
				return nil, err
			}
			if !changed {
				continue
			}
		}
		if p.When != nil {
			var err error
			if slots == nil {
				slots = make(map[int32]int, len(d.Attributes))
				for slot, attribute := range d.Attributes {
					slots[attribute] = slot
				}
			}
			mapper := newRuleRemapper(ctx, read, ref, typ, collation, 0, addressMapper, procedure, refresh)
			p.When, err = mapper.scalar(p.When, ScalarRemap{RowRef: ref, Slots: slots, Query: mapper.Nested})
			if err != nil {
				return nil, err
			}
			p.Presentation, err = remapViewMapped(ctx, read, p.Presentation, mapping, ref, typ, collation, refresh, mapper)
			if err != nil {
				return nil, err
			}
			binding, err := remapRuleBindingMapped(read, *p.Binding, ref, typ, collation, mapper)
			if err != nil {
				return nil, err
			}
			p.Binding = &binding
		}
		var next Trigger
		if typeEvolution {
			if err := validateTriggerParts(p); err != nil {
				return nil, err
			}
			next = Trigger{parts: p}
		} else {
			var err error
			next, err = NewTrigger(p)
			if err != nil {
				return nil, err
			}
		}
		if list == nil {
			list = slices.Clone(original)
		}
		list[i] = next
	}
	if err := ctx.Err(); err != nil {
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
