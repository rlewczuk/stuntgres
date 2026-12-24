package core

import (
	"context"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/sequence"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// preparedAnalysisReconciliation is the outcome of reconciling a statement's
// prepared analysis before description: the recomputed candidate description,
// whether its sequence captures remain valid, whether reanalysis/replan is
// required, and the fold planning prepared for this attempt.
type preparedAnalysisReconciliation struct {
	candidate    Description
	valid        bool
	replan       bool
	foldPlanning *FoldPublish
}

// callerPreparedConstants captures the raw caller's sequence and regtype
// constants before attachViewWriteTargetsRelock may attach stored recipes.
// Rewrite metadata must not become caller-owned native lifetime provenance.
type callerPreparedConstants struct {
	sequences []sequence.Constant
	regtypes  []analyze.RegtypeConstant
}

// reconcilePreparedAnalysisLocked validates a prepared statement's current
// analysis against the catalog, retires stale sequence and regtype captures
// and computes the candidate description passed to describeScoped. The caller
// holds Engine.Mu on entry and on return; the function never releases it.
func (e *Engine) reconcilePreparedAnalysisLocked(
	scope *StatementScope,
	auth AuthorizationView,
	stmt parser.Statement,
	expected *Description,
	foldPlanning *FoldPublish,
) (preparedAnalysisReconciliation, error) {
	op := scope.Op
	result := preparedAnalysisReconciliation{valid: true, foldPlanning: foldPlanning}
	var rebindTypes map[analyze.PreparedTypeKey]analyze.TypeOccurrence
	var rebindTemporals []analyze.TemporalConstant
	installedScalarAuthorityRebind := false
	portal := scope.protocolOrZero().execute
	acceptedPortal := portal != nil && expected == &portal.Entry.Description && portal.Folds != nil
	replan := !acceptedPortal &&
		(scope.prepared.invalid || expected != nil && expected.PlanOwner == op.Session.SessionToken && expected.PlanGeneration != op.Session.DiscardPlansGeneration)
	if expected != nil && expected.Analysis != nil {
		path, er := e.sequenceEnvironmentLocked(auth)
		if er != nil {
			return preparedAnalysisReconciliation{}, er
		}
		// Evolution during a wait can invalidate captures, but admission has
		// already fixed this attempt's identities. Never resolve them again.
		current := acceptedPortal || expected.Analysis.Valid(auth.Catalog, e.preparedEnvironmentAtPathLocked(auth, path, scope.RowSecurity))
		if !current && !scope.prepared.invalid {
			scope.prepared.changedDuringAdmission = true
		}
		replan = replan || !current
		installedScalarAuthorityRebind = replan && e.preparedInstalledScalarAuthorityRebindLocked(auth, expected, path)
		rebindTemporals = e.preparedInstalledScalarLiteralTemporalsLocked(auth, expected, path)
		if replan {
			rebindTemporals = e.retirePreparedInstalledScalarLiteralTemporalsLocked(auth, expected, path, rebindTemporals)
		}
	}
	if expected != nil {
		if replan {
			rebindTypes = expected.RetireAnalysisTypeCastsForRebind(installedScalarAuthorityRebind)
		}
		valid, err := e.sequenceAnalysisValidLocked(auth, expected.Sequences)
		if err != nil {
			return preparedAnalysisReconciliation{}, err
		}
		candidate := *expected
		if rebindTemporals != nil {
			candidate.Temporals = rebindTemporals
		}
		if replan {
			candidate.Types = rebindTypes
		}
		candidate.FoldPlanning = foldPlanning
		if !valid {
			candidate.Sequences = nil
		}
		regtypeValid, er := e.regtypeAnalysisValidLocked(auth, expected.Regtypes)
		if er != nil {
			return preparedAnalysisReconciliation{}, er
		}
		if !regtypeValid || replan {
			projection, er := e.regtypeReanalysisLocked(auth, expected)
			if er != nil {
				return preparedAnalysisReconciliation{}, er
			}
			// Genuine alias invalidation remains sticky, but an unrelated
			// replan must not mutate a valid group's publication state.
			if !regtypeValid && expected.Regtypes != nil {
				expected.Regtypes.Invalidate()
			}
			candidate.Regtypes = projection
			valid = false
		}
		if replan {
			candidate.RefreshTemporals = true
			candidate.Sequences = nil
			valid = false
		}
		result.candidate = candidate
		result.valid = valid
	}
	result.replan = replan
	return result, nil
}

// applyBindingResolversLocked copies the analyzed resolver values into the
// statement input, captures formal parameter inputs, validates query sources
// and normalizes rule CTEs. The caller holds Engine.Mu on entry and on return;
// the function never releases it. Rule-CTE normalization mutates b.
func (e *Engine) applyBindingResolversLocked(
	scope *StatementScope,
	auth AuthorizationView,
	stmt parser.Statement,
	b *analyze.Binding,
) error {
	if b.Resolvers.Regclass != nil {
		scope.Input.Regclass = b.Resolvers.Regclass
	}
	if b.Resolvers.Regtype != nil {
		scope.Input.Regtype = b.Resolvers.Regtype
	}
	if b.Resolvers.Regrole != nil {
		scope.Input.Regrole = b.Resolvers.Regrole
	}
	if b.Resolvers.Operator != nil {
		scope.Input.Operator = b.Resolvers.Operator
	}
	if b.Resolvers.Regproc != nil {
		scope.Input.Regproc = b.Resolvers.Regproc
	}
	if b.Resolvers.Regcollation != nil {
		scope.Input.Regcollation = b.Resolvers.Regcollation
	}
	if b.Resolvers.Regnamespace != nil {
		scope.Input.Regnamespace = b.Resolvers.Regnamespace
	}
	if b.Resolvers.RegTS != nil {
		scope.Input.RegTS = b.Resolvers.RegTS
	}
	if b.Resolvers.ACLItem != nil {
		scope.Input.ACLItem = b.Resolvers.ACLItem
	}
	if b.Resolvers.FTS != nil {
		scope.Input.FTS = b.Resolvers.FTS
	}
	if b.Resolvers.TypeDiagnosticName != nil {
		scope.Input.TypeDiagnosticName = b.Resolvers.TypeDiagnosticName
	}
	scope.Input.EnumMemberSafe = b.Resolvers.EnumMemberSafe
	if err := scope.captureFormalInputLocked(auth, b.Parameters.Types); err != nil {
		return err
	}
	if err := scope.ValidateQuerySources(b.QuerySources); err != nil {
		return err
	}
	return view.NormalizeRuleCTEsLocked(&e.Catalog.Owner, auth, stmt, b)
}

// acceptPreparedAnalysisLocked validates the described statement against the
// prepared signature, pins and accepts its sequence/regtype analysis, and
// completes fold-planning environment capture. The caller holds Engine.Mu on
// entry and on return; the function never releases it.
func (e *Engine) acceptPreparedAnalysisLocked(
	scope *StatementScope,
	ctx context.Context,
	auth AuthorizationView,
	stmt parser.Statement,
	b analyze.Binding,
	expected *Description,
	candidate Description,
	reconciled preparedAnalysisReconciliation,
	caller callerPreparedConstants,
) (AuthorizationView, error) {
	op := scope.Op
	if expected != nil {
		var results []catalog.Column
		if _, call := stmt.(*parser.Call); call {
			results = analyze.RoutineCallSchema(b)
		}
		if b.Query != nil && !b.CommandQuery {
			results = b.Query.Root.Schema()
		}
		if b.Returning != nil {
			results = b.Returning.Schema
		}
		if scope.sqlRoutineDemandOrZero().definition != nil {
			// The caller freezes the declared scalar output. A SQL body's raw
			// output may change through a valid assignment conversion on reanalysis.
			results = expected.Results
		}
		if scope.explainWrapper(stmt) {
			results = e.explainSchemaLocked(scope.explain.options.Format)
		}
		if err := CheckStatementSignature(
			*expected,
			Description{Parameters: b.Parameters, Results: results, CatalogOwner: auth.Catalog.CatalogOwner(), CatalogEpoch: auth.Catalog.Epoch()},
		); err != nil {
			return AuthorizationView{}, err
		}
		if err := sequence.PinReplacement(auth.Catalog.Epoch(), auth.Session.SessionToken, expected.Sequences, caller.sequences); err != nil {
			return AuthorizationView{}, err
		}
		if !reconciled.valid || expected.Regtypes != nil && candidate.Regtypes == nil {
			analysis, er := e.sequenceAnalysisLocked(auth, caller.sequences)
			if er != nil {
				return AuthorizationView{}, er
			}
			regtypes, er := e.regtypeAnalysisLocked(auth, caller.regtypes)
			if er != nil {
				return AuthorizationView{}, er
			}
			var prepared *Analysis
			preparable := false
			if reconciled.replan {
				preparable = session.StatementTraits(stmt).PreparableBody
				if preparable {
					prepared, er = e.preparedAnalysisLocked(scope, auth, b)
					if er != nil {
						return AuthorizationView{}, er
					}
				}
			}
			var refreshed *Description
			if reconciled.replan {
				next := Description{
					Temporals:      b.Prepared.Temporals,
					Types:          b.Prepared.Types,
					Analysis:       expected.Analysis,
					PlanGeneration: op.Session.DiscardPlansGeneration,
				}
				if preparable {
					next.Analysis = prepared
				}
				refreshed = &next
			}
			if er := expected.AcceptAnalysis(ctx, analysis, regtypes, refreshed); er != nil {
				return AuthorizationView{}, er
			}
		}
	}
	if reconciled.foldPlanning != nil {
		// All admission/analysis fences have now accepted this exact root.
		// Keep its next-use analysis environment separate from the environment
		// that must remain unchanged during unlocked fold planning.
		var err error
		reconciled.foldPlanning.Environment.Path, err = e.sequenceEnvironmentLocked(auth)
		if err != nil {
			return AuthorizationView{}, err
		}
		reconciled.foldPlanning.Environment.Namespace = auth.Catalog.State().NamespaceGeneration()
		if reconciled.foldPlanning.Portal {
			reconciled.foldPlanning.Environment.Private = auth.Session.Transactions.Journal().OverlayIdentity()
		}
	}
	return auth, nil
}

// publishProtocolBindColumnsLocked assigns the canonical parameter values and
// result columns to the protocol portal's Bind result. The caller holds
// Engine.Mu on entry and on return; the function never releases it.
func publishProtocolBindColumnsLocked(
	scope *StatementScope,
	stmt parser.Statement,
	b analyze.Binding,
	canonical []sqltype.Value,
) {
	if p := scope.protocolOrZero().bind; p != nil && scope.explain == nil {
		p.values = canonical
		if _, call := stmt.(*parser.Call); call {
			p.columns = analyze.RoutineCallSchema(b)
		}
		if b.Returning != nil {
			p.columns = b.Returning.Schema
		}
		if b.Query != nil && !b.CommandQuery {
			p.columns = b.Query.Root.Schema()
		}
	}
}
