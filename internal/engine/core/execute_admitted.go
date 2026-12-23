package core

import (
	"context"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core/explain"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
	"time"
)

func (e *Engine) executeAdmittedCommandAndUnlock(
	scope *StatementScope,
	stmt parser.Statement,
	execution *admittedCommand,
	canonical []sqltype.Value,
	creationStage *CatalogStage,
	creationDescriptor *catalog.Relation,
	cteOwner *exec.CTEInvocation,
	cteDefinition *plan.CTEDefinition,
) (result Result, failure error) {
	if execution.authority != nil {
		scope.authority = execution.authority
		scope.authority.Host = HostOf(scope)
	}
	var explained commandExplain // restoration is armed before a plan capture can panic
	defer explained.restoreContexts(scope, execution)
	err := e.beginPreparedExplainRelock(&explained, scope, stmt, execution, canonical, cteOwner, cteDefinition)
	if err != nil {
		e.Mu.Unlock()
		return Result{}, err
	}
	if explained.auto != nil {
		defer func() { explained.finishAutoExplain(stmt, result, failure) }()
	}
	if explained.actualTree != nil {
		defer func() { explained.finishActual(stmt, result, failure) }()
	}
	// Preparation provenance normally ends at this shared executor handoff,
	// including expressions reached from EXCEPTION handlers. Imported-parameter
	// computations reached during preflight record their own execution origin.
	if scope.sqlRoutine != nil {
		scope.sqlRoutine.plPlanning = false
	}
	// PL preparation retains its expression traceback. Once a checked simple
	// scalar enters execution, PostgreSQL's simple-expression route has no SPI
	// query callback; complex query expressions retain that callback. Record
	// this actual boundary only on failure, without changing error identity.
	routine := scope.sqlRoutineDemandOrZero()
	plExpression := routine.lexical != nil && routine.cursor == nil
	simplePL := plExpression &&
		!routine.plArgumentRow &&
		!routine.plExpressionFallback &&
		execution.binding.Query != nil &&
		plan.PLSimpleExpression(execution.binding.Query.Root)
	if scope.sqlRoutine != nil {
		scope.sqlRoutine.plSimpleExpression = simplePL
	}
	defer func() {
		if failure != nil && plExpression {
			failure = &proc.PLExpressionExecutionError{Err: failure, Simple: simplePL}
		}
	}()
	previousRLSCommand := scope.rlsCommand
	scope.rlsCommand = execution
	defer func() { scope.rlsCommand = previousRLSCommand }()
	ctx := scope.executionContext()
	b, auth := view.PhysicalBinding(execution.binding), execution.auth
	scope.installExportDemandFor(&b, stmt)
	switch stmt.(type) {
	case *parser.Insert, *parser.Update, *parser.Delete, *parser.Merge, *parser.Call:
		// RC enters here after target admission without snapshotPhase. Pin
		// this actual command's targets even when ordinary mutation scratch
		// has no Statement (unlike CTE/rule commands).
		previous := scope.snap.targetAdmission
		scope.snap.targetAdmission = session.StatementTraits(stmt).SnapshotTargetAdmission
		err := e.captureStatementSnapshotLocked(scope)
		scope.snap.targetAdmission = previous
		if err != nil {
			e.Mu.Unlock()
			return Result{}, err
		}
	}
	queryRoot := execution.queryRoot
	if scope.protocolOrZero().simple && !scope.protocolOrZero().simpleCreated {
		e.Mu.Unlock()
		if err := scope.beginProtocolSimplePortal(); err != nil {
			return Result{}, err
		}
		e.Mu.Lock()
	}
	if err := e.materializePolicySourcesLocked(scope); err != nil {
		e.Mu.Unlock()
		return Result{}, err
	}
	if b.ViewWrite != nil && view.ViewWriteOf(b.ViewWrite).Instead {
		return e.executeViewTriggerAndUnlock(scope, stmt, execution, canonical)
	}
	if b.Relation != nil && b.Relation.RelationKind == catalog.ForeignRelation {
		switch stmt.(type) {
		case *parser.Insert, *parser.Update, *parser.Delete:
			return e.executeForeignCommandAndUnlock(scope, b, execution, canonical)
		}
	}
	switch s := stmt.(type) {
	case *parser.Call:
		return e.executeCallAndUnlock(scope, execution, b, ctx)
	case *parser.Merge:
		return e.executeMergeAndUnlock(scope, b, auth, canonical, ctx)
	case *parser.Update:
		if analyze.IsPGDatabaseRelation(b.Relation) {
			return e.executePGDatabaseUpdateAndUnlock(scope, execution, b, canonical, ctx)
		}
		return e.executeUpdateAndUnlock(scope, execution, b, auth, canonical, ctx)
	case *parser.Insert:
		return e.executeInsertAndUnlock(scope, execution, canonical)
	case *parser.Delete:
		if analyze.IsPGDatabaseRelation(b.Relation) {
			return e.executePGDatabaseDeleteAndUnlock(scope, execution, b, canonical, ctx)
		}
		return e.executeDeleteAndUnlock(scope, b, auth, canonical)
	case *parser.CreateQueryTable:
		return e.executeQueryTableAndUnlock(scope, s, b, queryRoot, canonical, creationStage, creationDescriptor)
	case *parser.DeclareCursor:
		return e.executeDeclareCursorAndUnlock(scope, s, b, queryRoot, canonical, ctx)
	case *parser.Select:
		return e.executeSelectAndUnlock(scope, s, execution, b, canonical, ctx)
	}
	e.Mu.Unlock()
	return Result{}, sqlstate.New("0A000", "unsupported statement")
}

