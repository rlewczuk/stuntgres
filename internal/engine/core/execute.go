package core

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/engine/sequence"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"

	"stuntgres/internal/sqlstate"
)

func (e *Engine) executeStatement(scope *StatementScope, stmt parser.Statement, count int, importFrame FrameImporter) (result Result, failure error) {
	op := scope.Op
	if err := e.validateOperation(op); err != nil {
		return Result{}, err
	}
	if err := scope.beginUtilityStatementStats(stmt); err != nil {
		return Result{}, err
	}
	defer func() { scope.statementStatsReturned(&result, failure) }()
	defer func() { scope.autoExp.autoExplainReturned(&result, failure) }()
	previousAutoStatement := scope.autoExp.statement
	scope.autoExp.statement = stmt
	defer func() { scope.autoExp.statement = previousAutoStatement }()
	if statementStatsUtilityStatement(stmt) {
		previous := scope.stmtStats.utilityBody
		scope.stmtStats.utilityBody = true
		defer func() {
			// A directly contained executor terminates inside this utility;
			// a retained cursor has transferred its frame and ends elsewhere.
			if frame := scope.stmtStats.frame; frame != nil && !frame.utility {
				scope.captureStatementStatsTerminal(frame)
			}
			scope.stmtStats.utilityBody = previous
		}()
	}
	if _, ok := stmt.(*parser.AlterSystem); ok {
		return scope.executeAlterSystem()
	}
	if err := scope.parallelExecutionEligibility(stmt); err != nil {
		return Result{}, err
	}
	if err := restrictedStatement(op, stmt); err != nil {
		return Result{}, err
	}
	if op.Restricted != nil || scope.invocation.depth != 0 {
		store := op.EffectiveSettings()
		store.Mu.Lock()
		scope.PlannerMethods = store.PlannerMethodsLocked()
		store.Mu.Unlock()
		if err := scope.refreshRestrictedPresentation(); err != nil {
			return Result{}, err
		}
	}
	CaptureEnumOperationSafety(op, &scope.Input)
	scope.Input.LockedDomainInput, scope.Input.DomainChecks = scope, scope
	if !op.CommandAdmission {
		op.SnapshotNoticeThreshold()
	}
	ctx := scope.executionContext()
	switch stmt.(type) {
	case *parser.SetConstraints:
		return scope.executeSetConstraints(stmt.(*parser.SetConstraints), count)
	case *parser.Explain:
		return e.executeExplain(scope, stmt.(*parser.Explain), count, importFrame)
	case *parser.LockTable:
		// AcquireRelation already performed the actual relation-lock admission,
		// including nested routine commands. Only completion belongs here.
		return Result{}, op.Context().Err()
	case *parser.Listen, *parser.Unlisten, *parser.Notify:
		return scope.executeNotification(stmt, count)
	case *parser.Truncate:
		return Result{}, scope.stageTruncate()
	case *parser.Discard:
		return scope.executeDiscard(stmt.(*parser.Discard), count)
	case *parser.PrepareSQL:
		return scope.executePrepareSQL(stmt.(*parser.PrepareSQL), count)
	case *parser.DeallocateSQL:
		return scope.executeDeallocateSQL(stmt.(*parser.DeallocateSQL), count)
	case *parser.FetchCursor:
		return scope.executeFetchCursor(stmt.(*parser.FetchCursor), count)
	case *parser.CloseCursor:
		return scope.executeCloseCursor(stmt.(*parser.CloseCursor), count)
	case *parser.Do:
		return e.executeDO(scope, stmt.(*parser.Do), count)
	case *parser.DeclareCursor:
		declaration := stmt.(*parser.DeclareCursor)
		// A modifying WITH is an analysis error, before cursor installation
		// checks. Ordinary declarations keep their existing execution order.
		if !parser.HasModifyingCTE(declaration.Query) {
			if !scope.Owner.InTransactionBlock() && !declaration.Hold {
				return Result{}, sqlstate.New("25P01", "DECLARE CURSOR can only be used in transaction blocks")
			}
			name := declaration.Name.Text
			if PayloadOf(op.Session).Cursors.Entries[name] != nil || protocolPortalExists(op.Session, name) {
				return Result{}, sqlstate.New("42P03", fmt.Sprintf("cursor %q already exists", name))
			}
		}
	case *parser.TransactionCharacteristics:
		return scope.executeCharacteristics(stmt.(*parser.TransactionCharacteristics), count)
	case *parser.Set, *parser.Show, *parser.Reset:
		result, err := e.executeSetting(ctx, op, stmt, count, !scope.Owner.InTransactionBlock())
		if err == nil {
			scope.CompleteUtility()
		}
		return result, err
	default:
		if result, handled, err := e.Statements.Execute(scope, stmt, count); handled {
			return result, err
		}
	}
	return e.executeDataStatement(scope, stmt, count, importFrame)
}

