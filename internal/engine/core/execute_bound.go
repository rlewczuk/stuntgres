package core

import (
	"context"
	"errors"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core/catalogrt"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"

	"stuntgres/internal/sqlstate"
)

type admittedCommand struct {
	binding     analyze.Binding // Original logical authority; physical consumers lower local copies.
	auth        AuthorizationView
	evaluation  exec.Context
	authority   *exec.Authority // This actual command's source header, not a shared CTE scratch slot.
	queryRoot   plan.Node
	expressions [][]expr.Expr
	foreignOp   catalog.ForeignModifyOperation
	postgresFDW bool
	primaryTag  string
	syntax      parser.Statement
	policyWaits uint64                   // Last successful original binding check's policy-import frontier.
	sources     *querySourcePreparation  // Complete admitted SQL occurrence tree, consumed once.
	viewTarget  *storedSourcePreparation // Complete logical OLD query; activation-owned, never a Description.
}

// Enter with Engine.mu held; every outcome releases it. Binding, signature and
// parameter import are statement-wide and have already completed exactly once.
func (e *Engine) executeBoundCommandAndUnlock(
	scope *StatementScope,
	stmt parser.Statement,
	b analyze.Binding,
	auth AuthorizationView,
	canonical []sqltype.Value,
	evaluation exec.Context,
	creationStage *CatalogStage,
	creationDescriptor *catalog.Relation,
	into *admittedCommand,
) (Result, error) {
	op := scope.Op
	ctx := scope.executionContext()
	var err error
	expressions := b.Expressions
	foldCaptures := evaluation.FoldCaptures
	store := op.EffectiveSettings()
	store.Mu.Lock()
	evaluation.PreserveParameterDemand = store.Value("plan_cache_mode") == "force_generic_plan"
	store.Mu.Unlock()
	var queryRoot plan.Node
	if plansStaticOperators(scope, stmt) {
		// Plan closed immutable recipes before executor startup, retaining
		// imported-parameter, PL-local, row, domain and volatile demand barriers.
		// The private folded graph is also the graph retained by live portals.
		evaluation.PlanStaticOperators = true
	}
	routineAuth, err := e.installRoutineAuthorizationLocked(scope, stmt, b.Dependencies, auth, &evaluation)
	if err != nil {
		e.Mu.Unlock()
		return Result{}, err
	}
	if needsPlanningPreflight(stmt, &b) {
		// Planning-owned conversions precede executor ACLs, without retaining
		// Engine.mu or acquiring a data view. Analysis/namespace checks remain
		// earlier, and only this execution's imported frame is materialized.
		e.Mu.Unlock()
		evaluation.Context = scope.ActivateRuntime(ctx)
		b, queryRoot, expressions, err = preflightBoundCommand(scope, stmt, b, auth, routineAuth, &evaluation)
		if err != nil {
			return Result{}, err
		}
		// Never carry runtime activation into locked recapture/publication or a
		// retained prepared execution. Runtime owners activate their own copies.
		evaluation.Context = ctx
		e.Mu.Lock()
		auth, err = e.reauthorizePreflightedCommandRelock(scope, stmt, ctx)
		if err != nil {
			e.Mu.Unlock()
			return Result{}, err
		}
	}
	if err = e.admitLogicalBindingLocked(scope, stmt, b, auth, creationDescriptor, into); err != nil {
		e.Mu.Unlock()
		return Result{}, err
	}
	// Preserve the already-checked logical authority before physical lowering.
	// Nested command activation restores this pointer, not historical ACLs.
	execution := admittedCommand{binding: b, auth: auth, syntax: stmt, policyWaits: scope.rls.importWaits, authority: scope.authority}
	previousRLSCommand := scope.rlsCommand
	scope.rlsCommand = &execution
	defer func() { scope.rlsCommand = previousRLSCommand }()
	if into == nil {
		if err := e.publishFoldAttemptLocked(scope, auth, foldCaptures); err != nil {
			e.Mu.Unlock()
			return Result{}, err
		}
	}
	if into == nil && scope.protocolOrZero().bind == nil {
		scope.stmtStats.statementStatsPlanAccepted()
	}
	scope.FoldCaptures = foldCaptures
	b = view.PhysicalBinding(b)
	err = e.admitTargetWriteLocked(scope, stmt, b, auth, into)
	if err == nil {
		err = e.captureCommandSnapshotsLocked(scope, stmt, &b, queryRoot)
	}
	if err == nil {
		execution.foreignOp, execution.postgresFDW, err = admitForeignWriteLocked(scope, stmt, b, auth)
	}
	if err == nil {
		// Whole-query metadata admission precedes source capture. Supply its
		// already-preflighted occurrence proof here, not only at materialization.
		previousKeep := scope.catalogKeep
		scope.catalogKeep = &catalogrt.KeepQuery{Root: queryRoot, Leaves: b.QuerySources, Parameters: canonical}
		err = e.configureRowSecurityRelock(scope, b, stmt)
		scope.catalogKeep = previousKeep
	}
	if err != nil {
		e.Mu.Unlock()
		return Result{}, err
	}
	// Static operator planning belongs to preparation, never to a later row,
	// derived provider, or runtime conditional invocation.
	evaluation.PlanStaticOperators = false
	evaluation.SpecializeRuleParameters = false
	if scope.authority != nil {
		// Preparation owns this command's source admission slot. Publish the
		// same parameter-demand policy used by preflight before any source
		// evaluator is reconstructed or retained by a portal.
		scope.authority.PreserveParameterDemand = evaluation.PreserveParameterDemand
		scope.authority.RoutineInitialization = evaluation.RoutineInitialization
		scope.authority.RoutineCatalog = evaluation.Catalog
	}
	execution.evaluation, execution.queryRoot, execution.expressions = evaluation, queryRoot, expressions
	if into != nil {
		execution.primaryTag = into.primaryTag
		*into = execution
		e.Mu.Unlock()
		return Result{}, nil
	}
	return e.executeAdmittedCommandAndUnlock(scope, stmt, &execution, canonical, creationStage, creationDescriptor, nil, nil)
}

