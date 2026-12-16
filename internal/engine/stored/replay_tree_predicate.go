package stored

import (
	"bytes"
	"context"
	"fmt"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/sqltype"
)

// ReplayRecipe uses the incumbent logical Dump renderer, including captured
// subquery bindings and the real OLD/NEW namespace. It never deparses via a
// replacement named rule. Absent qualifications have no logical recipe.
func (t RewriteQualCarrier) ReplayRecipe(ctx context.Context, read catalog.Read) (event, sql string, err error) {
	if t.rule == nil || t.rule.condition == nil {
		return "", "", nil
	}
	v := t.rule.conditionPresentation
	if v == nil || v.parts.Syntax == nil || len(v.parts.Syntax.Targets) != 1 || v.parts.Query == nil {
		return "", "", fmt.Errorf("stuntgres: missing rewrite qualification presentation")
	}
	project, ok := v.parts.Query.Root.(*plan.ProjectNode)
	if !ok {
		return "", "", fmt.Errorf("stuntgres: invalid rewrite qualification presentation")
	}
	r := NewQueryRenderer(v)
	r.Frame = project.Frame
	r.policyReplaySources = true // Keep checked source aliases instead of view bridge names.
	names, err := r.initialRuleRangeTable(ctx, read, project.Frame)
	if err != nil {
		return "", "", err
	}
	r.rule.tables = map[uint32]ruleRangeTable{project.Frame: names}
	r.rule.rootNames = &names
	sql, err = r.ExpressionSQL(ctx, read, v.parts.Syntax.Targets[0], analyze.ViewLiteralPath{Clause: analyze.ViewTargetLiteral})
	return t.rule.event, sql, err
}

func matchReplayPredicate(ctx context.Context, captured, checked *sqltype.NodeTreePayload) error {
	if captured == nil || checked == nil || captured.RecipeKind() != sqltype.NodeTreeRecipeScalar || checked.RecipeKind() != sqltype.NodeTreeRecipeScalar {
		return fmt.Errorf("stuntgres: invalid contextual node-tree replay shape")
	}
	a, err := captured.AppendPayload(ctx, nil)
	if err != nil {
		return err
	}
	b, err := checked.AppendPayload(ctx, nil)
	if err != nil {
		return err
	}
	if !bytes.Equal(a, b) {
		return fmt.Errorf("stuntgres: contextual node-tree replay does not match the checked predicate")
	}
	return ctx.Err()
}

// ReplayPolicyCarrier seals only the frozen presentation of the checked
// private predicate. The independently imported release root remains the
// enclosing datum's authority, never the binding used to verify display.
func ReplayPolicyCarrier(ctx context.Context, read catalog.Read, relation *catalog.Relation, policy *Policy, root *sqltype.NodeTreePayload) (sqltype.StructuralTree, error) {
	if relation == nil || read.Get(relation.Address()) != relation || policy == nil || policy.presentation == nil {
		return nil, fmt.Errorf("stuntgres: invalid replay policy owner")
	}
	if err := policy.Validate(read, relation); err != nil {
		return nil, err
	}
	carrier := PolicyCarrier{Policy: policy, relation: relation.Address()}
	if err := matchReplayPredicate(ctx, root, carrier.PostgresNodeTree()); err != nil {
		return nil, err
	}
	return carrier, nil
}

// ReplayRewriteQualCarrier retains a checked detached WHERE, not a live rule
// and not a rule action. The caller may only inquire into its presentation.
func ReplayRewriteQualCarrier(ctx context.Context, read catalog.Read, relation *catalog.Relation, event string, condition expr.Expr, view *View, root *sqltype.NodeTreePayload) (sqltype.StructuralTree, error) {
	if relation == nil || read.Get(relation.Address()) != relation || condition == nil || view == nil || event != "UPDATE" && event != "INSERT" && event != "DELETE" {
		return nil, fmt.Errorf("stuntgres: invalid replay rewrite qualification owner")
	}
	if err := matchReplayPredicate(ctx, root, plan.ExpressionNodeTree(condition)); err != nil {
		return nil, err
	}
	return RewriteQualCarrier{relation: relation.Address(), rule: &Rule{event: event, condition: condition, conditionPresentation: view}}, nil
}

// ReplayTreeReowner joins retained row datums to the final private destination
// generation. It shares the incumbent typed scalar/Query relocation, and never
// rebinds or substitutes a current rule or policy for the historical one.
func ReplayTreeReowner(ctx context.Context, view catalog.Read, mapping map[ids.ObjectAddress]ids.ObjectAddress, remap *catalog.RoutineRemap) func(*sqltype.NodeTreePayload, sqltype.StructuralTree) (*sqltype.NodeTreePayload, sqltype.StructuralTree, error) {
	ctx = nonNilContext(ctx)
	address := objectAddressMapper(mapping)
	ref := func(old ids.ObjectRef) ids.ObjectRef {
		return reownExpressionReference(view, view.State(), mapping, false, old)
	}
	policy := remapPolicy{ctx: ctx, read: view, mapping: mapping, ref: ref, typ: remap.Type, collation: remap.Collation, procedure: originalProcedureMapper(ctx, view, mapping, remap.Procedure)}
	mapper := policy.ruleMapper(0, address)
	return func(root *sqltype.NodeTreePayload, contextual sqltype.StructuralTree) (*sqltype.NodeTreePayload, sqltype.StructuralTree, error) {
		next, err := mapper.remapRelease(root)
		if err != nil || contextual == nil {
			return next, nil, err
		}
		var frozen *View
		var owner ids.ObjectAddress
		switch source := contextual.(type) {
		case PolicyCarrier:
			owner, frozen = address(source.relation), source.Policy.presentation
		case RewriteQualCarrier:
			owner, frozen = address(source.relation), source.rule.conditionPresentation
		default:
			return nil, nil, fmt.Errorf("stuntgres: invalid replay predicate presentation")
		}
		if _, ok := view.Relation(owner); !ok || frozen == nil {
			return nil, nil, ids.ErrCatalogReplaced
		}
		frozen, err = policy.frozenViewIn(frozen, mapper)
		if err != nil {
			return nil, nil, err
		}
		project, ok := frozen.parts.Query.Root.(*plan.ProjectNode)
		if !ok || len(project.Expressions) != 1 {
			return nil, nil, fmt.Errorf("stuntgres: invalid remapped replay predicate")
		}
		switch source := contextual.(type) {
		case PolicyCarrier:
			return next, PolicyCarrier{relation: owner, Policy: NewPolicy(source.Policy.syntax, project.Expressions[0], frozen)}, nil
		case RewriteQualCarrier:
			return next, RewriteQualCarrier{relation: owner, rule: &Rule{event: source.rule.event, condition: project.Expressions[0], conditionPresentation: frozen}}, nil
		}
		return nil, nil, fmt.Errorf("stuntgres: invalid replay predicate presentation")
	}
}

// ReplayPredicateRecord captures the authenticated relation association apart
// from the exact tree's own ordered identity slots.
func ReplayPredicateRecord(read catalog.Read, owner ids.ObjectAddress, event, source string) (*typedef.DomainReplayPredicate, error) {
	ref, err := typedef.CaptureDomainReplayRelation(read, owner)
	if err != nil {
		return nil, err
	}
	return &typedef.DomainReplayPredicate{Relation: ref, Event: event, Expression: source}, nil
}
