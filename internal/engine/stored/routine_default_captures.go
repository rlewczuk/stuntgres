package stored

import (
	"fmt"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
)

// Ref remapping has already reowned the call and its captures in parallel.
// Revision remapping uses only actual predecessor/successor carriers from the
// same hidden argument occurrence, never an address lookup in the destination.
func retagRoutineDefaultCaptures(old, next plan.SQLRoutineExpr) (plan.RoutineDefaultCaptures, error) {
	if old.WrittenCount == len(old.Args) ||
		old.Procedure == next.Procedure && &old.Args[0] == &next.Args[0] {
		return old.DefaultCaptures, nil
	}
	if old.Procedure.SQLDefaults == nil {
		return plan.RoutineDefaultCaptures{}, fmt.Errorf("stuntgres: missing source routine default manifest")
	}
	source := old.Procedure.SQLDefaults.Dependencies()
	declared := next.Procedure.SQLDefaults.Dependencies()
	var projected plan.RoutineDefaultCaptures
	changed := false
	for slot, input := range old.InputMap {
		if input.Start < old.WrittenCount {
			continue
		}
		owned := old.DefaultDependencies(slot)
		if len(owned) < len(source) {
			return plan.RoutineDefaultCaptures{}, fmt.Errorf("stuntgres: invalid source routine default manifest")
		}
		selected := owned[len(source):]
		oldNodes, err := defaultRoutineOccurrences(old.Args[input.Start], old.Ref)
		if err != nil {
			return plan.RoutineDefaultCaptures{}, err
		}
		if len(oldNodes) != 0 {
			newNodes, err := defaultRoutineOccurrences(next.Args[input.Start], next.Ref)
			if err != nil {
				return plan.RoutineDefaultCaptures{}, err
			}
			var private []catalog.ExpressionDependency
			for i, dep := range owned {
				revised := dep
				survives := false
				for site, before := range oldNodes {
					after, ok := newNodes[site]
					if !ok || before != dep {
						continue
					}
					if after == dep {
						survives = true
						continue
					}
					if revised != dep && revised != after {
						return plan.RoutineDefaultCaptures{}, fmt.Errorf("stuntgres: conflicting mapped routine default captures")
					}
					revised = after
				}
				if revised == dep {
					continue
				}
				if private == nil {
					private = slices.Clone(selected)
				}
				if i >= len(source) && !survives {
					private[i-len(source)] = revised
				} else {
					private = append(private, revised)
				}
				changed = true
			}
			if private != nil {
				selected = private
			}
		}
		if len(selected) != 0 {
			changed = changed || !slices.Equal(owned[:len(source)], declared)
			projected.Add(slot, declared, selected)
		}
	}
	if !changed {
		return old.DefaultCaptures, nil
	}
	return projected, nil
}

type defaultRoutineSite struct {
	ref        ids.ObjectRef
	source     expr.FoldSourceOccurrence
	occurrence uint32
}

func defaultRoutineOccurrences(node expr.Expr, owner ids.ObjectRef) (map[defaultRoutineSite]catalog.ExpressionDependency, error) {
	var captures map[defaultRoutineSite]catalog.ExpressionDependency
	var failure error
	var walk func(expr.Expr)
	walk = func(node expr.Expr) {
		if failure != nil || node == nil {
			return
		}
		p, err := routine.ExpressionRoutineDescriptor(node)
		if err != nil {
			failure = err
			return
		}
		if p != nil {
			ref := owner
			ref.Address = p.Address()
			if n, ok := node.(expr.Referencing); ok && n.ObjectReference().Address.ClassID == ids.ProcedureClassID {
				ref = n.ObjectReference()
			}
			info := expr.InfoOf(node)
			site := defaultRoutineSite{ref, info.Source, info.Occurrence}
			dependency := catalog.ExpressionDependency{Ref: ref, Revision: p.Revision(), Purpose: catalog.DefinitionDependency}
			if prior, ok := captures[site]; ok && prior != dependency {
				failure = fmt.Errorf("stuntgres: conflicting routine default occurrence")
				return
			}
			if captures == nil {
				captures = make(map[defaultRoutineSite]catalog.ExpressionDependency)
			}
			captures[site] = dependency
		}
		if call, ok := node.(plan.SQLRoutineExpr); ok {
			// An inner hidden formal selects its own scope, not this one.
			for _, child := range call.Args[:call.WrittenCount] {
				walk(child)
			}
			return
		}
		plan.ExpressionChildren(node, walk)
	}
	walk(node)
	return captures, failure
}