// admitLogicalBindingLocked runs the checks of the original logical binding
// before its physical lowering: the ON COMMIT action of CREATE TABLE AS, the
// guarded catalog relation, the target's table kind, MERGE in a read-only
// transaction, the restricted relations, row security and the ACLs.
func (e *Engine) admitLogicalBindingLocked(
	scope *StatementScope,
	stmt parser.Statement,
	b analyze.Binding,
	auth AuthorizationView,
	creationDescriptor *catalog.Relation,
	into *admittedCommand,
) error {
	var err error
	if creation, ok := stmt.(*parser.CreateQueryTable); ok {
		if err = checkQueryTableOnCommit(creation, creationDescriptor); err != nil {
			return err
		}
	}
	if into == nil {
		scope.stmtStats.statementStatsPlanBuilt()
	}
	// Preserve effect-free planning errors before catalog mutation admission,
	// using refreshed role authority before table/source access or row effects.
	if analyze.GuardedCatalogRelation(b.Relation) {
		switch stmt.(type) {
		case *parser.Insert, *parser.Update, *parser.Delete, *parser.Merge:
			err := dml.GuardedCatalogMutationError(auth.View, b.Relation, false)
			return err
		}
	}
	switch stmt.(type) {
	case *parser.Insert, *parser.Update, *parser.Delete:
		_, isInsert := stmt.(*parser.Insert)
		if b.ViewWrite == nil &&
			b.Relation.RelationKind != catalog.MaterializedViewRelation &&
			b.Relation.RelationKind != catalog.ForeignRelation &&
			!(!isInsert && analyze.IsPGDatabaseRelation(b.Relation)) {
			if err := analyze.TableKindError(b.Relation, "change"); err != nil {
				return err
			}
		}
	}
	// Released MERGE checks read-only after analysis/planning conversions, but
	// before executor column/source ACLs. Other statements keep their ordering.
	if b.Merge != nil && scope.Op.EffectiveReadOnly() && !temporaryDataTarget(auth, &b, stmt) {
		tag := "MERGE"
		if into != nil && into.primaryTag != "" {
			tag = into.primaryTag
		}
		return sqlstate.New("25006", "cannot execute "+tag+" in a read-only transaction")
	}
	if err = admitBindingRelations(auth, b); err != nil {
		return err
	}
	if err = view.CheckRowSecurityBinding(scope.RowSecurity, auth.View, b); err != nil {
		return err
	}
	if err = analyze.CheckBinding(auth, b, stmt); err != nil {
		return err
	}
	return nil
}