// Utilities that execute an admitted child reuse the canonical binding, typed
// input and dispatch boundary without opening another statement or transaction.
func (e *Engine) executeDataStatement(scope *StatementScope, stmt parser.Statement, count int, importFrame FrameImporter) (Result, error) {
	ctx := scope.executionContext()
	e.Mu.Lock()
	auth, err := e.admitDataStatementLocked(scope, ctx, stmt)
	if err != nil {
		e.Mu.Unlock()
		return Result{}, err
	}
	if result, handled, err := e.Statements.ExecuteLocked(scope, auth, stmt, count); handled {
		return result, err
	}
	bound, err := e.bindDataStatementRelock(scope, ctx, stmt, count, importFrame, auth)
	if err != nil {
		e.Mu.Unlock()
		return Result{}, err
	}
	if relation := view.BindingRuleRelation(bound.b); relation != nil && len(stored.RulesOf(relation)) != 0 {
		return e.executeRuleProgramAndUnlock(scope, stmt, bound.b, bound.auth, bound.canonical, bound.candidate)
	}
	return e.executeBoundAndUnlock(scope, stmt, bound.b, bound.auth, bound.canonical, bound.candidate)
}

// boundDataStatement is a data statement after binding and parameter import:
// what the rule and bound executors consume.
type boundDataStatement struct {
	b         analyze.Binding
	auth      AuthorizationView
	canonical []sqltype.Value
	candidate Description
}

// admitDataStatementLocked refreshes the statement's relation grants and
// captures its authorization and identity.
func (e *Engine) admitDataStatementLocked(scope *StatementScope, ctx context.Context, stmt parser.Statement) (AuthorizationView, error) {
	op := scope.Op
	if err := scope.RefreshRelationGrantsLocked(); err != nil {
		return AuthorizationView{}, err
	}
	if err := ctx.Err(); err != nil {
		return AuthorizationView{}, err
	}
	auth, err := scope.statementAuthorizationLocked(stmt)
	if err != nil {
		return AuthorizationView{}, err
	}
	scope.RoutineAuth = auth
	// Trusted Restore insertion elevates permissions, not session identity.
	// Defaults and CHECK providers must observe the actual owner directive.
	identityAuth := auth
	if _, inserting := stmt.(*parser.Insert); inserting && OperationReplayOrZero(op).Ambient.InsertAuthority {
		identityAuth, err = e.AuthorizationLocked(op)
		if err != nil {
			return AuthorizationView{}, err
		}
	}
	if err := scope.CaptureIdentityLocked(identityAuth); err != nil {
		return AuthorizationView{}, err
	}
	if err := captureEnumOperationInput(auth, &scope.Input); err != nil {
		return AuthorizationView{}, err
	}
	return auth, nil
}