// executeCallAndUnlock releases Engine.Mu and runs CALL: it evaluates the
// procedure call and returns its output arguments as one row.
func (e *Engine) executeCallAndUnlock(scope *StatementScope, execution *admittedCommand, b analyze.Binding, ctx context.Context) (Result, error) {
	e.Mu.Unlock()
	evaluationContext := scope.ActivateRuntime(ctx)
	evaluation := execution.evaluation
	evaluation.Context = evaluationContext
	value, err := execution.expressions[0][0].Eval(&evaluation)
	if err != nil {
		return Result{}, err
	}
	schema := analyze.RoutineCallSchema(b)
	if len(schema) == 0 {
		return Result{CommandTag: "CALL"}, nil
	}
	if value.IsNull() {
		return Result{}, sqlstate.New("XX000", "procedure returned null record")
	}
	fields := make([]sqltype.Value, len(schema))
	for i := range fields {
		fields[i] = value.CompositeField(i)
	}
	result, err := anonymousResult(schema, [][]sqltype.Value{fields}, 0)
	result.CommandTag = "CALL"
	return result, err
}

// executeMergeAndUnlock captures the sources of MERGE, releases Engine.Mu and
// runs it.
func (e *Engine) executeMergeAndUnlock(
	scope *StatementScope,
	b analyze.Binding,
	auth AuthorizationView,
	canonical []sqltype.Value,
	ctx context.Context,
) (Result, error) {
	target, inputs, schema, err := e.captureMergeSourcesRelock(scope, b, auth, ctx)
	e.Mu.Unlock()
	if err != nil {
		return Result{}, err
	}
	ctx = scope.ActivateRuntime(ctx)
	return executeMerge(ctx, scope, b, target, inputs, canonical, schema)
}