// admitTargetWriteLocked runs the write admission of the physical target:
// publication (replica identity), the partition extension boundary, the
// read-only transaction (including row-marked SELECT), materialized views and
// temporary storage of another session.
func (e *Engine) admitTargetWriteLocked(
	scope *StatementScope,
	stmt parser.Statement,
	b analyze.Binding,
	auth AuthorizationView,
	into *admittedCommand,
) error {
	op := scope.Op
	var err error
	read := auth.Catalog
	target := b.Relation
	if actions := publicationActions(stmt); b.Relation != nil && (actions.Update || actions.Delete) {
		read = partition.CaptureCatalog(read, scope.PartitionRelations, scope.PendingDetachSnapshot())
		// Locked-relation validation already admitted compatible metadata
		// revisions. Use this read's descriptor for publication facts without
		// changing the original binding's row layout or retained authority.
		var ok bool
		target, ok = read.Relation(b.Relation.Address())
		if !ok {
			return ids.ErrCatalogReplaced
		}
		if err := CheckPublicationAdmission(read, target, stmt); err != nil {
			return err
		}
	}
	nonordinaryDelete := b.ViewWrite != nil || len(scope.mutations) != 0 ||
		scope.ruleAction.Auth != nil || scope.triggers.effectCommand != 0
	if err = partition.WriteExtensionBoundary(read, stmt, target, nonordinaryDelete); err != nil {
		return err
	}
	tag := session.StatementTraits(stmt).ModifyingTag()
	if into != nil && into.primaryTag != "" {
		tag = into.primaryTag
	}
	selection, selecting := stmt.(*parser.Select)
	if declaration, ok := stmt.(*parser.DeclareCursor); ok {
		selection, selecting = declaration.Query, true
		tag = session.StatementTraits(selection).ModifyingTag()
	}
	// PostgreSQL reports the rewritten SELECT command for a marked view,
	// including constant views without physical lock leaves. Physical table
	// rowmarks retain their original SELECT FOR ... diagnostic.
	if scope.Op.EffectiveReadOnly() {
		if selecting {
			for _, leaf := range b.QuerySources {
				if leaf.Mark.Mode != 0 && leaf.Relation.RelationKind == catalog.ViewRelation {
					tag = "SELECT"
					break
				}
			}
		}
	}
	if selecting && tag == "" && scope.Op.EffectiveReadOnly() && b.Query != nil {
		mode, modeErr := view.FirstQueryRowMode(e.PrivateCatalogLocked(scope.PendingCatalog()), b.Query.Root, b.QuerySources)
		if modeErr != nil {
			return modeErr
		}
		if mode != 0 {
			tag = "SELECT"
		}
	}
	if scope.Op.EffectiveReadOnly() && tag != "" && !temporaryDataTarget(auth, &b, stmt) {
		return sqlstate.New("25006", "cannot execute "+tag+" in a read-only transaction")
	}
	if b.Relation != nil && b.Relation.RelationKind == catalog.MaterializedViewRelation {
		switch stmt.(type) {
		case *parser.Insert, *parser.Update, *parser.Delete:
			return analyze.TableKindError(b.Relation, "change")
		}
	}
	if analyze.IsPGDatabaseRelation(b.Relation) {
		switch stmt.(type) {
		case *parser.Insert:
			return analyze.TableKindError(b.Relation, "change")
		case *parser.Update:
			if !analyze.PGDatabaseSupportedUpdate(b) {
				return analyze.TableKindError(b.Relation, "change")
			}
		case *parser.Delete:
			if !analyze.PGDatabaseSupportedDelete(b) {
				return analyze.TableKindError(b.Relation, "change")
			}
		}
	}
	switch stmt.(type) {
	case *parser.Insert, *parser.Update, *parser.Delete, *parser.Merge:
		if err := access.CheckTemporaryStorageAccess(auth.Catalog, b.Relation, op.Session.SessionToken); err != nil {
			return err
		}
	}
	return nil
}

