package stored

import (
	"context"
	"fmt"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

type scalarRoutineDomainRecipe struct {
	hiddenChanged bool
	shapeChanged  bool
}

// A projection points only to private, copy-on-write recipe backing. It runs
// against the complete candidate, after all refreshed owners have joined it.
type scalarRoutineDomainProjection struct {
	base       sqltype.Usage
	check      *catalog.DomainCheckConstraint
	definition *catalog.ColumnDefault
}

func (r *scalarRoutineRefresh) domainDefaultArguments(call *plan.SQLRoutineExpr, args []expr.Expr, recipe *scalarRoutineDomainRecipe) ([]expr.Expr, error) {
	defaults := r.after.SQLDefaults
	if defaults == nil {
		return nil, fmt.Errorf("stuntgres: missing successor routine defaults")
	}
	if args == nil {
		args = slices.Clone(call.Args)
	}
	var projection plan.RoutineDefaultCaptures
	declared := defaults.Dependencies()
	// ValidateStoredProvider already proved that every hidden child is a
	// single nonvariadic input entry and that the two projections agree.
	for slot, input := range call.InputMap {
		if input.Start < call.WrittenCount {
			continue
		}
		node, ok := defaults.Default(slot)
		if !ok {
			return nil, fmt.Errorf("stuntgres: missing successor routine default slot")
		}
		if usage := call.Signature.Inputs[slot]; node.ResultUsage() != usage {
			if r.coerce == nil {
				return nil, fmt.Errorf("stuntgres: missing successor routine default coercion authority")
			}
			var captures []catalog.ExpressionDependency
			var err error
			node, captures, err = r.coerce(node, usage)
			if err != nil {
				return nil, err
			}
			projection.Add(slot, declared, captures)
		}
		args[input.Start] = node
	}
	call.DefaultCaptures = projection
	recipe.hiddenChanged = true
	return args, nil
}

func validateDomainRoutineCaptures(view catalog.Read, base sqltype.Usage, check catalog.DomainCheckConstraint) error {
	_, err := (ScalarRenderer{Validation: true, DomainValue: &base, CapturedChecks: check.Dependencies}).SQL(context.Background(), view, check.Expression)
	return err
}

func (r *scalarRoutineRefresh) projectDomainRecipe(view catalog.Read, projection scalarRoutineDomainProjection) error {
	ctx := context.Background()
	var refs []ids.ObjectRef
	renderer := ScalarRenderer{Validation: true, Dependencies: &refs, checkDefaultScopes: true}
	if definition := projection.definition; definition != nil {
		var snapshot, aliases bool
		renderer.CommentSnapshot, renderer.CatalogAliasReferences = &snapshot, &aliases
		if _, err := renderer.SQL(ctx, view, definition.Expression); err != nil {
			return err
		}
		if !slices.Equal(refs, definition.Dependencies) {
			definition.Dependencies = refs
		}
		definition.CatalogSnapshot, definition.CatalogAliasReferences = snapshot, aliases
		return nil
	}

	check := projection.check
	var routines, hidden []catalog.ExpressionDependency
	purposes := make(map[ids.ObjectRef]catalog.DependencyPurpose)
	renderer.DomainValue, renderer.DependencyPurposes, renderer.routineCaptures = &projection.base, purposes, &routines
	renderer.projectedDefaults = &hidden
	if _, err := renderer.SQL(ctx, view, check.Expression); err != nil {
		return err
	}
	// Scalar projection authenticates the actual captured declarations, not
	// just their current catalog records. In particular an ACL-only change
	// may have installed a newer wrapper while the old capture stays valid.
	byRef := func(ref ids.ObjectRef) func(catalog.ExpressionDependency) bool {
		return func(dep catalog.ExpressionDependency) bool { return dep.Ref == ref }
	}
	existing := check.Dependencies // already private, with the selected call reminted
	kept := existing[:0]
	for _, dep := range existing {
		purpose, present := purposes[dep.Ref]
		if !present || slices.Contains(kept, dep) {
			continue
		}
		if slices.ContainsFunc(routines, byRef(dep.Ref)) {
			if !slices.Contains(routines, dep) {
				continue
			}
		} else if purpose != dep.Purpose {
			// Domain binding records some written operands (notably regclass
			// literals) as definitions. Keep their original captures; only
			// executable occurrences require the renderer's exact purpose.
			if purpose != catalog.OperandDependency || dep.Purpose != catalog.DefinitionDependency {
				continue
			}
		}
		kept = append(kept, dep)
	}

	// Only the slot scope of an installed hidden child can attest its newly
	// introduced executable capture. The owner manifest is not that authority.
	for _, dep := range routines {
		if slices.Contains(kept, dep) {
			continue
		}
		if !slices.Contains(hidden, dep) {
			return fmt.Errorf("stuntgres: missing successor routine default capture")
		}
		kept = append(kept, dep)
	}
	for _, ref := range refs {
		if slices.ContainsFunc(kept, byRef(ref)) {
			continue
		}
		purpose := purposes[ref]
		match := func(dep catalog.ExpressionDependency) bool { return dep.Ref == ref && dep.Purpose == purpose }
		if i := slices.IndexFunc(hidden, match); i >= 0 {
			kept = append(kept, hidden[i])
		} else {
			if ref.Address.ClassID != ids.TypeClassID && ref.Address.ClassID != ids.CollationClassID {
				return fmt.Errorf("stuntgres: missing successor domain CHECK capture")
			}
			// Usage/collation derived on the enclosing recipe can itself select
			// a provider. The renderer has checked that its current identity
			// is the one present in the rebuilt expression.
			address := ref.Address
			address.SubID = 0
			provider, ok := view.Descriptor(address)
			if !ok {
				return fmt.Errorf("stuntgres: missing successor domain CHECK provider")
			}
			kept = append(kept, catalog.ExpressionDependency{Ref: ref, Revision: provider.Revision(), Purpose: purpose})
		}
	}
	check.Dependencies = kept
	return nil
}