// captureMergeSourcesRelock captures the comment snapshots, the data views,
// the target and the input sources of MERGE and the target's schema name.
func (e *Engine) captureMergeSourcesRelock(
	scope *StatementScope,
	b analyze.Binding,
	auth AuthorizationView,
	ctx context.Context,
) (target, inputs *exec.Source, schema string, err error) {
	err = e.CaptureCheckCommentSnapshotLocked(scope, b.Relation)
	if err == nil && b.Returning != nil {
		err = e.CaptureCommentSnapshotLocked(scope)
	}
	if err != nil {
		return nil, nil, "", err
	}
	collectAuth := auth
	collectAuth.Recapture(scope.inheritanceRead(auth.Catalog))
	refs, err := e.QueryTableRefsLocked(
		collectAuth,
		auth.State.CurrentUser,
		b.QuerySources,
		[]ids.ObjectRef{b.Ref},
		scope.Op.Session.SessionToken,
		plan.RowMark{},
	)
	if err != nil {
		return nil, nil, "", err
	}
	dataView, err := scope.AcquireDataViewsLocked(e, refs)
	if err != nil {
		return nil, nil, "", err
	}
	if scope.RLS.TargetDenied {
		target, err = view.CaptureDeniedQuerySource(dataView, b.Ref)
	} else {
		target, err = exec.CaptureSource(ctx, dataView, b.Ref)
	}
	if err != nil {
		return nil, nil, "", err
	}
	e.initializeTemporarySourceLocked(scope, target)
	e.captureReadSourcesLocked(scope, target)
	inputs, err = e.CaptureQuerySourcesRelock(scope, b.QuerySources, false)
	if err != nil {
		target.Close()
		return nil, nil, "", err
	}
	schema = auth.Catalog.Get(b.Relation.Namespace()).Name()
	return target, inputs, schema, nil
}

// executeUpdateAndUnlock captures the sources of UPDATE, releases Engine.Mu and
// runs it.
func (e *Engine) executeUpdateAndUnlock(
	scope *StatementScope,
	execution *admittedCommand,
	b analyze.Binding,
	auth AuthorizationView,
	canonical []sqltype.Value,
	ctx context.Context,
) (Result, error) {
	source, from, schema, err := e.captureUpdateSourcesRelock(scope, b, auth, ctx)
	e.Mu.Unlock()
	if err != nil {
		return Result{}, err
	}
	ctx = scope.ActivateRuntime(ctx)
	return executeUpdate(ctx, scope, b, source, from, canonical, schema, execution.evaluation.DefaultOccurrence)
}

// captureUpdateSourcesRelock captures the partition insert state, the check and
// comment snapshots, the data views, the target and FROM sources of UPDATE and
// the target's schema name.
func (e *Engine) captureUpdateSourcesRelock(
	scope *StatementScope,
	b analyze.Binding,
	auth AuthorizationView,
	ctx context.Context,
) (source, from *exec.Source, schema string, err error) {
	if err = scope.capturePartitionInsertLocked(auth, b.Relation); err != nil {
		return nil, nil, "", err
	}
	err = e.CaptureCheckCommentSnapshotLocked(scope, b.Relation)
	for _, target := range scope.InheritedTargets {
		if err != nil {
			break
		}
		err = e.CaptureCheckCommentSnapshotLocked(scope, target.Relation)
	}
	if err == nil && b.Returning != nil {
		err = e.CaptureCommentSnapshotLocked(scope)
	}
	if err != nil {
		return nil, nil, "", err
	}
	var view *visibility.View
	if len(b.QuerySources) != 0 || len(scope.InheritedTargets) != 0 || b.Relation.Partition != nil {
		collectAuth := auth
		collectAuth.Recapture(scope.inheritanceRead(auth.Catalog))
		refs, collectErr := e.QueryTableRefsLocked(
			collectAuth,
			auth.State.CurrentUser,
			b.QuerySources,
			scope.Command.TargetRefs(b.Ref, b.Relation),
			scope.Op.Session.SessionToken,
			plan.RowMark{},
		)
		if collectErr != nil {
			return nil, nil, "", collectErr
		}
		view, err = scope.AcquireDataViewsLocked(e, refs)
	} else {
		view, err = scope.acquireDataViewLocked(e, b.Ref)
	}
	if err != nil {
		return nil, nil, "", err
	}
	source, err = scope.Command.CaptureSource(ctx, view, b)
	if err != nil {
		return nil, nil, "", err
	}
	e.captureTargetLookupLocked(scope, &b, view).install(source)
	borrowQueryAuthority(source, scope)
	e.initializeTemporarySourceLocked(scope, source)
	e.captureReadSourcesLocked(scope, source)
	if b.Update.From != nil || b.SubqueryDemand {
		from, err = e.CaptureQuerySourcesRelock(scope, b.QuerySources, false)
		if err != nil {
			source.Close()
			return nil, nil, "", err
		}
	}
	schema = auth.Catalog.Get(b.Relation.Namespace()).Name()
	return source, from, schema, nil
}