// bindDataStatementRelock binds the statement, accepts its prepared analysis
// and imports its parameters. It releases Engine.Mu while it waits for a
// view-write target and while parameters are imported.
func (e *Engine) bindDataStatementRelock(
	scope *StatementScope,
	ctx context.Context,
	stmt parser.Statement,
	count int,
	importFrame FrameImporter,
	auth AuthorizationView,
) (boundDataStatement, error) {
	op := scope.Op
	expected := scope.Expected
	var candidate Description
	foldDescription := scope.Expected
	if scope.explainWrapper(stmt) {
		// The wrapper's retained fold owner has no child publication rights.
		// Child preflight remains activation-local, just as for direct execution.
		foldDescription = nil
	}
	foldPlanning, err := e.prepareFoldAttemptLocked(scope, stmt, auth, foldDescription)
	if err != nil {
		return boundDataStatement{}, err
	}
	valid := true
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
			return boundDataStatement{}, er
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
		valid, err = e.sequenceAnalysisValidLocked(auth, expected.Sequences)
		if err != nil {
			return boundDataStatement{}, err
		}
		candidate = *expected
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
			return boundDataStatement{}, er
		}
		if !regtypeValid || replan {
			projection, er := e.regtypeReanalysisLocked(auth, expected)
			if er != nil {
				return boundDataStatement{}, er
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
		expected = &candidate
	}
	b, err := e.describeScoped(scope, stmt, auth, expected)
	if err != nil {
		if r := scope.sqlRoutineDemandOrZero(); r.lexical != nil && r.lexical.Program.Invocation != proc.OrdinaryInvocation {
			return boundDataStatement{}, &proc.PLExpressionBindingError{Err: err}
		}
		return boundDataStatement{}, err
	}
	statsStatement := stmt
	if scope.explainWrapper(stmt) {
		statsStatement = scope.explain.wrapper
	}
	if err := scope.beginBoundStatementStatsLocked(statsStatement, &b, uint32(auth.State.CurrentUser.ID())); err != nil {
		return boundDataStatement{}, err
	}
	if r := scope.sqlRoutine; r != nil && r.terminal {
		r.resultPlan, err = ValidateSQLRoutineTerminal(stmt, b, r.result, auth, r.definition)
		if err != nil {
			return boundDataStatement{}, &sqlRoutineTerminalError{err: err, definition: r.definition, simple: sqlRoutineSimpleTerminal(stmt, b)}
		}
	}
	// Preserve the raw caller's capture group before attaching stored recipes.
	// Rewrite metadata must not become caller-owned native lifetime provenance.
	callerSequences, callerRegtypes := b.Prepared.SequenceConstants, b.Prepared.RegtypeConstants
	auth, err = e.attachViewWriteTargetsRelock(scope, stmt, &b, auth)
	if err != nil {
		return boundDataStatement{}, err
	}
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
		return boundDataStatement{}, err
	}
	if err := scope.ValidateQuerySources(b.QuerySources); err != nil {
		return boundDataStatement{}, err
	}
	if err := view.NormalizeRuleCTEsLocked(&e.Catalog.Owner, auth, stmt, &b); err != nil {
		return boundDataStatement{}, err
	}
	if scope.Expected != nil {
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
			results = scope.Expected.Results
		}
		if scope.explainWrapper(stmt) {
			results = e.explainSchemaLocked(scope.explain.options.Format)
		}
		if err := CheckStatementSignature(
			*scope.Expected,
			Description{Parameters: b.Parameters, Results: results, CatalogOwner: auth.Catalog.CatalogOwner(), CatalogEpoch: auth.Catalog.Epoch()},
		); err != nil {
			return boundDataStatement{}, err
		}
		if err = sequence.PinReplacement(auth.Catalog.Epoch(), auth.Session.SessionToken, scope.Expected.Sequences, callerSequences); err != nil {
			return boundDataStatement{}, err
		}
		if !valid || scope.Expected.Regtypes != nil && candidate.Regtypes == nil {
			analysis, er := e.sequenceAnalysisLocked(auth, callerSequences)
			if er != nil {
				return boundDataStatement{}, er
			}
			regtypes, er := e.regtypeAnalysisLocked(auth, callerRegtypes)
			if er != nil {
				return boundDataStatement{}, er
			}
			var prepared *Analysis
			preparable := false
			if replan {
				preparable = session.StatementTraits(stmt).PreparableBody
				if preparable {
					prepared, er = e.preparedAnalysisLocked(scope, auth, b)
					if er != nil {
						return boundDataStatement{}, er
					}
				}
			}
			var refreshed *Description
			if replan {
				next := Description{
					Temporals:      b.Prepared.Temporals,
					Types:          b.Prepared.Types,
					Analysis:       scope.Expected.Analysis,
					PlanGeneration: op.Session.DiscardPlansGeneration,
				}
				if preparable {
					next.Analysis = prepared
				}
				refreshed = &next
			}
			if er := scope.Expected.AcceptAnalysis(ctx, analysis, regtypes, refreshed); er != nil {
				return boundDataStatement{}, er
			}
		}
	}
	if foldPlanning != nil {
		// All admission/analysis fences have now accepted this exact root.
		// Keep its next-use analysis environment separate from the environment
		// that must remain unchanged during unlocked fold planning.
		foldPlanning.Environment.Path, err = e.sequenceEnvironmentLocked(auth)
		if err != nil {
			return boundDataStatement{}, err
		}
		foldPlanning.Environment.Namespace = auth.Catalog.State().NamespaceGeneration()
		if foldPlanning.Portal {
			foldPlanning.Environment.Private = auth.Session.Transactions.Catalog
		}
	}
	canonical, auth, err := e.importDataParametersRelock(scope, stmt, ctx, b, auth, count, importFrame)
	if err != nil {
		return boundDataStatement{}, err
	}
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
	if b.Insert.Conflict != nil && b.Insert.Conflict.Update != nil {
		if boundary := partition.WriteExtensionBoundary(auth.Catalog, stmt, view.PhysicalBinding(b).Relation, false); boundary != nil {
			// Hierarchies have no conflict-update executor. Complete analysis
			// and target/source authority before rejecting that capability,
			// without demanding arbiters, defaults or routed row effects.
			if err := analyze.CheckBinding(auth, b, stmt); err != nil {
				return boundDataStatement{}, err
			}
			read := partition.CaptureCatalog(auth.Catalog, scope.PartitionRelations, scope.PendingDetachSnapshot())
			if err := CheckPublicationAdmission(read, view.PhysicalBinding(b).Relation, stmt); err != nil {
				return boundDataStatement{}, err
			}
			return boundDataStatement{}, boundary
		}
	}
	return boundDataStatement{b: b, auth: auth, canonical: canonical, candidate: candidate}, nil
}