// captureCommandSnapshotsLocked initializes the query locks of the command's
// sources, installs its export demand and captures the visibility, check and
// comment snapshots it reads.
func (e *Engine) captureCommandSnapshotsLocked(scope *StatementScope, stmt parser.Statement, b *analyze.Binding, queryRoot plan.Node) error {
	var err error
	if b.Query != nil || b.SubqueryDemand || len(b.QuerySources) != 0 {
		if err = e.initializeQueryLocksLocked(scope, queryRoot, b.QuerySources); err != nil {
			return err
		}
	}
	scope.installExportDemandFor(b, stmt)
	scope.Inquiry.visibilityDemand = scope.Inquiry.visibilityDemand || b.VisibilitySnapshot
	if b.Query != nil {
		scope.Inquiry.visibilityDemand = scope.Inquiry.visibilityDemand || b.Query.VisibilitySnapshot
	}
	if b.Returning != nil {
		scope.Inquiry.visibilityDemand = scope.Inquiry.visibilityDemand || b.Returning.VisibilitySnapshot
	}
	if scope.Inquiry.visibilityDemand {
		err = e.captureVisibilitySnapshotLocked(scope)
	}
	if err == nil && b.Relation != nil {
		err = e.CaptureCheckVisibilitySnapshotLocked(scope, b.Relation)
	}
	if err != nil {
		return err
	}
	if b.Prepared.RegclassConcat && b.Query == nil {
		if err = e.CaptureCommentSnapshotLocked(scope); err != nil {
			return err
		}
	}
	return nil
}

// admitForeignWriteLocked refuses Restore writes and checks the authorized
// physical target (and any admitted inherited descendants) before any provider capture.
func admitForeignWriteLocked(scope *StatementScope, stmt parser.Statement, b analyze.Binding, auth AuthorizationView) (catalog.ForeignModifyOperation, bool, error) {
	op := scope.Op
	if b.Relation != nil && b.Relation.RelationKind == catalog.ForeignRelation {
		operation, modifying := catalog.ForeignInsert, true
		switch stmt.(type) {
		case *parser.Insert:
			// Binding has already applied Restore's captured namespace and
			// authenticated reconstruction authority. Reject its actual
			// foreign target before capability admission or provider capture,
			// without a second lookup or changes to ordinary diagnostics.
			if OperationReplayOrZero(op).Ambient.InsertAuthority {
				return 0, false, sqlstate.New("0A000", "restore cannot write foreign tables")
			}
		case *parser.Update:
			operation = catalog.ForeignUpdate
		case *parser.Delete:
			operation = catalog.ForeignDelete
		default:
			modifying = false
		}
		if modifying {
			if err := CheckRestoreEffect(op); err != nil {
				return 0, false, err
			}
			stock, err := dml.AdmitForeignWrite(auth.Catalog, &b, operation, auth.RestrictedRelations())
			if err != nil {
				return 0, false, err
			}
			if operation != catalog.ForeignInsert {
				for _, child := range scope.InheritedTargets {
					if child.Relation.RelationKind == catalog.ForeignRelation {
						if _, err := dml.AdmitForeignTarget(auth.Catalog, child.Relation, operation, auth.RestrictedRelations()); err != nil {
							return 0, false, err
						}
					} else if child.Relation.RelationKind == catalog.TableRelation {
						if err := access.CheckTemporaryStorageAccess(auth.Catalog, child.Relation, op.Session.SessionToken); err != nil {
							return 0, false, err
						}
						if err := CheckPublicationAdmission(auth.Catalog, child.Relation, stmt); err != nil {
							return 0, false, err
						}
					}
				}
			}
			return operation, stock, nil
		}
	}
	return 0, false, nil
}