// executeDeleteAndUnlock captures the data views, the target's indexes and the
// USING sources of DELETE, releases Engine.Mu and runs it.
func (e *Engine) executeDeleteAndUnlock(scope *StatementScope, b analyze.Binding, auth AuthorizationView, canonical []sqltype.Value) (Result, error) {
	var view *visibility.View
	var viewErr error
	if prepared := scope.rlsCommand.sources; prepared != nil && prepared.topology.State() != nil {
		// The command's source check and policy materialization have already
		// chosen these roots. Recollecting can reopen a pending or newer edge.
		refs := scope.Command.TargetRefs(b.Ref, b.Relation)
		view, viewErr = scope.AcquireDataViewsLocked(e, append(refs, prepared.refs...))
	} else if len(b.QuerySources) != 0 || len(scope.InheritedTargets) != 0 || b.Relation.Partition != nil {
		collectAuth := auth
		collectAuth.Recapture(scope.inheritanceRead(auth.Catalog))
		refs, err := e.QueryTableRefsLocked(
			collectAuth,
			auth.State.CurrentUser,
			b.QuerySources,
			scope.Command.TargetRefs(b.Ref, b.Relation),
			scope.Op.Session.SessionToken,
			plan.RowMark{},
		)
		if err != nil {
			e.Mu.Unlock()
			return Result{}, err
		}
		view, viewErr = scope.AcquireDataViewsLocked(e, refs)
	} else {
		view, viewErr = scope.acquireDataViewLocked(e, b.Ref)
	}
	var lookup targetLookup
	if viewErr == nil {
		// Before the query sources, whose capture may release Engine.Mu.
		lookup = e.captureTargetLookupLocked(scope, &b, view)
	}
	var inputs *exec.Source
	if viewErr == nil && (b.Delete.Using != nil || b.SubqueryDemand) {
		inputs, viewErr = e.CaptureQuerySourcesRelock(scope, b.QuerySources, false)
	} else if viewErr == nil && b.Returning != nil {
		viewErr = e.CaptureCommentSnapshotLocked(scope)
	}
	e.Mu.Unlock()
	if viewErr != nil {
		view.Release()
		return Result{}, viewErr
	}
	return executeDelete(scope, b, view, lookup, inputs, canonical)
}

// executeDeclareCursorAndUnlock captures the sources of DECLARE CURSOR,
// releases Engine.Mu and installs the SQL cursor.
func (e *Engine) executeDeclareCursorAndUnlock(
	scope *StatementScope,
	s *parser.DeclareCursor,
	b analyze.Binding,
	queryRoot plan.Node,
	canonical []sqltype.Value,
	ctx context.Context,
) (Result, error) {
	// Even an unlocked cursor retains physical lineage through derived/view
	// projections. Zero-mode entries capture identity, never row grants.
	if scope.QueryLockContext == nil {
		scope.QueryLockContext = &exec.LockContext{IdentityOnly: true}
	}
	source, sourceErr := e.captureSelectSourcesRelock(scope, queryRoot, b.QuerySources, canonical, s.Query.From == nil && s.Query.Values == nil)
	e.Mu.Unlock()
	ctx = scope.ActivateRuntime(ctx)
	if sourceErr != nil {
		return Result{}, sourceErr
	}
	if err := exec.SelectQuerySources(ctx, source); err != nil {
		source.Close()
		return Result{}, err
	}
	return scope.installSQLCursor(s, queryRoot, source, canonical)
}

