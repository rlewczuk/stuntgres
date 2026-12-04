package stored

import (
	"fmt"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
)

// Reuse the persisted recipe's actual reference when validating it. COW ACL and
// owner changes do not replace lifetime identity; native retagging remaps both
// the descriptor carrier and existing manifest before this renderer runs.
func (r ScalarRenderer) recordStoredRoutine(view catalog.Read, node expr.Expr) error {
	if selected, ok := node.(plan.SelectedOperatorExpr); ok {
		// The wrapper owns operator identity, not a second invocation. Its
		// actual provider owns the selected routine and immutable body.
		return r.recordStoredRoutine(view, selected.Provider)
	}
	if call, ok := node.(plan.SQLRoutineExpr); ok && r.indexMetadata {
		_, err := r.indexMetadataRoutine(view, call)
		return err
	}
	if expression, ok := node.(plan.ArrayCastExpr); ok {
		// The element template is executed but is not emitted as standalone
		// SQL. Its lexical input belongs to the enclosing array conversion;
		// its selected routines still need the consumer's original manifest.
		var failure error
		plan.WalkExpression(expression.Element, func(child expr.Expr) {
			if failure == nil {
				failure = r.recordStoredRoutine(view, child)
			}
		})
		if failure != nil {
			return failure
		}
	}
	if expression, ok := node.(plan.CaseExpr); ok && expression.Test != nil {
		for _, arm := range expression.Arms {
			var failure error
			plan.WalkExpression(arm.Test, func(child expr.Expr) {
				if failure == nil {
					failure = r.recordStoredRoutine(view, child)
				}
			})
			if failure != nil {
				return failure
			}
			if arm.Routine != nil {
				if err := r.recordStoredRoutineDescriptor(view, arm.Routine); err != nil {
					return err
				}
			}
		}
	}
	captured, err := routine.ExpressionRoutineDescriptor(node)
	if err != nil || captured == nil {
		return err
	}
	if err := r.recordStoredRoutineDescriptor(view, captured); err != nil {
		return err
	}
	return routine.WalkRoutineBody(captured, node, func(body *catalog.Procedure) error {
		current, ok := r.descriptor(view, body.Address()).(*catalog.Procedure)
		if !ok || !routine.SameRoutineDeclaration(current, body) {
			return fmt.Errorf("stuntgres: stale stored SQL body declaration")
		}
		// Body links describe immutable declarations; only this renderer's
		// original captured manifest can supply the remapped owning lifetime.
		return r.recordStoredRoutineDescriptor(view, body)
	})
}

func (r ScalarRenderer) recordStoredRoutineDescriptor(view catalog.Read, captured *catalog.Procedure) error {
	current, err := routine.ValidateStoredRoutineDescriptor(view, captured)
	if err != nil {
		return err
	}
	ref := view.CatalogOwner().Domain.Ref(view.Epoch(), current.Address())
	dependency := catalog.ExpressionDependency{Ref: ref, Revision: captured.Revision(), Purpose: catalog.DefinitionDependency}
	if r.defaultScope != nil {
		scope := r.defaultScope
		if !slices.Contains(scope.dependencies, dependency) {
			return fmt.Errorf("stuntgres: missing stored routine default dependency")
		}
		if slices.Contains(scope.added, dependency) && !slices.Contains(scope.seen, dependency) {
			scope.seen = append(scope.seen, dependency)
		}
	}
	if r.routineCaptures != nil {
		*r.routineCaptures = append(*r.routineCaptures, dependency)
		if r.defaultScope != nil && r.projectedDefaults != nil && !slices.Contains(*r.projectedDefaults, dependency) {
			*r.projectedDefaults = append(*r.projectedDefaults, dependency)
		}
	}
	for _, old := range r.CapturedManifest {
		if old.Address == ref.Address {
			if !ReferenceEpochValid(view, r.retainedConsumer(), old) {
				return fmt.Errorf("stuntgres: stale stored routine reference")
			}
			r.record(old)
			return nil
		}
	}
	for _, old := range r.CapturedChecks {
		if old.Ref.Address == ref.Address && captured.Revision() == old.Revision && old.Purpose == catalog.DefinitionDependency {
			if !ReferenceEpochValid(view, r.retainedConsumer(), old.Ref) {
				return fmt.Errorf("stuntgres: stale stored routine dependency")
			}
			r.record(old.Ref)
			return nil
		}
	}
	if r.CapturedChecks != nil {
		return fmt.Errorf("stuntgres: missing stored routine dependency")
	}
	r.record(ref)
	return nil
}