// attachViewWriteTargetsRelock waits for the admitted view-write target,
// reauthorizes the statement, assigns its storage and attaches its sources,
// then attaches any CTE view-write targets. The caller holds Engine.Mu on
// entry and on every return; the function releases it while it resolves the
// target and while that target wait runs. It returns the authority refreshed
// after the wait, and attaches CTE targets even when the statement itself has
// no view write.
func (e *Engine) attachViewWriteTargetsRelock(
	scope *StatementScope,
	stmt parser.Statement,
	b *analyze.Binding,
	auth AuthorizationView,
) (AuthorizationView, error) {
	var err error
	if b.ViewWrite != nil {
		e.Mu.Unlock()
		w := view.ViewWriteOf(b.ViewWrite)
		if w.Instead || w.BaseRelation.RelationKind != catalog.ViewRelation {
			if err := scope.acquireViewWriteTarget(w); err != nil {
				e.Mu.Lock()
				return AuthorizationView{}, err
			}
		}
		e.Mu.Lock()
		auth, err = scope.statementAuthorizationLocked(stmt)
		if err != nil {
			return AuthorizationView{}, err
		}
		scope.RoutineAuth = auth
		if err := scope.ValidateAdmissionNamesLocked(auth); err != nil {
			return AuthorizationView{}, err
		}
		b.Storage = scope.LockedStorage
		if err := e.attachViewWriteSourcesLocked(scope, b); err != nil {
			return AuthorizationView{}, err
		}
	}
	if err := e.attachCTEViewTargetsRelock(scope, b, true); err != nil {
		return AuthorizationView{}, err
	}
	return auth, nil
}