// plansStaticOperators reports whether the command plans its closed immutable
// recipes before executor startup: protocol Bind and Execute, a plain protocol
// SELECT and the statements of SQL routine bodies, cursors and assignments.
func plansStaticOperators(scope *StatementScope, stmt parser.Statement) bool {
	routine := scope.sqlRoutineDemandOrZero()
	return scope.protocolOrZero().bind != nil ||
		scope.protocolOrZero().execute != nil ||
		((scope.protocolOrZero().command || scope.protocolOrZero().simple) && session.ProtocolPlainSelect(stmt)) ||
		routine.nestedCursor ||
		routine.lexical != nil ||
		routine.cursor != nil ||
		routine.assignment != nil ||
		routine.assignmentPlanning
}

// installRoutineAuthorizationLocked installs the authorization view, the
// dependencies and the routine initialization that routines called by the
// command run with, and the command's source authority when sepgsql is
// loaded. It returns the routine authorization view.
func (e *Engine) installRoutineAuthorizationLocked(
	scope *StatementScope,
	stmt parser.Statement,
	dependencies []catalog.ExpressionDependency,
	auth AuthorizationView,
	evaluation *exec.Context,
) (AuthorizationView, error) {
	routineAuth := auth
	if scope.ruleAction.Auth != nil {
		routineAuth.State.CurrentUser = scope.RoutineAuth.State.CurrentUser
		if err := routineAuth.Roles.ValidatePrincipal(routineAuth.State.CurrentUser); err != nil {
			return AuthorizationView{}, err
		}
	}
	scope.RoutineAuth = routineAuth
	scope.RoutineDependencies = dependencies
	evaluation.DefaultOccurrence = exec.DefaultOccurrence{Statement: stmt, Expansion: scope.ActiveMutation}
	var err error
	evaluation.RoutineInitialization, err = scope.newRoutineInitializationLocked(routineAuth)
	if err != nil {
		return AuthorizationView{}, err
	}
	if e.Sepgsql != nil {
		authority := &exec.Authority{
			Host:                    HostOf(scope),
			RoutineInitialization:   evaluation.RoutineInitialization,
			RoutineCatalog:          evaluation.Catalog,
			PreserveParameterDemand: evaluation.PreserveParameterDemand,
		}
		if scope.authority != nil {
			authority.Expression = scope.authority.Expression
		}
		scope.authority = authority
	}
	return routineAuth, nil
}

// needsPlanningPreflight reports whether the bound command has planning-owned
// conversions that run before executor ACLs, with Engine.Mu released.
func needsPlanningPreflight(stmt parser.Statement, b *analyze.Binding) bool {
	_, inserting := stmt.(*parser.Insert)
	_, calling := stmt.(*parser.Call)
	_, deleting := stmt.(*parser.Delete)
	return calling ||
		inserting ||
		b.Merge != nil ||
		b.Update != nil ||
		b.Query != nil ||
		(deleting && (b.Delete.Using != nil || b.Predicate != nil || b.Returning != nil)) ||
		len(b.Insert.Defaults) != 0
}

