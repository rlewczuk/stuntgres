package view

import (
	"fmt"
	"slices"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/parser"
)

// FreezeRoutineAction shares checked DML/query presentation with rule actions,
// without rule OLD/NEW parameters or a relation-owned rewrite definition.
func FreezeRoutineAction(read catalog.Read, owner ids.SessionToken, syntax parser.Statement, binding analyze.Binding) (stored.RuleAction, error) {
	presentation, err := freezeRuleActionPresentation(read, owner, syntax, binding)
	if err != nil {
		return stored.RuleAction{}, err
	}
	modifiers, err := freezeRuleModifierPresentations(read, owner, binding)
	if err != nil {
		return stored.RuleAction{}, err
	}
	// Captures are statement-wide; presentations can share raw SELECT owners.
	// Keep complete actual-key coverage without partitioning shared captures.
	var owners map[analyze.ViewLiteralPath]bool
	if len(binding.CTEs) != 0 {
		owners = make(map[analyze.ViewLiteralPath]bool)
	}
	prepare := func(part *stored.View, statement parser.Statement) (*stored.View, error) {
		var roots map[analyze.ViewLiteralPath]bool
		if owners != nil {
			var err error
			roots, err = part.LiteralRoots()
			if err != nil {
				return nil, err
			}
		}
		return part.With(func(p *stored.ViewParts) {
			p.ActionSyntax = statement
			p.RoutineInputs = slices.Clone(binding.Parameters.Types)
			if owners == nil {
				return
			}
			p.Capture = p.Capture.Project(roots, owners)
		}), nil
	}
	presentation, err = prepare(presentation, syntax)
	if err != nil {
		return stored.RuleAction{}, err
	}
	for statement, part := range modifiers {
		modifiers[statement], err = prepare(part, statement)
		if err != nil {
			return stored.RuleAction{}, err
		}
	}
	if owners != nil && !binding.Capture.CoveredBy(owners) {
		return stored.RuleAction{}, fmt.Errorf("stuntgres: invalid view literal occurrence path")
	}
	binding = freezeRoutineSources(binding)
	if len(binding.CTEs) != 0 {
		// Actual modifier bindings own separate source lists. One existing
		// immutable mapper reconnects their declarations and every scan.
		mapper := stored.NewRuleTreeMapper(read, nil, 0, nil, stored.RuleTreeMapping{Mutation: func(definition *plan.CTEDefinition) (analyze.Binding, error) {
			mutation, _ := analyze.MutationBinding(definition)
			return freezeRoutineSources(*mutation), nil
		}})
		binding, err = stored.MapRuleBindingRecipes(binding, mapper)
		if err != nil {
			return stored.RuleAction{}, err
		}
	}
	return stored.NewRuleAction(stored.RuleActionParts{Syntax: syntax, Binding: binding, Presentation: presentation, ModifierPresentations: modifiers}), nil
}

func freezeRoutineSources(binding analyze.Binding) analyze.Binding {
	binding.Storage = nil
	binding.Resolvers = analyze.ResolverInputs{}
	binding.QuerySources = slices.Clone(binding.QuerySources)
	for i := range binding.QuerySources {
		binding.QuerySources[i].Storage = nil
		// Recipes retain creation-time slots; execution maps these stable
		// attributes to the live compacted physical row.
		binding.QuerySources[i].FrozenAttributes = append([]int32{}, binding.QuerySources[i].Relation.Attributes...)
	}
	return binding
}
