package core

import (
	"maps"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"

	"stuntgres/internal/sqlstate"
)

// RuleActionScope is the rule-owner authority of the rule action command now
// executing; nil auth means no rule action is active. Command switches save
// and restore it as one unit.
type RuleActionScope struct {
	Auth *AuthorizationView
}

// Only command-local target/source scratch changes. Publication, the operation,
// parameter frame, original signature, snapshot frontier and budget remain owned
// by the original StatementScope and its one WriteStage/Finish.
func (s *StatementScope) ruleScratch() commandState {
	return s.commandState
}
func (s *StatementScope) installRuleScratch(c commandState) {
	s.commandState = c
}

func (e *Engine) executeRuleProgramAndUnlock(
	scope *StatementScope,
	stmt parser.Statement,
	b analyze.Binding,
	auth AuthorizationView,
	parameters []sqltype.Value,
	candidate Description,
) (Result, error) {
	scope.stmtStats.statementStatsPlanStart()
	program, err := e.expandRuleProgramLocked(scope, stmt, b, auth)
	var refs []ids.ObjectRef
	if err == nil {
		refs, err = e.admitRuleCommandsRelock(scope, stmt, &program)
	}
	e.Mu.Unlock()
	if err != nil {
		return Result{}, err
	}
	scope.RoutineAuth = auth
	original := scope.ruleScratch()
	captureOwner := program.Returning
	if captureOwner < 0 {
		captureOwner = program.Count
	}
	originalMutation := scope.ActiveMutation
	originalWrites, originalDeletes := scope.OwnWrites, scope.OwnDeletes
	var originalView *visibility.View
	defer func() {
		scope.installRuleScratch(original)
		scope.ActiveMutation = originalMutation
		scope.OwnWrites, scope.OwnDeletes = originalWrites, originalDeletes
		if originalView != nil && scope.View != originalView {
			originalView.Release()
		}
	}()
	result := Result{}
	failed := true
	defer func() {
		if failed {
			if result.Rows != nil {
				result.Rows.Close()
			}
			for _, rows := range result.RowSets {
				rows.Close()
			}
		}
	}()
	admitted := make([]admittedCTEProgram, len(program.Commands))
	policies := make([][]*rowSecurityProgram, len(program.Commands))
	captures := &exec.FoldCaptureCandidate{}
	if candidate.FoldPlanning != nil {
		captures = candidate.FoldPlanning.Group
	}
	for i, command := range program.Commands {
		if err := scope.Op.Context().Err(); err != nil {
			return Result{}, err
		}
		physical := view.PhysicalBinding(command.Binding)
		commandAuth := ruleAuthorizationOf(command.Auth)
		action := newCommandState(
			StatementMutation{Statement: command.Syntax},
			physical.Ref,
			physical.Relation,
			physical.Storage,
			view.ViewWriteOf(command.Binding.ViewWrite),
			command.Binding.QuerySources,
		)
		action.ruleAction = RuleActionScope{Auth: &commandAuth}
		scope.installRuleScratch(action)
		// Preparation saves this command's scratch for execution. Only the
		// designated result provider inherits the original capture policy.
		if i == captureOwner {
			scope.Command.Capture = original.Command.Capture
		}
		evaluation := exec.Context{
			EvalStatement: exec.EvalStatement{
				Context:                  scope.Op.Context(),
				Parameters:               parameters,
				Host:                     HostOf(scope),
				Catalog:                  commandAuth.Catalog,
				Input:                    scope.Input,
				Output:                   scope.Output,
				FoldCaptures:             captures,
				PlanStaticOperators:      true,
				SpecializeRuleParameters: true,
			},
		}
		first := len(scope.rls.programs)
		e.Mu.Lock()
		if _, err := e.admitCTECommandsAndUnlock(scope, command.Syntax, command.Binding, commandAuth, parameters, evaluation, nil, nil, &admitted[i]); err != nil {
			return Result{}, err
		}
		policies[i] = scope.rls.programs[first:]
		holdPolicySources(policies[i], true)
	}
	scope.stmtStats.statementStatsPlanBuilt()
	e.Mu.Lock()
	foldErr := e.publishFoldAttemptLocked(scope, auth, captures)
	e.Mu.Unlock()
	if foldErr != nil {
		return Result{}, foldErr
	}
	if bind := scope.protocolOrZero().bind; bind != nil {
		if err := bind.AcceptFolds(captures); err != nil {
			return Result{}, err
		}
		scope.stmtStats.transferStatementStatsPlanningBind(bind)
		failed = false
		return Result{}, nil
	}
	scope.stmtStats.statementStatsPlanAccepted()
	if len(program.Commands) == 0 && scope.stmtStats.frame != nil {
		// Rewrite suppression constructed a valid empty program, but no
		// executor ran. Its empty Result is not an execution completion.
		scope.stmtStats.frame.reported = true
	}
	if len(refs) != 0 {
		scope.installRuleScratch(original)
		scope.ActiveMutation = originalMutation
		e.Mu.Lock()
		err := scope.acquireProgramViewLocked(e, refs)
		e.Mu.Unlock()
		if err != nil {
			return Result{}, err
		}
	}
	originalView = scope.View
	for i, command := range program.Commands {
		if err := scope.Op.Context().Err(); err != nil {
			return Result{}, err
		}
		holdPolicySources(policies[i], false)
		scope.ActiveMutation = admitted[i].MainMutation
		scope.installRuleScratch(admitted[i].MainScratch)
		// Immutable prefix roots are visible to this program only. No owner merge
		// or newer committed frontier is introduced between actions.
		if originalView != nil {
			data := *originalView.Data()
			data.Own = maps.Clone(originalWrites)
			if data.Own == nil && len(scope.Stage.Rows) != 0 {
				data.Own = make(map[ids.ObjectAddress][]storage.RowVersion, len(scope.Stage.Rows))
			}
			for address, rows := range scope.Stage.Rows {
				data.Own[address] = visibility.MergePrivateRows(originalWrites[address], rows, scope.Stage.Replacing)
			}
			data.Deleted = visibility.MergeDeletions(originalDeletes, scope.Stage.Deletes)
			if scope.View != originalView {
				scope.View.Release()
			}
			scope.View = visibility.NewView(&data)
			scope.OwnWrites, scope.OwnDeletes = data.Own, data.Deleted
		}
		e.Mu.Lock()
		// The previous actions ran after this one was prepared.
		admitted[i].startConflicts(ids.VersionID(e.Storage.VersionFrontier()))
		output, err := e.executeAdmittedCTECommandsAndUnlock(scope, command.Syntax, &admitted[i], parameters, nil, nil)
		if err != nil {
			if output.Rows != nil {
				output.Rows.Close()
			}
			for _, rows := range output.RowSets {
				rows.Close()
			}
			return Result{}, err
		}
		if i == program.Count {
			result.Count = output.Count
		}
		if output.Rows != nil {
			if command.Binding.Returning != nil && (i == program.Returning || i == program.Count) {
				result.Rows = output.Rows
			} else if _, selecting := command.Syntax.(*parser.Select); selecting && b.Returning == nil && scope.Expected == nil {
				result.RowSets = append(result.RowSets, output.Rows)
			} else {
				output.Rows.Close()
			}
		}
		for _, rows := range output.RowSets {
			if b.Returning == nil && scope.Expected == nil {
				result.RowSets = append(result.RowSets, rows)
			} else {
				rows.Close()
			}
		}
	}
	failed = false
	return result, nil
}