// preflightBoundCommand runs the planning-owned conversions of a bound
// command with Engine.Mu released: it readmits the prepared programs and
// preflights the call, conflict, insert values, MERGE, UPDATE, query, DELETE,
// RETURNING, view-write checks and defaults. It returns the binding with its
// private preflighted copies, the preflighted query root and the expressions.
func preflightBoundCommand(
	scope *StatementScope,
	stmt parser.Statement,
	b analyze.Binding,
	auth, routineAuth AuthorizationView,
	evaluation *exec.Context,
) (analyze.Binding, plan.Node, [][]expr.Expr, error) {
	var err error
	var queryRoot plan.Node
	expressions := b.Expressions
	_, inserting := stmt.(*parser.Insert)
	_, calling := stmt.(*parser.Call)
	_, deleting := stmt.(*parser.Delete)
	if err := scope.readmitPreparedPrograms(routineAuth); err != nil {
		return b, nil, nil, err
	}
	if calling {
		node, _, failure := exec.PreflightCoercionsWithPolicy(evaluation, expressions[0][0], true)
		if failure != nil {
			return b, nil, nil, failure
		}
		if failure = view.ValidateExpressionJoinExecution(evaluation, node, auth.Catalog); failure != nil {
			return b, nil, nil, failure
		}
		expressions = [][]expr.Expr{{node}}
	}
	if evaluation.PlanStaticOperators && deleting {
		b, err = view.RuleMutationProducerDemand(b)
		if err != nil {
			return b, nil, nil, err
		}
	}
	if conflict := dml.NewInsertConflictState(b.Insert.Conflict); conflict != nil {
		if conflict.Predicate != nil {
			conflict.Predicate, err = dml.NormalizeConflictPredicate(evaluation, conflict.Predicate)
			if err != nil {
				return b, nil, nil, err
			}
		}
		if err := conflict.SelectArbiters(evaluation, view.PhysicalBinding(b).Relation, auth.Catalog); err != nil {
			return b, nil, nil, err
		}
		scope.InsertConflict = conflict
		if err := dml.PreflightConflictUpdate(conflict, evaluation); err != nil {
			return b, nil, nil, err
		}
	}
	if inserting {
		b.ArrayTargets, err = exec.PreflightArrayTargets(evaluation, b.ArrayTargets)
		if err != nil {
			return b, nil, nil, err
		}
		expressions, err = preflightInsertValues(evaluation, &b, auth, expressions)
		if err != nil {
			return b, nil, nil, err
		}
	}
	if b.Merge != nil {
		err = dml.PreflightMerge(evaluation, b.Merge, auth.Catalog)
	} else if b.Update != nil {
		if evaluation.PlanStaticOperators {
			b.Update, err = dml.PreflightUpdate(evaluation, b.Update, func(prepared *analyze.UpdateBinding) (plan.Node, error) {
				demandBinding := b
				demandBinding.Update = prepared
				demanded, err := view.RuleMutationProducerDemand(demandBinding)
				if err != nil {
					return nil, err
				}
				return demanded.Update.From, nil
			})
		} else {
			b.Update, err = dml.PreflightUpdate(evaluation, b.Update)
		}
		if err == nil && b.Update.From != nil {
			err = view.ValidateQueryJoinExecution(evaluation, b.Update.From, auth.Catalog, 0)
		}
	} else if b.Query != nil {
		routine := scope.sqlRoutineDemandOrZero()
		root := b.Query.Root
		if routine.assignmentPlanning {
			root, err = plan.PLAssignmentProjection(root)
		}
		if err == nil {
			if routine.lexical != nil && routine.cursor == nil {
				preflight := *evaluation
				preflight.PLPreflightOrigin = true
				queryRoot, err = view.PreflightQuery(&preflight, root)
				evaluation.PreparedDomainChecks = preflight.PreparedDomainChecks
				evaluation.RoutineInitialization = preflight.RoutineInitialization
				if err != nil {
					var origin interface{ PreflightParameterEvaluation() bool }
					if errors.As(err, &origin) && origin.PreflightParameterEvaluation() {
						// Imported-parameter computation is execution even when a
						// coercion reaches it during query preflight. Constants
						// and admission failures retain their planning callback.
						scope.sqlRoutineDemand().plPlanning = false
						err = &proc.PLExpressionExecutionError{Err: err, Simple: !routine.plArgumentRow && plan.PLSimpleExpression(b.Query.Root)}
					}
				}
			} else {
				queryRoot, err = view.PreflightQuery(evaluation, root)
			}
		}
		if err == nil {
			err = view.ValidateQueryJoinExecution(evaluation, queryRoot, auth.Catalog, 0)
		}
	} else if deleting {
		if b.Delete.Using != nil {
			b.Delete.Using, err = view.PreflightQuery(evaluation, b.Delete.Using)
			if err == nil {
				err = view.ValidateQueryJoinExecution(evaluation, b.Delete.Using, auth.Catalog, 0)
			}
		}
		if err == nil && b.Predicate != nil {
			b.Predicate, _, err = exec.PreflightCoercions(evaluation, b.Predicate)
		}
	}
	if err == nil && b.Returning != nil {
		b.Returning, err = dml.PreflightReturning(evaluation, b.Returning)
	}
	if err == nil && (inserting || b.Update != nil || deleting || b.Merge != nil) {
		err = view.ValidateMutationJoinExecution(evaluation, &b, expressions, auth.Catalog)
	}
	if err != nil {
		return b, nil, nil, err
	}
	if err := preflightViewWriteChecks(evaluation, &b); err != nil {
		return b, nil, nil, err
	}
	if err := preflightInsertDefaults(evaluation, &b, auth); err != nil {
		return b, nil, nil, err
	}
	b, queryRoot, err = view.PreflightRuleInsertDefaults(evaluation, b, queryRoot)
	if err != nil {
		return b, nil, nil, err
	}
	return b, queryRoot, expressions, nil
}

