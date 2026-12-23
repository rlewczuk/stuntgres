package core

import (
	"context"
	"fmt"
	"slices"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// BindPseudoRowCondition freezes the same OLD/NEW namespace for live rule or
// trigger DDL and for a private replay presentation. The condition never runs.
func BindPseudoRowCondition(binder *analyze.Binder, auth *AuthorizationView, ns *analyze.RuleNamespace, raw parser.Expr, clause string) (expr.Expr, *parser.Select, analyze.Binding, error) {
	return bindPseudoRowCondition(binder, auth, ns, raw, clause, true)
}

func bindPseudoRowCondition(binder *analyze.Binder, auth *AuthorizationView, ns *analyze.RuleNamespace, raw parser.Expr, clause string, captureAction bool) (expr.Expr, *parser.Select, analyze.Binding, error) {
	raw = parser.CopyExpr(raw) // Binding writes the queries the condition holds.
	binder.Target.RuleNamespace = ns
	binder.Params.NoParameters = true
	binder.Query.Auth = auth
	binder.Clause.AggregateClause = clause
	binder.Query.Frame = 1
	binder.Query.NextQueryFrame = 1
	if clause == "WHERE" {
		binder.PrepareRuleQualification()
	}
	condition, err := binder.Bind(raw, analyze.ExpressionPolicy{Context: analyze.FilterContext})
	if err != nil {
		return condition, nil, analyze.Binding{}, err
	}
	normalized := binder.NormalizeStoredExpression(raw)
	if err := binder.CaptureViewLiterals(normalized, condition, analyze.ViewTargetLiteral, 0); err != nil {
		return condition, nil, analyze.Binding{}, err
	}
	normalized = binder.NormalizeStoredExpression(normalized)
	query := &parser.Select{Targets: []parser.Expr{normalized}}
	b := analyze.Binding{Query: &plan.Query{Root: &plan.ProjectNode{QuerySchema: plan.QuerySchema{{Name: "condition", Usage: condition.ResultUsage()}}, Child: &plan.SingletonNode{}, Expressions: []expr.Expr{condition}, Frame: binder.Query.FrameID(), Syntax: query}}, Dependencies: binder.Dependencies, QuerySources: binder.Query.Sources, Capture: analyze.ViewCapture{Columns: binder.Capture.Columns, Literals: binder.Capture.Literals, CastUsages: binder.Capture.CastUsages, Composites: binder.Capture.Composites, Collations: binder.Capture.Collations, Namespaces: binder.Capture.Namespaces}, Prepared: analyze.PreparedCaptures{SequenceConstants: binder.Prepared.SequenceConstants, RegtypeConstants: binder.Prepared.RegtypeConstants}}
	b.Capture.RoutineRefs = binder.Capture.RoutineRefs
	b.Capture.OperatorRefs = binder.Capture.OperatorRefs
	if clause == "WHERE" && captureAction {
		b.Rule.QualificationUses = binder.RuleQualificationUses()
		b.ReleaseTree, err = binder.CaptureRuleNothing(condition)
		if err != nil {
			return condition, nil, analyze.Binding{}, err
		}
	}
	for i := range b.QuerySources {
		b.QuerySources[i].FrozenAttributes = slices.Clone(b.QuerySources[i].Relation.Attributes)
	}
	return condition, query, b, nil
}

// BindReplayTreePredicate restores only the frozen presentation of a detached
// historical definition. The caller holds Engine.mu and has resolved the
// authenticated relation in the private candidate. It does not publish a rule,
// call a provider, evaluate a predicate, or confer runtime execution authority.
func BindReplayTreePredicate(ctx context.Context, e *Engine, op *session.Operation, auth AuthorizationView, input sqltype.InputEnvironment, owner string, relation *catalog.Relation, event string, raw parser.Expr, root *sqltype.NodeTreePayload) (sqltype.StructuralTree, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if auth.Catalog.CatalogOwner() != &e.Catalog.Owner || relation == nil || auth.Catalog.Get(relation.Address()) != relation {
		return nil, ids.ErrCatalogReplaced
	}
	host := &statisticsSnapshotBindingHost{BindingHost: e.AnalysisHost(op), context: ctx, auth: auth}
	// Domain execution is not a presentation capability, including while
	// checking an expression supplied by an untrusted replay record.
	input.DomainChecks = nil
	binder := analyze.NewBinder(ctx, host, input, analyze.Expected{})
	switch owner {
	case typedef.ReplayTreePolicy:
		policy, err := bindRetainedPredicate(binder, auth, relation, raw, "POLICY", "policy expressions")
		if err != nil {
			return nil, err
		}
		return stored.ReplayPolicyCarrier(ctx, auth.Catalog, relation, policy, root)
	case typedef.ReplayTreeRewriteQual:
		ref := auth.Catalog.Domain().Ref(auth.Catalog.Epoch(), relation.Address())
		ns := &analyze.RuleNamespace{Relation: relation, Ref: ref, Event: event}
		condition, query, binding, err := bindPseudoRowCondition(binder, &auth, ns, raw, "WHERE", false)
		if err != nil {
			return nil, err
		}
		frozen, err := stored.FreezeQueryPresentation(auth.Catalog, CatalogSourceTemporaryOwner(auth), query, binding, false, false, 0, "", false)
		if err != nil {
			return nil, err
		}
		return stored.ReplayRewriteQualCarrier(ctx, auth.Catalog, relation, event, condition, frozen, root)
	}
	return nil, fmt.Errorf("stuntgres: invalid contextual node-tree replay owner")
}