// expandRuleProgramLocked rewrites the statement through its rules and checks
// the resulting program: read-only transaction, CTE normalization, row
// security and the ACLs of the statement and of every rule action.
func (e *Engine) expandRuleProgramLocked(scope *StatementScope, stmt parser.Statement, b analyze.Binding, auth AuthorizationView) (view.RuleProgram, error) {
	program := view.RuleProgram{Count: -1, Returning: -1}
	count, err := view.RuleRewriter{CatalogOwner: &e.Catalog.Owner}.ExpandLocked(auth, stmt, b, nil, &program)
	if err != nil {
		return view.RuleProgram{}, err
	}
	program.Count = count
	if tag := session.StatementTraits(stmt).ModifyingTag(); scope.Op.EffectiveReadOnly() && tag != "" && !temporaryDataTarget(auth, &b, stmt) {
		return view.RuleProgram{}, sqlstate.New("25006", "cannot execute "+tag+" in a read-only transaction")
	}
	for i := range program.Commands {
		command := &program.Commands[i]
		if err := view.NormalizeRuleCTEsLocked(&e.Catalog.Owner, command.Auth, command.Syntax, &command.Binding); err != nil {
			return view.RuleProgram{}, err
		}
	}
	if err := view.CheckRowSecurityRuleProgram(scope.RowSecurity, auth.View, b, program); err != nil {
		return view.RuleProgram{}, err
	}
	// Empty suppression has no executor. Nonempty actions retain caller ACL
	// obligations, after every original/action row-security rewrite guard.
	if len(program.Commands) != 0 {
		if err := analyze.CheckBinding(auth, b, stmt); err != nil {
			return view.RuleProgram{}, err
		}
	}
	for i := range program.Commands {
		command := &program.Commands[i]
		if err := analyze.CheckBinding(ruleAuthorizationOf(command.Auth), command.Binding, command.Syntax); err != nil {
			return view.RuleProgram{}, err
		}
	}
	return program, nil
}