// preflightInsertValues folds the supplied INSERT values and returns the
// expressions, copied only where a row changed.
func preflightInsertValues(
	evaluation *exec.Context,
	b *analyze.Binding,
	auth AuthorizationView,
	expressions [][]expr.Expr,
) ([][]expr.Expr, error) {
	expressionsChanged := false
	// Supplied values retain priority over defaults and executor ACLs.
	// Constant planning and frame conversions both run unlocked; only
	// changed rows and the outer slice need execution-private copies.
	destination, destinationTargets := b.Relation, b.Targets
	if b.ViewWrite != nil {
		destination, destinationTargets = view.ViewWriteOf(b.ViewWrite).Logical.Relation, view.ViewWriteOf(b.ViewWrite).Logical.Targets
	}
	for i, row := range b.Expressions {
		var privateRow []expr.Expr
		for j, expression := range row {
			if len(b.Expressions) == 1 && len(b.Insert.IdentityDiscard) != 0 && b.Insert.IdentityDiscard[b.Targets[j]] {
				continue
			}
			folded, changed, foldErr := exec.PreflightCoercions(evaluation, expression)
			if foldErr != nil {
				return nil, analyze.InsertValueError(auth.Catalog, foldErr, destination.Columns[destinationTargets[j]], b.Insert.Rows[i][j], nil)
			}
			if changed {
				if privateRow == nil {
					privateRow = append([]expr.Expr(nil), row...)
				}
				privateRow[j] = folded
			}
		}
		if privateRow != nil {
			if !expressionsChanged {
				expressions = append([][]expr.Expr(nil), b.Expressions...)
				expressionsChanged = true
			}
			expressions[i] = privateRow
		}
	}
	return expressions, nil
}

