package stored

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// RoutineProgram retains immutable analyzed recipes, never an opened executor,
// data snapshot, session frame, or permission decision.
type RoutineProgram struct {
	actions            []RuleAction
	actionDependencies [][]catalog.ExpressionDependency
	dependencies       []catalog.ExpressionDependency
	releaseTree        *sqltype.NodeTreePayload
	standardReturn     bool
}

func NewRoutineProgram(actions []RuleAction) *RoutineProgram {
	actions = slices.Clone(actions)
	for i := range actions {
		action := &actions[i]
		original := action.binding.Dependencies
		dependencies := slices.Clip(original)
		capture := func(dependency catalog.ExpressionDependency) {
			dependencies = append(dependencies, dependency)
		}
		// Freeze destination identities before any executable slot refresh.
		// Publication validates the same action and modifier shapes.
		if err := visitRoutineWriteTargets(action.syntax, &action.binding, capture); err != nil {
			continue
		}
		if err := VisitRuleModifiers(action.binding, func(definition *plan.CTEDefinition, mutation *analyze.Binding) error {
			return visitRoutineWriteTargets(definition.Statement, mutation, capture)
		}); err != nil {
			continue
		}
		if len(dependencies) != len(original) {
			action.binding.Dependencies = dependencies
		}
	}
	return newRoutineProgram(actions)
}

func newRoutineProgram(actions []RuleAction) *RoutineProgram {
	p := &RoutineProgram{actions: actions, actionDependencies: make([][]catalog.ExpressionDependency, len(actions))}
	for i, action := range actions {
		var dependencies []catalog.ExpressionDependency
		visitRoutineActionDependencies(action, func(dependency catalog.ExpressionDependency) {
			dependencies = append(dependencies, dependency)
		})
		p.actionDependencies[i] = dependencies
		p.dependencies = append(p.dependencies, dependencies...)
	}
	p.dependencies = routineDependencySet(p.dependencies)
	return p
}

func visitRoutineActionDependencies(action RuleAction, visit func(catalog.ExpressionDependency)) {
	if action.binding.Relation != nil {
		visit(catalog.ExpressionDependency{Ref: action.binding.Ref, Revision: action.binding.Relation.Revision()})
	}
	for _, source := range action.binding.QuerySources {
		if source.Relation != nil {
			visit(catalog.ExpressionDependency{Ref: source.Ref, Revision: source.Relation.Revision()})
		}
	}
	for _, dependency := range action.binding.Dependencies {
		visit(dependency)
	}
	if action.presentation != nil {
		for _, dependency := range action.presentation.Dependencies() {
			visit(dependency)
		}
	}
	for _, presentation := range action.modifierPresentations {
		if presentation != nil {
			for _, dependency := range presentation.Dependencies() {
				visit(dependency)
			}
		}
	}
}
func RoutineProgramOf(d *catalog.Procedure) (*RoutineProgram, error) {
	p, ok := d.SQLBody.(*RoutineProgram)
	if !ok || p == nil || d.SQL == nil || !d.SQL.Standard || p.Len() != len(d.SQL.Statements) {
		return nil, fmt.Errorf("stuntgres: invalid SQL-standard routine program")
	}
	return p, nil
}
func (p *RoutineProgram) Len() int                                     { return len(p.actions) }
func (p *RoutineProgram) Action(i int) RuleAction                      { return p.actions[i] }
func (p *RoutineProgram) Dependencies() []catalog.ExpressionDependency { return p.dependencies }

// ExportRootDemand is immutable recipe metadata, not execution authority.
func (p *RoutineProgram) ExportRootDemand() bool {
	for _, action := range p.actions {
		b := action.binding
		if b.ExportRoots || b.Query != nil && b.Query.ExportRoots || b.Returning != nil && b.Returning.ExportRoots {
			return true
		}
	}
	return false
}
func (p *RoutineProgram) StatementSQL(ctx context.Context, view catalog.Read, i int) (string, error) {
	if err := p.ValidateAction(view, i); err != nil {
		return "", err
	}
	if raw, ok := p.actions[i].syntax.(*parser.Select); ok && raw.RoutineReturn {
		return routineReturnSQL(ctx, view, ruleRendering{RuleAction: p.actions[i]})
	}
	return RuleActionSQL(ctx, view, p.actions[i])
}
func (p *RoutineProgram) Validate(view catalog.Read) error {
	if len(p.actionDependencies) != len(p.actions) {
		return fmt.Errorf("stuntgres: incomplete routine dependency capture")
	}
	for i := range p.actions {
		if err := p.ValidateAction(view, i); err != nil {
			return err
		}
	}
	return p.validateDependencySet()
}