// executeSelectAndUnlock captures the sources of SELECT, releases Engine.Mu and
// opens a PL/pgSQL cursor, a protocol producer or nested rows, or finalizes
// the query.
func (e *Engine) executeSelectAndUnlock(
	scope *StatementScope,
	s *parser.Select,
	execution *admittedCommand,
	b analyze.Binding,
	canonical []sqltype.Value,
	ctx context.Context,
) (Result, error) {
	op := scope.Op
	queryRoot := execution.queryRoot
	if scope.sqlRoutineDemandOrZero().cursor != nil && scope.QueryLockContext == nil {
		scope.QueryLockContext = &exec.LockContext{IdentityOnly: true}
	}
	source, sourceErr := e.captureSelectSourcesRelock(scope, queryRoot, b.QuerySources, canonical, s.From == nil && s.Values == nil)
	e.Mu.Unlock()
	ctx = scope.ActivateRuntime(ctx)
	if sourceErr != nil {
		return Result{}, sourceErr
	}
	if err := exec.SelectQuerySources(ctx, source); err != nil {
		source.Close()
		return Result{}, err
	}
	if cursor := scope.sqlRoutineDemandOrZero().cursor; cursor != nil {
		scroll := cursor.Scroll == parser.CursorScrollEnabled
		if source.Locks.RowMarked() {
			if scroll {
				source.Close()
				err := sqlstate.New("0A000", "DECLARE SCROLL CURSOR ... FOR UPDATE/SHARE is not supported")
				err.Detail = "Scrollable cursors must be READ ONLY."
				return Result{}, err
			}
		} else if cursor.Scroll == parser.CursorScrollDefault {
			scroll = exec.SupportsBackwardCursor(queryRoot, source)
		}
		routine := scope.sqlRoutineDemand()
		installed, name, err := scope.installCursor(cursor, routine.cursorName, queryRoot, source, canonical, scroll)
		routine.openedCursor, routine.openedCursorName = installed, name
		return Result{}, err
	}
	source = view.FreezeWriteSources(source, b.QuerySources, scope.authority, HostOf(scope))
	if scope.protocolOrZero().bind != nil && scope.explain == nil {
		bind := scope.protocolOrZero().bind
		bind.autoExplainBinding = execution.binding
		bind.autoExplainBinding.Expressions = execution.expressions
		bind.autoExp.statement = s
		return scope.installProtocolProducer(queryRoot, source, canonical)
	}
	routine := scope.sqlRoutineDemandOrZero()
	if routine.plCapture || routine.nestedCursor || routine.rows && !parser.HasModifyingCTE(s) {
		rows, err := exec.OpenNestedQueryRows(ctx, queryRoot, source, canonical)
		return Result{Rows: rows}, err
	}
	if routine.scalar || routine.plArgumentRow {
		scalar := !routine.plArgumentRow &&
			(routine.result.Type == nil || routine.result.Type.ID() != sqltype.Record && !routine.result.Type.BaseType().IsComposite())
		rows, count, err := finalizeSQLRoutineQuery(ctx, queryRoot, source, canonical, scalar)
		return Result{Count: int64(count), Rows: rows}, err
	}
	rows, count, queryErr := exec.FinalizeSelect(ctx, queryRoot, source, canonical, op.ParallelWorkers)
	if queryErr != nil {
		return Result{}, queryErr
	}
	if b.Query.RegclassOutput && count != 0 {
		if err := e.captureRegclassOutput(op, rows.(*exec.FinalRows)); err != nil {
			rows.Close()
			return Result{}, err
		}
	}
	return Result{Count: int64(count), Rows: rows}, nil
}

// commandExplain is what EXPLAIN ANALYZE and auto_explain observe of one
// admitted command: the observation, the actual and auto_explain plan trees
// with their start times, and the contexts the observation replaced.
type commandExplain struct {
	auto        *autoExplainFrame
	observation *exec.Observation
	actualTree  *explain.Tree
	autoTree    *explain.Tree
	autoStarted time.Time
	sharedRoot  bool
	actualStart time.Time
	// restores reports that the observation replaced the invocation and
	// evaluation contexts; restoreContexts puts these back.
	restores          bool
	invocation        context.Context
	evaluationContext context.Context
}

