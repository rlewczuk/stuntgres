package core

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/proc"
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
	// Every nested route ends here. This checks only a command that its route
	// did not admit before event triggers and locks.
	if scope.invocation.depth != 0 {
		if err := scope.utilityEligibility(stmt); err != nil {
			return Result{}, err
		}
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
		// A nested DO after COMMIT closes the SET TRANSACTION window too.
		if err := scope.snapshotPhase(stmt); err != nil {
			return Result{}, err
		}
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
	expected := scope.Expected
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
	reconciled, err := e.reconcilePreparedAnalysisLocked(scope, auth, stmt, expected, foldPlanning)
	if err != nil {
		return boundDataStatement{}, err
	}
	if scope.Expected != nil {
		expected = &reconciled.candidate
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
	caller := callerPreparedConstants{
		sequences: b.Prepared.SequenceConstants,
		regtypes:  b.Prepared.RegtypeConstants,
	}
	auth, err = e.attachViewWriteTargetsRelock(scope, stmt, &b, auth)
	if err != nil {
		return boundDataStatement{}, err
	}
	if err := e.applyBindingResolversLocked(scope, auth, stmt, &b); err != nil {
		return boundDataStatement{}, err
	}
	auth, err = e.acceptPreparedAnalysisLocked(scope, ctx, auth, stmt, b, scope.Expected, reconciled.candidate, reconciled, caller)
	if err != nil {
		return boundDataStatement{}, err
	}
	canonical, auth, err := e.importDataParametersRelock(scope, stmt, ctx, b, auth, count, importFrame)
	if err != nil {
		return boundDataStatement{}, err
	}
	publishProtocolBindColumnsLocked(scope, stmt, b, canonical)
	return boundDataStatement{b: b, auth: auth, canonical: canonical, candidate: reconciled.candidate}, nil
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
		if creation.Form == parser.CreateMaterializedView && !creation.NoData {
			// Population is that of REFRESH by the new view's owner: the creator,
			// but in a restricted operation.
			restricted, leave, err := scope.EnterMaintenanceOwner(creationDescriptor.Owner)
			if err != nil {
				return Result{}, err
			}
			defer leave()
			auth = *restricted.RoutineAuthority.(*AuthorizationView)
			evaluation.Input, evaluation.Output = scope.Input, scope.Output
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