// ValidateAction checks only the reached immutable command against current
// catalog facts. Authorization remains the invoker admission owner's job.
func (p *RoutineProgram) ValidateAction(view catalog.Read, i int) error {
	if i < 0 || i >= len(p.actions) || i >= len(p.actionDependencies) {
		return fmt.Errorf("stuntgres: invalid routine command index")
	}
	for _, dependency := range p.actionDependencies[i] {
		ref := dependency.Ref
		if ref.Domain() == nil || ref.Domain() != view.CatalogOwner().Domain || ref.Epoch != view.Epoch() {
			return ids.ErrCatalogReplaced
		}
		address := ref.Address
		address.SubID = 0
		d, ok := view.Find(address)
		if !ok {
			return ids.ErrCatalogReplaced
		}
		if ref.Address.SubID != 0 {
			relation, ok := d.(*catalog.Relation)
			if !ok || !relation.HasSupportedAttribute(ref.Address.SubID) {
				return ids.ErrCatalogReplaced
			}
		}
		if !dependency.Purpose.Valid() || dependency.Revision == 0 {
			return fmt.Errorf("stuntgres: invalid routine dependency capture")
		}
	}
	action := p.actions[i]
	if action.syntax == nil || action.presentation == nil {
		return fmt.Errorf("stuntgres: incomplete routine command capture")
	}
	if err := validateRoutineActionShape(action); err != nil {
		return err
	}
	if err := validateRoutineGrouping(action, p.actionDependencies[i], view); err != nil {
		return err
	}
	if err := validateRoutineActionScalars(action, view); err != nil {
		return err
	}
	if err := validateRoutineModifiers(action, view); err != nil {
		return err
	}
	return validateRoutineCapture(action, p.actionDependencies[i], view)
}
func (p *RoutineProgram) Rebind(
	view catalog.Read,
	mapping map[ids.ObjectAddress]ids.ObjectAddress,
	remap *catalog.RoutineRemap,
) (catalog.RoutineProgram, error) {
	if err := p.validateDependencySet(); err != nil {
		return nil, err
	}
	if remap.RefreshDependency != nil {
		for _, dependency := range p.dependencies {
			if _, err := remap.RefreshDependency(dependency); err != nil {
				return nil, err
			}
		}
	}
	var invalidReference bool
	var domain *ids.Domain
	var epoch ids.CatalogEpoch
	if len(p.dependencies) != 0 {
		domain, epoch = p.dependencies[0].Ref.Domain(), p.dependencies[0].Ref.Epoch
	}
	ctx := nonNilContext(remap.Context)
	// Address projections (schema origins and alias datum OIDs) carry no
	// lifetime authority. Keep them out of the checked ObjectRef boundary.
	addressMapper := objectAddressMapper(mapping)
	ref := func(old ids.ObjectRef) ids.ObjectRef {
		if old == (ids.ObjectRef{}) {
			return old
		}
		if old.Domain() == nil || domain == nil || old.Domain() != domain || old.Epoch != epoch {
			invalidReference = true
			return old
		}
		return view.CatalogOwner().Domain.Ref(view.Epoch(), addressMapper(old.Address))
	}
	typ, collation, procedure := remap.Type, remap.Collation, remap.Procedure
	refresh := dependencyRefresh(remap.RefreshDependency)
	actions := slices.Clone(p.actions)
	var mapper *ViewQueryRemapper
	for i := range actions {
		a := &actions[i]
		if err := validateRoutineActionShape(*a); err != nil {
			return nil, err
		}
		var err error
		if a.presentation == nil {
			return nil, fmt.Errorf("stuntgres: missing frozen routine formal namespace")
		}
		if err := validateRoutineGrouping(*a, p.actionDependencies[i], catalog.Read{}); err != nil {
			return nil, err
		}
		if err := validateRoutineCapture(*a, p.actionDependencies[i], catalog.Read{}); err != nil {
			return nil, err
		}
		if err := validateRoutineScalars(a.presentation, catalog.Read{}); err != nil {
			return nil, err
		}
		if err := validateRoutineActionScalars(*a, catalog.Read{}); err != nil {
			return nil, err
		}
		if err := validateRoutineModifiers(*a, catalog.Read{}); err != nil {
			return nil, err
		}
		// Live whole-row layouts evolve only within the same catalog.
		var retired routineRetiredReads
		if len(mapping) == 0 {
			retired, err = retiredRoutineWholeRowReads(view, *a, p.actionDependencies[i])
			if err != nil {
				return nil, err
			}
		}
		if mapper == nil {
			mapper = newRuleRemapper(ctx, view, ref, typ, collation, len(a.presentation.parts.RoutineInputs), addressMapper, procedure, refresh)
		} else if mapper.routineFormals != len(a.presentation.parts.RoutineInputs) {
			return nil, fmt.Errorf("stuntgres: mismatched checked routine formal namespace")
		}
		mapper.retiredRoutineReads = retired
		mapper.routineRows = len(mapping) == 0
		a.binding, err = remapRuleBindingMapped(view, a.binding, ref, typ, collation, mapper)
		if invalidReference {
			return nil, ids.ErrCatalogReplaced
		}
		if err != nil {
			return nil, err
		}
		a.presentation, err = remapViewMapped(ctx, view, a.presentation, mapping, ref, typ, collation, refresh, mapper)
		if invalidReference {
			return nil, ids.ErrCatalogReplaced
		}
		if err != nil {
			return nil, err
		}
		a.modifierPresentations = maps.Clone(a.modifierPresentations)
		for statement, presentation := range a.modifierPresentations {
			if err := validateRoutineScalars(presentation, catalog.Read{}); err != nil {
				return nil, err
			}
			a.modifierPresentations[statement], err = remapViewMapped(ctx, view, presentation, mapping, ref, typ, collation, refresh, mapper)
			if err != nil {
				return nil, err
			}
		}
	}
	if invalidReference {
		return nil, ids.ErrCatalogReplaced
	}
	// The binding remapper already transported the original write captures.
	next := newRoutineProgram(actions)
	next.releaseTree, next.standardReturn = p.releaseTree, p.standardReturn
	if p.releaseTree != nil && mapper != nil {
		var err error
		next.releaseTree, err = mapper.remapRelease(p.releaseTree)
		if err != nil {
			return nil, err
		}
	}
	if err := next.Validate(view); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return next, nil
}