// beginPreparedExplainRelock begins auto_explain for the command, installs the
// observation of EXPLAIN ANALYZE and auto_explain and captures their plan
// trees into x. It releases Engine.Mu inside while auto_explain captures
// parameters. x.restores is set as soon as the observation replaces a context,
// before a plan capture can fail.
func (e *Engine) beginPreparedExplainRelock(
	x *commandExplain,
	scope *StatementScope,
	stmt parser.Statement,
	execution *admittedCommand,
	canonical []sqltype.Value,
	cteOwner *exec.CTEInvocation,
	cteDefinition *plan.CTEDefinition,
) error {
	var auto *autoExplainFrame
	var err error
	routine := scope.sqlRoutineDemandOrZero()
	plSimple := routine.lexical != nil &&
		routine.cursor == nil &&
		!routine.plArgumentRow &&
		!routine.plExpressionFallback &&
		execution.binding.Query != nil &&
		plan.PLSimpleExpression(execution.binding.Query.Root)
	if !plSimple {
		auto, err = scope.beginAutoExplainLocked(stmt)
		if err == nil {
			err = e.captureAutoExplainParametersRelock(scope, auto, canonical)
		}
	}
	if err != nil {
		return err
	}
	x.auto = auto
	x.observe(scope, stmt, execution, canonical, cteOwner, cteDefinition)
	observation := x.observation
	actualTree, captureErr := captureExplainCommandLocked(scope, stmt, execution, canonical, observation, cteOwner, cteDefinition)
	if captureErr != nil {
		return captureErr
	}
	x.actualTree = actualTree
	if auto != nil {
		renderer, tree, err := captureExecutedPlanLocked(scope, stmt, execution, canonical, observation, auto.options, cteOwner, cteDefinition)
		if err != nil {
			return err
		}
		renderer.Commands = &auto.renderers
		renderer.SuppressActual = !auto.options.Analyze
		auto.renderers = append(auto.renderers, renderer)
		if stmt == auto.primary && len(auto.renderers) > 1 {
			copy(auto.renderers[1:], auto.renderers[:len(auto.renderers)-1])
			auto.renderers[0] = renderer
		}
		x.autoTree = tree
		auto.resume()
		x.autoStarted = auto.started
		x.sharedRoot = actualTree != nil && x.autoTree != nil && actualTree.Actual == x.autoTree.Actual
	}
	if actualTree != nil && (scope.explain.options.Timing || auto != nil && auto.options.Timing) {
		x.actualStart = time.Now()
	}
	return nil
}

