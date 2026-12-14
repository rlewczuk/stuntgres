package core

import (
	"fmt"
	"slices"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

type cteCommandExecution struct {
	definition *plan.CTEDefinition
	execution  admittedCommand
	mutation   int
	statement  parser.Statement
	ruleOwner  bool
	scratch    commandState
}

type admittedCTEProgram struct {
	binding        analyze.Binding
	auth           AuthorizationView
	commands       []cteCommandExecution
	main           admittedCommand
	MainScratch    commandState
	MainMutation   int
	normalizedRefs []ids.ObjectRef
}

// This dispatch never binds, imports parameters, creates a scope or publishes.
// The existing executors own their command semantics; one Finish owns the stage.
// Engine.mu is held on entry and released on every return.
func (e *Engine) executeCTECommandsAndUnlock(
	scope *StatementScope,
	statement parser.Statement,
	b analyze.Binding,
	auth AuthorizationView,
	parameters []sqltype.Value,
	evaluation exec.Context,
	creationStage *CatalogStage,
	creationDescriptor *catalog.Relation,
) (result Result, failure error) {
	scope.stmtStats.statementStatsPlanStart()
	bind := scope.protocolOrZero().bind
	planningBind := bind != nil && !session.ProtocolPlainSelect(statement)
	if len(b.CTEs) == 0 && !planningBind {
		return e.executeBoundCommandAndUnlock(scope, statement, b, auth, parameters, evaluation, creationStage, creationDescriptor, nil)
	}
	var admitted admittedCTEProgram
	if _, err := e.admitCTECommandsAndUnlock(scope, statement, b, auth, parameters, evaluation, creationStage, creationDescriptor, &admitted); err != nil {
		return Result{}, err
	}
	scope.stmtStats.statementStatsPlanBuilt()
	e.Mu.Lock()
	if err := e.publishFoldAttemptLocked(scope, admitted.auth, evaluation.FoldCaptures); err != nil {
		e.Mu.Unlock()
		return Result{}, err
	}
	if planningBind {
		if err := bind.AcceptFolds(evaluation.FoldCaptures); err != nil {
			e.Mu.Unlock()
			return Result{}, err
		}
		scope.stmtStats.transferStatementStatsPlanningBind(bind)
		e.Mu.Unlock()
		return Result{}, nil
	}
	if bind == nil {
		scope.stmtStats.statementStatsPlanAccepted()
	}
	return e.executeAdmittedCTECommandsAndUnlock(scope, statement, &admitted, parameters, creationStage, creationDescriptor)
}

// Prepare the complete auxiliary/primary tree without executing any command.
// Enter held; all outcomes release Engine.mu.
func (e *Engine) admitCTECommandsAndUnlock(
	scope *StatementScope,
	statement parser.Statement,
	b analyze.Binding,
	auth AuthorizationView,
	parameters []sqltype.Value,
	evaluation exec.Context,
	creationStage *CatalogStage,
	creationDescriptor *catalog.Relation,
	admitted *admittedCTEProgram,
) (Result, error) {
	if scope.ruleAction.Auth == nil {
		scope.RoutineAuth = auth
	}
	if len(b.CTEs) == 0 {
		if _, err := e.executeBoundCommandAndUnlock(
			scope,
			statement,
			b,
			auth,
			parameters,
			evaluation,
			creationStage,
			creationDescriptor,
			&admitted.main,
		); err != nil {
			return Result{}, err
		}
		admitted.binding, admitted.auth = b, auth
		admitted.MainScratch, admitted.MainMutation = scope.ruleScratch(), scope.ActiveMutation
		return Result{}, nil
	}
	if err := view.NormalizeRuleCTEsLocked(&e.Catalog.Owner, auth, statement, &b); err != nil {
		e.Mu.Unlock()
		return Result{}, err
	}
	if err := view.CheckRowSecurityBinding(scope.RowSecurity, auth.View, b); err != nil {
		e.Mu.Unlock()
		return Result{}, err
	}
	// Normalized rule auxiliaries select one preparation policy for the entire
	// auxiliary/primary program, even when the primary has no rules of its own.
	if len(view.RuleCTEsOf(b.Rule.CTEs)) != 0 {
		evaluation.PlanStaticOperators = true
		evaluation.SpecializeRuleParameters = true
	}
	normalizedRefs, err := e.admitRuleCTEsRelock(scope, statement, &b)
	if err != nil {
		e.Mu.Unlock()
		return Result{}, err
	}
	originalRuleAction := scope.ruleAction
	defer func() { scope.ruleAction = originalRuleAction }()
	main := scope.ActiveMutation
	defer scope.activateMutation(main)
	count, primaryTag := 0, ""
	for _, definition := range b.CTEs {
		mutation, ok := analyze.MutationBinding(definition)
		if !ok {
			continue
		}
		count++
		if scope.Op.EffectiveReadOnly() && !temporaryDataTarget(auth, mutation, definition.Statement) {
			primaryTag = session.StatementTraits(statement).ModifyingTag()
			if primaryTag == "" {
				primaryTag = "SELECT"
			}
		}
	}
	commands := make([]cteCommandExecution, 0, count)
	// Complete every mandatory command's real static preflight/ACL/RLS before
	// effects. No auxiliary parameter frame, rebind, or publication is involved.
	for _, definition := range b.CTEs {
		mutation, ok := analyze.MutationBinding(definition)
		if !ok {
			continue
		}
		syntax, commandBinding, commandAuth := definition.Statement, *mutation, auth
		rewrite := view.RuleCTEsOf(b.Rule.CTEs)[definition]
		if rewrite != nil {
			if _, selectOnly := rewrite.Command.Syntax.(*parser.Select); selectOnly {
				continue
			}
			ruleAuth := ruleAuthorizationOf(rewrite.Command.Auth)
			syntax, commandBinding, commandAuth = rewrite.Command.Syntax, rewrite.Command.Binding, ruleAuth
			scope.ruleAction = RuleActionScope{Auth: &ruleAuth}
		} else {
			scope.ruleAction = originalRuleAction
		}
		index := scope.mutationIndex(definition.Statement)
		if rewrite != nil {
			index = rewrite.Mutation
		}
		if index < 0 {
			e.Mu.Unlock()
			return Result{}, fmt.Errorf("stuntgres: missing admitted CTE target")
		}
		scope.activateMutation(index)
		command := cteCommandExecution{
			definition: definition,
			statement:  syntax,
			ruleOwner:  rewrite != nil,
			mutation:   index,
			execution:  admittedCommand{primaryTag: primaryTag},
		}
		if _, err := e.executeBoundCommandAndUnlock(scope, syntax, commandBinding, commandAuth, parameters, evaluation, nil, nil, &command.execution); err != nil {
			return Result{}, err
		}
		command.scratch = scope.ruleScratch()
		commands = append(commands, command)
		e.Mu.Lock()
	}
	scope.activateMutation(main)
	scope.ruleAction = originalRuleAction
	admittedMain := admittedCommand{primaryTag: primaryTag}
	if _, err := e.executeBoundCommandAndUnlock(scope, statement, b, auth, parameters, evaluation, creationStage, creationDescriptor, &admittedMain); err != nil {
		return Result{}, err
	}
	admitted.binding, admitted.auth, admitted.commands = b, auth, commands
	admitted.main, admitted.MainScratch, admitted.MainMutation = admittedMain, scope.ruleScratch(), main
	admitted.normalizedRefs = normalizedRefs
	return Result{}, nil
}

// Enter held; execute only already admitted commands with the original stage.
func (e *Engine) executeAdmittedCTECommandsAndUnlock(
	scope *StatementScope,
	statement parser.Statement,
	admitted *admittedCTEProgram,
	parameters []sqltype.Value,
	creationStage *CatalogStage,
	creationDescriptor *catalog.Relation,
) (result Result, failure error) {
	b, auth, commands := admitted.binding, admitted.auth, admitted.commands
	previousAutoStatement := scope.autoExp.statement
	scope.autoExp.statement = statement
	defer func() { scope.autoExp.statement = previousAutoStatement }()
	scope.ActiveMutation = admitted.MainMutation
	scope.installRuleScratch(admitted.MainScratch)
	if admitted.main.authority != nil {
		scope.authority = admitted.main.authority
	}
	if len(b.CTEs) == 0 {
		return e.executeAdmittedCommandAndUnlock(scope, statement, &admitted.main, parameters, creationStage, creationDescriptor, nil, nil)
	}
	originalRuleAction := scope.ruleAction
	main := admitted.MainMutation
	normalizedRefs := admitted.normalizedRefs
	defer func() {
		scope.activateMutation(main)
		scope.ruleAction = originalRuleAction
	}()
	if err := scope.RefreshRelationGrantsLocked(); err != nil {
		e.Mu.Unlock()
		return Result{}, err
	}
	if err := scope.Op.Context().Err(); err != nil {
		e.Mu.Unlock()
		return Result{}, err
	}
	// Include every executable target, even INSERT without FROM, before effects.
	// Replaced lexical targets retain their name/ACL/lock contexts, not a read
	// occurrence. Actual rewritten targets and sources remain in this frontier.
	// Dead SELECT definitions remain analysis-only and do not open providers.
	leaves := cteMutationReadLeaves(scope, &admitted.binding)
	collectAuth := auth
	collectAuth.Recapture(scope.inheritanceRead(auth.Catalog))
	refs, err := e.QueryTableRefsLocked(collectAuth, auth.State.CurrentUser, leaves, normalizedRefs, scope.Op.Session.SessionToken, plan.RowMark{})
	if err != nil {
		e.Mu.Unlock()
		return Result{}, err
	}
	if _, err := scope.AcquireDataViewsLocked(e, refs); err != nil {
		e.Mu.Unlock()
		return Result{}, err
	}
	var source *exec.Source
	if b.CTESelectBodies {
		source, err = e.CaptureQuerySourcesRelock(scope, b.QuerySources, true)
		if err != nil {
			e.Mu.Unlock()
			return Result{}, err
		}
		// A SELECT CTE owns a separate invocation from each command's input.
		// Select and bridge that actual owner before any producer or effect,
		// without holding Engine.mu while source selection may execute code.
		e.Mu.Unlock()
		err = exec.SelectQuerySources(scope.Op.Context(), source)
		if err == nil {
			source = view.FreezeWriteSources(source, b.QuerySources, scope.authority, HostOf(scope))
		}
		if err != nil {
			source.Close()
			return Result{}, err
		}
		e.Mu.Lock()
		if err = scope.RefreshRelationGrantsLocked(); err == nil {
			err = scope.Op.Context().Err()
		}
		if err != nil {
			e.Mu.Unlock()
			source.Close()
			return Result{}, err
		}
	} else {
		// Completed modifiers need only a lifetime/authority header, not a
		// second physical capture of every command's own input sources.
		if scope.authority == nil {
			scope.authority = &exec.Authority{Host: HostOf(scope), RoutineCatalog: admitted.main.evaluation.Catalog}
		}
		source = &exec.Source{Kind: exec.SourceMaterialized, Flat: exec.FlatRows{Count: 1}, Authority: scope.authority, Locks: scope.QueryLockContext}
	}
	previousOwner := scope.cteInvocation
	owner := previousOwner
	findOwner := func(frame uint32) *exec.CTEInvocation {
		for current := owner; current != nil; current = current.Parent {
			if current.Frame == frame {
				return current
			}
		}
		return nil
	}
	addOwners := func(definitions []*plan.CTEDefinition) {
		for _, definition := range definitions {
			if findOwner(definition.Owner) != nil {
				continue
			}
			current := &exec.CTEInvocation{
				Frame:  definition.Owner,
				Parent: owner,
				State: exec.State{
					Source:     source,
					SourceMode: exec.SourceReusable,
					Parameters: parameters,
					Input:      scope.Input,
					Output:     scope.Output,
					Locking:    source.Locks != nil,
				},
			}
			current.State.RoutineInitialization = admitted.main.evaluation.RoutineInitialization
			current.State.CapturePlannerAdmission()
			current.State.Ctes = current
			owner = current
		}
	}
	addOwners(b.CTEs)
	for i := range commands {
		addOwners(commands[i].execution.binding.CTEs)
	}
	scope.cteInvocation = owner
	transferred := false
	defer func() {
		if transferred {
			scope.cteInvocation = previousOwner
			return
		}
		for current := owner; current != previousOwner; current = current.Parent {
			if err := current.Close(); failure == nil {
				failure = err
			}
			current.State.ReleaseMemberships()
		}
		if owner != previousOwner {
			failure = owner.State.FinishSources(failure)
		}
		source.Close()
		scope.cteInvocation = previousOwner
		if failure != nil {
			if result.Rows != nil {
				result.Rows.Close()
			}
			result = Result{}
		}
	}()
	previousDeferred, previousDeferredCommand := scope.triggers.deferProducers, scope.triggers.deferredCommand
	defer func() {
		scope.triggers.deferProducers, scope.triggers.deferredCommand = previousDeferred, previousDeferredCommand
	}()
	consumerEffects := dml.HasStatementTriggers(admitted.main.binding.Relation, dml.StatementEvents(admitted.main.binding, statement), stored.TriggerBefore)
	for i := range commands {
		binding := commands[i].execution.binding
		if dml.HasStatementTriggers(binding.Relation, dml.StatementEvents(binding, commands[i].statement), stored.TriggerBefore) ||
			dml.HasStatementTriggers(binding.Relation, stored.TriggerInsert|stored.TriggerUpdate|stored.TriggerDelete|stored.TriggerTruncate, stored.TriggerAfter) {
			consumerEffects = true
			break
		}
	}
	if consumerEffects {
		// Keep typed eager materialization, but let the existing CTE source
		// demand start modifiers and its EOF qualify their statement events.
		for i := range commands {
			command := &commands[i]
			commandOwner := findOwner(command.definition.Owner)
			if commandOwner == nil {
				e.Mu.Unlock()
				return Result{}, fmt.Errorf("stuntgres: missing admitted CTE owner")
			}
			if commandOwner.Producers == nil {
				commandOwner.Producers = make(map[*plan.CTEDefinition]*exec.CTEProducer)
			}
			producer := &exec.CTEProducer{
				MutationPending: true,
				Source: &exec.Source{
					Flat: exec.FlatRows{
						Width: len(command.definition.OutputSchema()),
					},
					Kind:      exec.SourceMaterialized,
					Authority: source.Authority,
					Host:      source.Host,
					Locks:     source.Locks,
				},
			}
			commandOwner.Producers[command.definition] = producer
			commandOwner.Order = append(commandOwner.Order, producer)
			producer.StartMutation = func() error {
				active, scratch, rule := scope.ActiveMutation, scope.ruleScratch(), scope.ruleAction
				deferred, deferredCommand := scope.triggers.deferProducers, scope.triggers.deferredCommand
				previousInvocation := scope.cteInvocation
				scope.cteInvocation = owner
				defer func() {
					scope.activateMutation(active)
					scope.installRuleScratch(scratch)
					scope.ruleAction = rule
					scope.triggers.deferProducers, scope.triggers.deferredCommand = deferred, deferredCommand
					scope.cteInvocation = previousInvocation
				}()
				scope.activateMutation(command.mutation)
				scope.installRuleScratch(command.scratch)
				scope.ruleAction = originalRuleAction
				if command.ruleOwner {
					scope.ruleAction = RuleActionScope{Auth: &command.execution.auth}
				}
				scope.triggers.deferProducers = command.execution.binding.Returning != nil
				scope.triggers.deferredCommand = scope.triggers.effectCommand
				start := 0
				if scope.afterTriggers != nil && scope.afterTriggers.frames[scope.triggers.effectCommand] != nil {
					start = len(scope.afterTriggers.frames[scope.triggers.effectCommand].producers)
				}
				e.Mu.Lock()
				output, err := e.executeAdmittedCommandAndUnlock(scope, command.statement, &command.execution, parameters, nil, nil, commandOwner, command.definition)
				if err != nil {
					return err
				}
				if err := dml.CompleteCTEMutation(commandOwner, command.definition, output.Count, output.Rows); err != nil {
					return err
				}
				if scope.afterTriggers != nil {
					if f := scope.afterTriggers.frames[scope.triggers.effectCommand]; f != nil && len(f.producers) > start {
						pending := slices.Clone(f.producers[start:])
						f.producers = f.producers[:start]
						producer.CompleteMutation = func() error {
							for _, event := range pending {
								if err := scope.qualifyAfterProducer(event); err != nil {
									return err
								}
							}
							return nil
						}
					}
				}
				e.Mu.Lock()
				err = scope.RefreshRelationGrantsLocked()
				e.Mu.Unlock()
				if err != nil {
					return err
				}
				return scope.Op.Context().Err()
			}
		}
	} else {
		for i := range commands {
			command := &commands[i]
			scope.triggers.deferProducers = false
			scope.ActiveMutation = command.mutation
			scope.installRuleScratch(command.scratch)
			scope.ruleAction = originalRuleAction
			if command.ruleOwner {
				scope.ruleAction = RuleActionScope{Auth: &command.execution.auth}
			}
			commandOwner := findOwner(command.definition.Owner)
			if commandOwner == nil {
				e.Mu.Unlock()
				return Result{}, fmt.Errorf("stuntgres: missing admitted CTE owner")
			}
			output, err := e.executeAdmittedCommandAndUnlock(scope, command.statement, &command.execution, parameters, nil, nil, commandOwner, command.definition)
			if err != nil {
				return Result{}, err
			}
			if err := dml.CompleteCTEMutation(commandOwner, command.definition, output.Count, output.Rows); err != nil {
				return Result{}, err
			}
			e.Mu.Lock()
			if err := scope.RefreshRelationGrantsLocked(); err != nil {
				e.Mu.Unlock()
				return Result{}, err
			}
			if err := scope.Op.Context().Err(); err != nil {
				e.Mu.Unlock()
				return Result{}, err
			}
		}
	}
	scope.activateMutation(main)
	scope.installRuleScratch(admitted.MainScratch)
	scope.ruleAction = originalRuleAction
	scope.triggers.deferProducers = false
	result, failure = e.executeAdmittedCommandAndUnlock(scope, statement, &admitted.main, parameters, creationStage, creationDescriptor, nil, nil)
	var finishModifiers func() error
	if consumerEffects {
		finishModifiers = func() error {
			// ExecutorFinish exhausts remaining auxiliaries individually,
			// including unreferenced modifiers and consumers stopped before EOF.
			for i := range commands {
				command := &commands[i]
				producer := findOwner(command.definition.Owner).Producers[command.definition]
				if producer.StartMutation != nil {
					start := producer.StartMutation
					producer.StartMutation = nil
					if err := start(); err != nil {
						return err
					}
				}
				if _, err := producer.Ensure(scope.Op.Context(), producer.Source.Flat.Count); err != nil {
					return err
				}
			}
			return nil
		}
	}
	routine := scope.sqlRoutineDemandOrZero()
	if failure == nil && result.Rows != nil && (routine.plCapture || routine.rows && !parser.HasModifyingCTE(statement)) {
		result.Rows = &exec.CTEOwnedRows{RowResult: result.Rows, Owner: owner, Previous: previousOwner, Source: source, Complete: finishModifiers}
		transferred = true
	}
	if failure == nil && !transferred && finishModifiers != nil {
		failure = finishModifiers()
	}
	return result, failure
}

func cteMutationReadLeaves(scope *StatementScope, b *analyze.Binding) []exec.Leaf {
	leaves := b.QuerySources
	rewrites := view.RuleCTEsOf(b.Rule.CTEs)
	for i := range scope.mutations {
		mutation := scope.mutations[i]
		if i == scope.ActiveMutation {
			mutation = scope.StatementMutation
		}
		if mutation.LockedRef.Domain() == nil || cteTargetReplacedByRewrite(b.CTEs, rewrites, mutation.Statement, i) {
			continue
		}
		if len(leaves) == len(b.QuerySources) {
			leaves = append([]exec.Leaf(nil), leaves...)
		}
		leaves = append(leaves, exec.Leaf{
			Ref:      mutation.LockedRef,
			Relation: mutation.LockedDescriptor.(*catalog.Relation),
			Only:     true,
		})
		leaves = append(leaves, mutation.InheritedTargets...)
	}
	if len(scope.mutations) == 0 && b.Ref.Domain() != nil {
		leaves = append(append([]exec.Leaf(nil), leaves...), exec.Leaf{Ref: b.Ref, Relation: b.Relation})
	}
	return leaves
}

func cteTargetReplacedByRewrite(
	definitions []*plan.CTEDefinition,
	rewrites map[*plan.CTEDefinition]*view.RuleCTECommand,
	statement parser.Statement,
	mutationIndex int,
) bool {
	if len(rewrites) == 0 {
		return false
	}
	for _, definition := range definitions {
		if definition.Statement != statement {
			continue
		}
		if rewrite := rewrites[definition]; rewrite != nil && rewrite.Mutation != mutationIndex {
			return true
		}
	}
	return false
}