// preflightViewWriteChecks folds the check predicates of a view write,
// copying only the changed groups.
func preflightViewWriteChecks(evaluation *exec.Context, b *analyze.Binding) error {
	if b.ViewWrite != nil {
		var checks []view.CheckGroup
		for i, group := range view.ViewWriteOf(b.ViewWrite).Checks {
			var predicates []expr.Expr
			for j, expression := range group.Predicates {
				folded, changed, foldErr := exec.PreflightCoercions(evaluation, expression)
				if foldErr != nil {
					return foldErr
				}
				if changed {
					if predicates == nil {
						predicates = append([]expr.Expr(nil), group.Predicates...)
					}
					predicates[j] = folded
				}
			}
			if predicates != nil {
				if checks == nil {
					checks = append([]view.CheckGroup(nil), view.ViewWriteOf(b.ViewWrite).Checks...)
				}
				checks[i].Predicates = predicates
			}
		}
		if checks != nil {
			view.ViewWriteOf(b.ViewWrite).Checks = checks
		}
	}
	return nil
}

// preflightInsertDefaults plans the defaults the binding consumes and
// installs their private copies and accepted origins in the binding.
func preflightInsertDefaults(evaluation *exec.Context, b *analyze.Binding, auth AuthorizationView) error {
	// Both INSERT paths plan only defaults this binding actually consumes.
	// Demand immutable conversions even for an empty query source, while
	// keeping the stored definition and any runtime-only producer unfolded.
	var privateDefaults []expr.Expr
	var privateOrigins []analyze.DefaultOrigin
	for i, expression := range b.Insert.Defaults {
		if expression == nil {
			continue
		}
		defaultEvaluation := *evaluation
		folded, origin, changed, foldErr := analyze.PrepareDefault(&defaultEvaluation, expression, view.BindingDefaultOrigin(b, i), exec.DefaultPreparationPolicy{})
		if foldErr != nil {
			return foldErr
		}
		if err := view.ValidateExpressionJoinExecution(&defaultEvaluation, folded, auth.Catalog); err != nil {
			return err
		}
		if origin.Accepted != nil {
			if privateOrigins == nil {
				privateOrigins = make([]analyze.DefaultOrigin, len(b.Insert.Defaults))
				for slot := range privateOrigins {
					privateOrigins[slot] = view.BindingDefaultOrigin(b, slot)
				}
			}
			privateOrigins[i] = origin
			changed = true
		}
		if changed {
			if privateDefaults == nil {
				privateDefaults = append([]expr.Expr(nil), b.Insert.Defaults...)
			}
			privateDefaults[i] = folded
		}
	}
	if privateDefaults != nil {
		b.Insert.Defaults = privateDefaults
	}
	if privateOrigins != nil {
		b.Insert.DefaultOrigins = privateOrigins
	}
	return nil
}

// reauthorizePreflightedCommandRelock rechecks cancellation and the locked
// relation after the unlocked preflight, refreshes the command's authorization
// view and readmits its prepared programs, with Engine.Mu released around the
// readmission. It returns the refreshed authorization view.
func (e *Engine) reauthorizePreflightedCommandRelock(
	scope *StatementScope,
	stmt parser.Statement,
	ctx context.Context,
) (AuthorizationView, error) {
	var err error
	if err = ctx.Err(); err != nil {
		return AuthorizationView{}, err
	}
	if err = scope.ValidateLockedRelation(); err != nil {
		return AuthorizationView{}, err
	}
	// Do not authorize source capture with the pre-unlock authority view.
	// Keep the original binding's actual-column manifest and exact ref.
	// A nested SQL body still belongs to the active RI owner after
	// provider evaluation; refreshing roles must not restore the initiator.
	auth, err := scope.statementAuthorizationLocked(stmt)
	if err != nil {
		return AuthorizationView{}, err
	}
	scope.RoutineAuth = auth
	e.Mu.Unlock()
	err = scope.readmitPreparedPrograms(scope.RoutineAuth)
	e.Mu.Lock()
	if err != nil {
		return AuthorizationView{}, err
	}
	if scope.ruleAction.Auth != nil {
		auth.State.CurrentUser = scope.ruleAction.Auth.State.CurrentUser
		if err = auth.Roles.ValidatePrincipal(auth.State.CurrentUser); err != nil {
			return AuthorizationView{}, err
		}
	}
	return auth, nil
}