// importDataParametersRelock validates the formal argument count, initializes
// the statement's domain input state, and imports the canonical parameter frame.
// The caller holds Engine.Mu on entry and on every return; the function releases
// it only while it activates the statement runtime and the importer completes
// parameter inputs. An extended-protocol Bind imports even with zero arguments,
// so a nil importer is an error whenever the portal's Bind exists. It returns
// the canonical frame and the authority refreshed after the unlocked import.
func (e *Engine) importDataParametersRelock(
	scope *StatementScope,
	stmt parser.Statement,
	ctx context.Context,
	b analyze.Binding,
	auth AuthorizationView,
	count int,
	importFrame FrameImporter,
) ([]sqltype.Value, AuthorizationView, error) {
	if count != b.Parameters.Count {
		return nil, AuthorizationView{}, fmt.Errorf("stuntgres: got %d arguments, want %d", count, b.Parameters.Count)
	}
	canonical := make([]sqltype.Value, count)
	evaluation := exec.Context{
		EvalStatement: exec.EvalStatement{Context: ctx, Parameters: canonical, Host: HostOf(scope), Catalog: auth.Catalog, Input: scope.Input, Output: scope.Output},
	}
	scope.Domains.InputCatalog = auth.Catalog
	scope.RoutineAuth = auth
	scope.RoutineDependencies = b.Dependencies
	for _, usage := range b.Parameters.Types {
		if sqltype.ContainsDomainConstraints(usage.Type) {
			evaluation.Input.DomainChecks = &evaluation
			break
		}
	}
	if count != 0 || scope.protocolOrZero().bind != nil {
		if importFrame == nil {
			return nil, AuthorizationView{}, fmt.Errorf("stuntgres: missing parameter importer")
		}
		// Complete each parameter/member input before decoding the next one.
		// CHECK recipes use this captured authority and run without Engine.mu.
		captured := auth.Catalog
		e.Mu.Unlock()
		runtimeContext := scope.ActivateRuntime(ctx)
		evaluation.Context = runtimeContext
		err := importFrame(runtimeContext, b.Parameters, canonical, evaluation.FunctionInput())
		evaluation.Context = ctx
		e.Mu.Lock()
		if err != nil {
			return nil, AuthorizationView{}, err
		}
		if err = scope.ValidateLockedRelation(); err != nil {
			return nil, AuthorizationView{}, err
		}
		auth, err = scope.statementAuthorizationLocked(stmt)
		if err != nil {
			return nil, AuthorizationView{}, err
		}
		scope.RoutineAuth = auth
		if err := typedef.ValidateCapturedInputBinding(captured, auth.Catalog, b.Dependencies); err != nil {
			return nil, AuthorizationView{}, err
		}
		for i, v := range canonical {
			if v.Type() != b.Parameters.Types[i].Type {
				return nil, AuthorizationView{}, fmt.Errorf("stuntgres: invalid parameter frame")
			}
		}
	}
	return canonical, auth, nil
}