// observe installs the observation of EXPLAIN ANALYZE and auto_explain as the
// invocation and evaluation context, or hides an outer observation from a
// nested command, and records the contexts it replaced.
func (x *commandExplain) observe(
	scope *StatementScope,
	stmt parser.Statement,
	execution *admittedCommand,
	canonical []sqltype.Value,
	cteOwner *exec.CTEInvocation,
	cteDefinition *plan.CTEDefinition,
) {
	auto := x.auto
	var observation *exec.Observation
	if owner := scope.explain; owner != nil || auto != nil {
		previous := scope.run.invocation
		timing := auto != nil && auto.options.Timing
		if owner != nil {
			timing = timing || owner.options.Timing
		}
		if auto != nil && auto.observation != nil {
			observation = auto.observation
			scope.run.invocation = observation.Context(scope.executionContext())
		} else if owner == nil && !auto.options.Analyze {
			scope.run.invocation, observation = exec.ObservePresentation(scope.executionContext())
		} else {
			scope.run.invocation, observation = exec.Observe(scope.executionContext(), timing)
		}
		options := catalog.ForeignExplainOptions{}
		structured := false
		if auto != nil {
			options.Costs = true
			options.Verbose, structured = auto.options.Verbose, auto.options.Structured()
			auto.observation = observation
			observation.SetLogicalMetrics(auto.buffers, auto.wal, auto.triggers)
		}
		if owner != nil {
			options.Verbose = options.Verbose || owner.options.Verbose
			options.Costs = options.Costs || owner.options.Costs
			structured = structured || owner.options.Structured()
		}
		observation.SetForeignOptions(options, structured)
		skipScanRoles := false
		if execution.postgresFDW && (execution.foreignOp == catalog.ForeignUpdate || execution.foreignOp == catalog.ForeignDelete) {
			physical := view.PhysicalBinding(execution.binding)
			if dml.ForeignMutationPruned(&physical, execution.foreignOp) {
				skipScanRoles = true
			} else {
				planned := dml.PlanPostgresForeignWrite(&physical, execution.foreignOp)
				hasInherited := len(scope.InheritedTargets) != 0
				hasRLS := scope.Command.RLS.Old != nil || scope.Command.RLS.New != nil || scope.Command.RLS.TargetDenied
				_, exportValue, _ := scope.Engine().Foreign.Codecs()
				skipScanRoles = dml.PlanPostgresDirectModify(scope.executionContext(), &physical, hasInherited, hasRLS, &planned.Spec, exec.ForeignPlanningInput{
					Output: scope.Output, ExportValue: exportValue, Parameters: canonical,
				}) != nil
			}
		}
		dmlObs := reserveExecutedDML(observation, cteOwner, cteDefinition, stmt, execution.binding, skipScanRoles)
		scope.run.invocation = dmlObs.Context(scope.executionContext())
		x.invocation = previous
		evaluationContext := execution.evaluation.Context
		previousEvaluationContext := evaluationContext
		x.restores, x.evaluationContext = true, previousEvaluationContext
		if evaluationContext == nil {
			evaluationContext = scope.executionContext()
		}
		execution.evaluation.Context = observation.Context(evaluationContext)
	} else if scope.stmtStats.depth != 0 && exec.HasObservation(scope.executionContext()) {
		previous, evaluation := scope.run.invocation, execution.evaluation.Context
		scope.run.invocation = exec.WithoutObservation(scope.executionContext())
		execution.evaluation.Context = scope.executionContext()
		x.restores, x.invocation, x.evaluationContext = true, previous, evaluation
	}
	x.observation = observation
}

// restoreContexts puts back the invocation and evaluation contexts that the
// observation replaced, if it replaced them.
func (x *commandExplain) restoreContexts(scope *StatementScope, execution *admittedCommand) {
	if x.restores {
		scope.run.invocation, execution.evaluation.Context = x.invocation, x.evaluationContext
	}
}

// finishAutoExplain pauses auto_explain when the command returns and records
// the rows and the elapsed time of a successful command in its plan tree.
func (x *commandExplain) finishAutoExplain(stmt parser.Statement, result Result, failure error) {
	auto, autoTree, autoStarted, sharedRoot := x.auto, x.autoTree, x.autoStarted, x.sharedRoot
	auto.pause()
	auto.failed = auto.failed || failure != nil
	if autoTree != nil && autoTree.Actual != nil && !sharedRoot && failure == nil {
		if auto.options.Timing {
			autoTree.Actual.Elapsed = time.Since(autoStarted)
		}
		if rows, ok := result.Rows.(*exec.FinalRows); ok {
			autoTree.Actual.Rows = int64(rows.Count)
		} else if _, selectStatement := stmt.(*parser.Select); selectStatement {
			autoTree.Actual = nil
		}
	}
}

// finishActual records the rows and the elapsed time of a successful command
// in the actual plan tree of EXPLAIN ANALYZE.
func (x *commandExplain) finishActual(stmt parser.Statement, result Result, failure error) {
	actualTree, actualStart := x.actualTree, x.actualStart
	if failure == nil {
		actual := actualTree.Actual
		if rows, ok := result.Rows.(*exec.FinalRows); ok {
			actual.Rows = int64(rows.Count)
		} else if _, selectStatement := stmt.(*parser.Select); selectStatement {
			// Streaming nested commands retain their genuine stage
			// frontiers until the existing owner consumes/closes them.
			actualTree.Actual = nil
		}
		if !actualStart.IsZero() {
			actual.Elapsed = time.Since(actualStart)
		}
	}
}