// The caller owns Engine.mu. Every return releases it. Rule programs reuse this
// executor without importing parameters again or opening another statement.
func (e *Engine) executeBoundAndUnlock(
	scope *StatementScope,
	stmt parser.Statement,
	b analyze.Binding,
	auth AuthorizationView,
	canonical []sqltype.Value,
	candidate Description,
) (Result, error) {
	op := scope.Op
	ctx := scope.executionContext()
	evaluation := exec.Context{
		EvalStatement: exec.EvalStatement{Context: ctx, Parameters: canonical, Host: HostOf(scope), Catalog: auth.Catalog, Input: scope.Input, Output: scope.Output},
	}
	if binding := scope.sqlRoutineDemandOrZero().binding; binding != nil {
		evaluation.PlanStaticOperators, evaluation.SpecializeRuleParameters = true, true
		// This binding is the validated frozen SQL-standard action, not newly
		// analyzed source. Retain its original call lifetimes through planning.
		evaluation.RoutineRecipe = true
		evaluation.RoutineChecks = binding.Dependencies
	}
	var err error
	var creationStage *CatalogStage
	var creationDescriptor *catalog.Relation
	if creation, ok := stmt.(*parser.CreateQueryTable); ok {
		// Source names, expressions and types have gone through the canonical
		// binder. Read-only utility execution follows that analysis, but precedes
		// destination construction and every planner/producer demand.
		captured := auth.Catalog
		e.Mu.Unlock()
		if err := scope.readOnlyUtilityEligibility(creation); err != nil {
			return Result{}, err
		}
		e.Mu.Lock()
		if err := e.VisibilityWriteLocked(scope.TxRef); err != nil {
			e.Mu.Unlock()
			return Result{}, err
		}
		auth, err = e.StatementAuthorizationLocked(op, stmt)
		if err == nil {
			err = typedef.ValidateCapturedInputBinding(captured, auth.Catalog, b.Dependencies)
		}
		if err != nil {
			e.Mu.Unlock()
			return Result{}, err
		}
		evaluation.Catalog, scope.RoutineAuth = auth.Catalog, auth
		// CTAS is a utility after canonical analysis/import. NoData and an
		// existing destination skip the internal SELECT planner entirely.
		if scope.protocolOrZero().simple && !scope.protocolOrZero().simpleCreated {
			e.Mu.Unlock()
			if err := scope.beginProtocolSimplePortal(); err != nil {
				return Result{}, err
			}
			e.Mu.Lock()
		}
		var skipped bool
		creationStage, creationDescriptor, skipped, err = e.prepareQueryTableLocked(scope, auth, creation, b)
		if err != nil || skipped {
			e.Mu.Unlock()
			if err == nil {
				return Result{CommandTag: session.QueryCreationUtilityTag(creation.Form)}, nil
			}
			return Result{}, err
		}
		defer e.DiscardCatalogStage(creationStage)
		e.Mu.Unlock()
		if err := scope.acquireCatalogNames(creationStage); err != nil {
			if creation.IfNotExists {
				key := ids.NameKey{ClassID: ids.RelationClassID, Namespace: creationDescriptor.Namespace(), Name: creationDescriptor.Name()}
				skipped, failure := scope.SkipConcurrentRelation(creationStage.Base, key, creation.Name, err)
				if skipped {
					return Result{CommandTag: session.QueryCreationUtilityTag(creation.Form)}, nil
				}
				return Result{}, failure
			}
			return Result{}, err
		}
		e.Mu.Lock()
		if e.Catalog.State.Epoch() != scope.TxRef.Epoch() {
			e.Mu.Unlock()
			return Result{}, ids.ErrCatalogReplaced
		}
		if creation.NoData {
			if err = checkQueryTableOnCommit(creation, creationDescriptor); err != nil {
				e.Mu.Unlock()
				return Result{}, err
			}
			e.Mu.Unlock()
			err = e.publishQueryTable(scope, creationStage)
			return Result{}, err
		}
		if creation.Form == parser.CreateTableAs {
			// CTAS DATA plans closed immutable operators in the existing
			// auxiliary/main preflight before destination semantics or effects.
			// NO DATA and existing-target skips must never enter that planning.
			evaluation.PlanStaticOperators = true
		}
		if creation.Form == parser.CreateMaterializedView {
			OperationReplay(op).MaterializedPopulation = true
			defer func() { OperationReplay(op).MaterializedPopulation = false }()
		}
	}
	// Native has no cost-based custom/generic planner. Parameterized consumers
	// fold into a fresh operation-local group, including stored origins.
	evaluation.FoldCaptures = &exec.FoldCaptureCandidate{}
	if candidate.FoldPlanning != nil {
		evaluation.FoldCaptures = candidate.FoldPlanning.Group
	}
	// Planning-owned physical conversions and CHECK recipe initialization
	// precede executor ACLs, without Engine.mu or a data view. Checked
	// domain truth remains runtime consumer demand, not a folded value.
	return e.executeCTECommandsAndUnlock(scope, stmt, b, auth, canonical, evaluation, creationStage, creationDescriptor)
}
