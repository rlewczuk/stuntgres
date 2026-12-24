package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
	"stuntgres/internal/util"
	"stuntgres/internal/workadmission"
)

type sqlRoutineAnalysis struct {
	definition     *proc.Definition
	name           string // Current qualifier; declaration/source payload stays immutable.
	descriptions   []Description
	statements     []parser.Statement   // Immutable invocation syntax shares retained occurrence keys.
	inputCollation sqltype.CollationRef // Quoted aggregate-support analysis context, not caller explicitness.
	plProcedure    *catalog.Procedure   // Session-private validator/first-use signature owner.
	plDiagnostic   string
	signature      proc.InvocationSignature
	plSpecialized  *catalog.Procedure
	plTemplates    *plRetainedTemplates // Simple expressions of the last compiled PL program.
	activation     *proc.Definition
}

// InvokeSQLRoutine runs a SQL-language routine body inside the statement.
func (h *statementHost) InvokeSQLRoutine(
	d *catalog.Procedure,
	frame *proc.Frame,
	resultUsage sqltype.Usage,
	inputCollation sqltype.CollationRef,
	assignmentPlanning, constantPlanning bool,
	accepted *exec.AcceptedDefaultInvocation,
	initialized exec.RoutineInitializationCall,
) (sqltype.Value, error) {
	admission, err := h.initializedSQLRoutineAdmission(d, initialized)
	if err != nil {
		return sqltype.Value{}, err
	}
	return h.scope().executeSQLRoutine(executeSQLRoutineInput{
		Procedure:          d,
		Frame:              frame,
		ResultUsage:        resultUsage,
		SupportOwner:       nil,
		InputCollation:     inputCollation,
		AssignmentPlanning: assignmentPlanning,
		ConstantPlanning:   constantPlanning,
		Values:             nil,
		Admission:          admission,
		Accepted:           accepted,
	})
}

func (h *statementHost) InvokeSQLRoutineSet(
	d *catalog.Procedure,
	frame *proc.Frame,
	resultUsage sqltype.Usage,
	collation sqltype.CollationRef,
	assignmentPlanning, constantPlanning bool,
	initialized exec.RoutineInitializationCall,
) ([]sqltype.Value, error) {
	var values []sqltype.Value
	admission, err := h.initializedSQLRoutineAdmission(d, initialized)
	if err != nil {
		return nil, err
	}
	_, err = h.scope().executeSQLRoutine(executeSQLRoutineInput{
		Procedure:          d,
		Frame:              frame,
		ResultUsage:        resultUsage,
		SupportOwner:       nil,
		InputCollation:     collation,
		AssignmentPlanning: assignmentPlanning,
		ConstantPlanning:   constantPlanning,
		Values:             &values,
		Admission:          admission,
		Accepted:           nil,
	})
	if err != nil {
		return nil, err
	}
	return values, nil
}

func (h *statementHost) initializedSQLRoutineAdmission(d *catalog.Procedure, call exec.RoutineInitializationCall) (sqlRoutineAdmission, error) {
	if h.scope().Engine().Sepgsql == nil {
		return explicitSQLRoutineAdmission, nil
	}
	if call.Site.Routine != d {
		return explicitSQLRoutineAdmission, fmt.Errorf("stuntgres: foreign initialized routine invocation")
	}
	if _, err := h.ValidateRoutineInitialization(call.Owner, call.Site); err != nil {
		return explicitSQLRoutineAdmission, err
	}
	return initializedSQLRoutineAdmission, nil
}

// InvokeAggregateRoutine supplies only the aggregate owner's support EXECUTE.
// SQL/PL/host bodies still run in the invoking scope, with its ordinary caller
// identity and relation rights.
func (h *statementHost) InvokeAggregateRoutine(
	ctx context.Context,
	d *catalog.Procedure,
	frame *proc.Frame,
	resultUsage sqltype.Usage,
	owner *catalog.Procedure,
	collation sqltype.CollationRef,
) (sqltype.Value, error) {
	s := h.scope()
	if ctx.Value(aggregateInvocationKey{}) != s {
		s.run.gateOnce.Do(func() { s.run.gate = make(chan struct{}, 1) })
		select {
		case s.run.gate <- struct{}{}:
		case <-ctx.Done():
			return sqltype.Value{}, ctx.Err()
		}
		defer func() { <-s.run.gate }()
		if err := ctx.Err(); err != nil {
			return sqltype.Value{}, err
		}
		saved := s.run.invocation
		s.run.invocation = context.WithValue(exec.SQLInvocationContext(util.DeactivateExecutionPause(workadmission.Suspend(ctx))), aggregateInvocationKey{}, s)
		defer func() { s.run.invocation = saved }()
	}
	return s.invokeSQLRoutine(d, frame, resultUsage, owner, collation, false, false, nil)
}

type aggregateInvocationKey struct{}

type sqlRoutineAdmission uint8

const (
	explicitSQLRoutineAdmission sqlRoutineAdmission = iota
	fdwValidatorAdmission
	initializedSQLRoutineAdmission
)

// invokeSQLRoutine borrows the admitted operation/transaction. It never acquires
// a driver connection, starts a root command, calls Finish or ends the operation.
func (parent *StatementScope) invokeSQLRoutine(
	d *catalog.Procedure,
	frame *proc.Frame,
	resultUsage sqltype.Usage,
	supportOwner *catalog.Procedure,
	inputCollation sqltype.CollationRef,
	assignmentPlanning, constantPlanning bool,
	values *[]sqltype.Value,
) (value sqltype.Value, err error) {
	return parent.executeSQLRoutine(executeSQLRoutineInput{
		Procedure:          d,
		Frame:              frame,
		ResultUsage:        resultUsage,
		SupportOwner:       supportOwner,
		InputCollation:     inputCollation,
		AssignmentPlanning: assignmentPlanning,
		ConstantPlanning:   constantPlanning,
		Values:             values,
		Admission:          explicitSQLRoutineAdmission,
		Accepted:           nil,
	})
}

// executeSQLRoutineInput carries the arguments of executeSQLRoutine.
type executeSQLRoutineInput struct {
	Procedure          *catalog.Procedure
	Frame              *proc.Frame
	ResultUsage        sqltype.Usage
	SupportOwner       *catalog.Procedure
	InputCollation     sqltype.CollationRef
	AssignmentPlanning bool
	ConstantPlanning   bool
	Values             *[]sqltype.Value
	Admission          sqlRoutineAdmission
	Accepted           *exec.AcceptedDefaultInvocation
}

// executeSQLRoutine shares descriptor validation, body authority and unwind.
// Catalog-selected FDW invocation omits only the explicit-call EXECUTE check.
func (parent *StatementScope) executeSQLRoutine(in executeSQLRoutineInput) (value sqltype.Value, err error) {
	d := in.Procedure
	inputCollation := in.InputCollation
	restoreRelations := parent.installNamedRelations(nil)
	defer restoreRelations()
	if err = parent.invocation.enter(); err != nil {
		return value, err
	}
	defer parent.invocation.leave()
	e := parent.Engine()
	environment := d
	e.Mu.Lock()
	if e.Sepgsql != nil && in.Admission == explicitSQLRoutineAdmission && in.SupportOwner == nil {
		e.Mu.Unlock()
		return value, fmt.Errorf("stuntgres: missing ordinary routine initialization receipt")
	}
	auth, err := parent.RoutineAuthorizationLocked()
	if err == nil {
		var current *catalog.Procedure
		if in.Accepted != nil {
			environment, current, err = in.Accepted.Validate(auth.routineAccess(), HostOf(parent), d)
			if err == nil {
				d = current
			}
		} else {
			current, err = routine.ValidateRoutineDescriptor(auth.Catalog, auth.Roles, d)
			if err == nil {
				d = current
				environment = current
			}
		}
		if err == nil {
			if in.SupportOwner != nil {
				current, failure := routine.ValidateRoutineDescriptor(auth.Catalog, auth.Roles, in.SupportOwner)
				if failure != nil {
					e.Mu.Unlock()
					return value, failure
				}
				auth.State.CurrentUser = current.Owner
			}
			if in.Admission == explicitSQLRoutineAdmission {
				err = auth.Check(
					access.Requirement{
						Object:         e.Catalog.Domain.Ref(auth.Catalog.Epoch(), d.Address()),
						Privileges:     authorization.ExecutePrivilege,
						RoutineACLOnly: in.SupportOwner != nil,
					},
				)
			}
		}
	}
	changes := parent.Catalog
	if changes == nil {
		changes = parent.Owner.Catalog
	}
	read := e.PrivateCatalogLocked(changes)
	if err == nil && inputCollation.ID != 0 {
		err = stored.ValidateUsageCollation(read, sqltype.Usage{Collation: inputCollation})
	}
	retained := PayloadOf(parent.Op.Session).sqlRoutines[d.Address()]
	e.Mu.Unlock()
	if err != nil {
		if d.Sepgsql != nil {
			return value, err
		}
		return value, exec.SQLRoutineStatementContext(err, d.Name(), 1)
	}
	if d.RoutineDefinition().Invocation != proc.OrdinaryInvocation {
		return value, &sqlstate.Error{
			Severity:            "ERROR",
			SeverityUnlocalized: "ERROR",
			Code:                "0A000",
			Message:             "trigger functions can only be called as triggers",
			Context:             fmt.Sprintf("compilation of PL/pgSQL function %q near line 1", d.Name()),
		}
	}
	if d.Strict {
		for _, argument := range in.Frame.Parameters {
			if argument.IsNull() {
				if err = parent.executionContext().Err(); err != nil {
					return value, err
				}
				return sqltype.Null(in.ResultUsage.Type), nil
			}
		}
	}
	previousAtomic := parent.invocation.atomic
	parent.invocation.atomic = previousAtomic ||
		d.RoutineKind != catalog.ProcedureRoutine ||
		d.SecurityDefiner ||
		d.Configuration != nil ||
		parent.plSubtransactionActive()
	defer func() { parent.invocation.atomic = previousAtomic }()
	leaveEnvironment, err := parent.enterRoutineEnvironment(environment)
	if err != nil {
		return value, err
	}
	defer func() { err = leaveEnvironment(err) }()
	leavePolicy := parent.activateRoutineCommandPolicy(d, in.ConstantPlanning)
	defer leavePolicy()
	stats := parent.beginStatsFunction(e.Catalog.Domain.Ref(read.Epoch(), d.Address()), statsFunctionLanguage(d), in.ConstantPlanning)
	defer util.FinishDeferred(&err, func(err error) error { return parent.finishStatsFunction(stats, err) })
	if d.Sepgsql != nil {
		return parent.invokeSepgsql(d, in.Frame, in.ResultUsage)
	}
	if d.Host != nil {
		if d.Host.Layout.Procedure {
			scalar, failure := parent.invokeHostRoutine(d, in.Frame, catalog.HostResultUsage(d.Host.Layout), auth)
			if failure != nil {
				return value, failure
			}
			return d.Host.WrapResult(parent.executionContext(), scalar, in.ResultUsage, parent.Input, parent.Output)
		}
		return parent.invokeHostRoutine(d, in.Frame, in.ResultUsage, auth)
	}
	if d.RoutineDefinition().Kind == proc.PLpgSQLBody {
		return parent.invokePLRoutineSpecialized(d, in.Frame, read, inputCollation, in.ResultUsage, in.Values)
	}
	// SQL-language body utilities run in an atomic query context, even when
	// the procedure's outer CALL was non-atomic. The invocation defer restores
	// the caller's policy on every exit; direct PL CALL/DO chains bypass this.
	parent.invocation.atomic = true
	statements := d.SQL.Statements
	// The invocation-analysis owner distinguishes initial body validation from
	// subsequent reached-command reanalysis, independently of source provenance.
	initializing := retained.definition != d.SQL
	if d.SQL.Standard {
		// SQL-standard bodies retain their creation-analyzed parameter semantics.
		inputCollation = sqltype.CollationRef{}
	}
	var program *stored.RoutineProgram
	if d.SQL.Standard {
		program, err = stored.RoutineProgramOf(d)
		if err != nil {
			return value, err
		}
	} else if retained.definition == d.SQL {
		statements = retained.statements
	} else {
		// Parse once for this invocation-analysis owner. Reusing immutable syntax
		// preserves the pointer-keyed source/target occurrence manifest; command
		// analysis still happens only as each command is reached.
		statements, err = parser.ParseWithOptions(
			d.SQL.Source,
			parser.Options{StandardConformingStrings: true, ClosedRoutineFormals: true, FormalCount: len(d.SQL.Inputs)},
		)
		if err != nil {
			return value, sqlRoutineInitializationError(err, d, nil, 0)
		}
	}
	if len(statements) == 0 && !d.SQL.Void() {
		name, failure := CaptureTypeDiagnosticName(auth)
		if failure == nil {
			failure = SQLRoutineFinalError(in.ResultUsage, name)
		}
		return value, exec.SQLRoutineStatementContext(failure, d.Name(), 1)
	}
	signature := proc.InvocationSignature{Inputs: in.Frame.Inputs, Result: in.ResultUsage}
	if retained.definition != d.SQL ||
		retained.name != d.Name() ||
		retained.inputCollation != inputCollation ||
		!retained.signature.Equal(signature) ||
		len(retained.descriptions) != len(statements) {
		retained = sqlRoutineAnalysis{
			definition:     d.SQL,
			name:           d.Name(),
			statements:     statements,
			descriptions:   make([]Description, len(statements)),
			inputCollation: inputCollation,
			signature:      signature,
		}
		retained.activation, err = d.SQL.Specialize(signature)
		if err != nil {
			return value, exec.SQLRoutineStatementContext(err, d.Name(), 1)
		}
	}
	value = sqltype.Null(in.ResultUsage.Type)
	live := routineLive{parent: parent.invocation.live, sqlName: d.Name()}
	parent.invocation.live = &live
	defer func() { parent.invocation.live = live.parent; live = routineLive{} }()
	for i, statement := range statements {
		live.statement = i + 1
		terminal := i == len(statements)-1 && !d.SQL.Void()
		binding := initializing
		value, err = parent.executeSQLRoutineCommand(
			d,
			retained.activation,
			program,
			in.Frame,
			statement,
			i,
			terminal,
			read,
			&retained.descriptions[i],
			in.ResultUsage,
			inputCollation,
			in.AssignmentPlanning,
			in.Values,
			&binding,
		)
		if err != nil {
			// Classify a genuine user cancel while the reached SQL frame still
			// owns its context. Aggregate support also retains its statement
			// timer frame; caller/sibling cancellation remains an ordinary error.
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				cause := context.Cause(parent.Op.Context())
				if cause == session.UserCancelCause || parent.run.invocation != nil && errors.Is(cause, session.StatementTimeoutCause) {
					err = parent.Op.CommandError(err)
				}
			}
			var diagnostic *sqlstate.Error
			var terminalFailure *sqlRoutineTerminalError
			terminalResult := terminal && errors.As(err, &terminalFailure) && terminalFailure.definition == retained.activation
			if initializing && errors.As(err, &diagnostic) && (binding && diagnostic.Position != "" || terminalResult) {
				return value, sqlRoutineInitializationError(err, d, statements, i+1)
			}
			return value, exec.SQLRoutineStatementContext(err, d.Name(), i+1)
		}
	}
	e.Mu.Lock()
	if PayloadOf(parent.Op.Session).sqlRoutines == nil {
		PayloadOf(parent.Op.Session).sqlRoutines = make(map[ids.ObjectAddress]sqlRoutineAnalysis)
	}
	PayloadOf(parent.Op.Session).sqlRoutines[d.Address()] = retained
	e.Mu.Unlock()
	return value, nil
}

// Initialization errors refer to the retained body, not the caller's SQL. Own
// configuration/security and procedure calls use statement/startup validation
// rather than the scalar function inlining context.
func sqlRoutineInitializationError(err error, d *catalog.Procedure, statements []parser.Statement, ordinal int) error {
	var diagnostic *sqlstate.Error
	if !errors.As(err, &diagnostic) {
		return err
	}
	next := *diagnostic
	if next.Position != "" {
		next.InternalPosition, next.InternalQuery = next.Position, d.SQL.Source
		next.Position = ""
	}
	phase := "during startup"
	if ordinal != 0 {
		phase = "statement " + strconv.Itoa(ordinal)
	}
	if d.RoutineKind == catalog.FunctionRoutine &&
		!d.SecurityDefiner &&
		d.Configuration == nil &&
		!d.SQL.ReturnsSet &&
		d.SQL.Result.Type.ID() != sqltype.Record &&
		!d.SQL.Result.Type.BaseType().IsComposite() &&
		(ordinal == 0 || len(statements) == 1) {
		phase = "during inlining"
		var terminalFailure *sqlRoutineTerminalError
		if ordinal != 0 && errors.As(err, &terminalFailure) && !terminalFailure.simple {
			phase = "statement " + strconv.Itoa(ordinal)
		}
	}
	frame := "SQL function " + strconv.Quote(d.Name()) + " " + phase
	if next.Context != "" {
		next.Context += "\n"
	}
	next.Context += frame
	return sqlstate.WithDiagnostic(err, &next)
}

func (s *StatementScope) executeSQLRoutineCommand(
	d *catalog.Procedure,
	activation *proc.Definition,
	program *stored.RoutineProgram,
	frame *proc.Frame,
	statement parser.Statement,
	index int,
	terminal bool,
	read catalog.Read,
	retained *Description,
	resultUsage sqltype.Usage,
	inputCollation sqltype.CollationRef,
	assignmentPlanning bool,
	values *[]sqltype.Value,
	initializing *bool,
) (value sqltype.Value, err error) {
	if err := s.parallelExecutionEligibility(statement); err != nil {
		return value, err
	}
	noticeStart := len(s.Op.Notices)
	defer func() {
		if noticeStart != len(s.Op.Notices) {
			s.appendNoticeContext(noticeStart, exec.SQLRoutineStatementFrame(d.Name(), index+1))
		}
	}()
	restore := s.ActivateSQLRoutine(frame.Inputs, read)
	defer func() { err = restore(err) }()
	finishCommand, err := s.BeginRoutineCommand()
	if err != nil {
		return value, err
	}
	defer util.FinishDeferred(&err, finishCommand)
	r := s.sqlRoutineDemand()
	r.definition, r.terminal = activation, terminal
	r.name = d.Name()
	r.assignmentPlanning = assignmentPlanning
	r.inputCollation = inputCollation
	_, selecting := statement.(*parser.Select)
	r.scalar, r.result = terminal && selecting && values == nil, resultUsage
	e := s.Engine()
	if err := s.routineUtilityEligibility(statement); err != nil {
		return value, err
	}
	if _, transaction := statement.(*parser.TransactionControl); transaction {
		return value, sqlstate.New("0A000", session.StatementTraits(statement).RoutineCommandTag()+" is not allowed in an SQL function")
	}
	if _, savepoint := statement.(*parser.SavepointControl); savepoint {
		return value, sqlstate.New("0A000", session.StatementTraits(statement).RoutineCommandTag()+" is not allowed in an SQL function")
	}
	if err := s.utilityEligibility(statement); err != nil {
		return value, err
	}
	if tag, eligible := session.StatementTraits(statement).EventCommand(); eligible {
		previous, beginErr := s.BeginEventCommand(tag)
		if beginErr != nil {
			return value, beginErr
		}
		defer util.FinishDeferred(&err, func(err error) error { return s.FinishEventCommand(previous, err) })
	}
	if program != nil {
		if err = s.admitSQLRoutineCommand(d, program, index); err != nil {
			return value, err
		}
	} else {
		if retained.Analysis != nil {
			description := *retained
			s.Expected = &description
		}
		if err = s.AcquireRelation(statement, true); err != nil {
			return value, err
		}
		if s.Expected == nil {
			description, describeErr := e.describeOperation(s, statement)
			if describeErr != nil {
				return value, describeErr
			}
			s.Expected = &description
		}
	}
	// The accepted command owns arity. Its formal frame is still available to
	// genuinely parameterized bindings, but must not leak into utility commands.
	count := 0
	if program != nil {
		count = s.sqlRoutineDemandOrZero().binding.Parameters.Count
	} else {
		count = s.Expected.Parameters.Count
	}
	*initializing = false
	result, err := e.executeStatement(
		s,
		statement,
		count,
		func(_ context.Context, _ analyze.ParameterInfo, dst []sqltype.Value, _ sqltype.InputEnvironment) error {
			copy(dst, frame.Parameters)
			return nil
		},
	)
	if err != nil {
		return value, err
	}
	value = sqltype.Null(resultUsage.Type)
	if result.Rows != nil {
		defer func() {
			closeErr := result.Rows.Close()
			if err == nil {
				err = closeErr
			}
		}()
		if terminal {
			row := make([]sqltype.Value, len(result.Rows.Schema()))
			for {
				present, nextErr := result.Rows.Next(s.executionContext(), row)
				if nextErr != nil {
					return value, nextErr
				}
				if !present {
					break
				}
				value, err = s.sqlRoutineDemandOrZero().resultPlan.Apply(s.executionContext(), row, s.Input, s.Output)
				if err != nil {
					return value, err
				}
				if values == nil {
					break
				}
				*values = append(*values, value)
			}
		}
	}
	for _, rows := range result.RowSets {
		if closeErr := rows.Close(); err == nil {
			err = closeErr
		}
	}
	if s.Expected != nil {
		*retained = *s.Expected
	}
	return value, err
}

// Frozen commands enter the incumbent checked-command admission path. No SQL
// rendering, parsing or name/overload selection occurs during invocation.
func (s *StatementScope) admitSQLRoutineCommand(d *catalog.Procedure, program *stored.RoutineProgram, index int) error {
	e := s.Engine()
	e.Mu.Lock()
	action, auth, b, err := s.captureSQLRoutineCommandLocked(d, program, index)
	var commands view.RuleProgram
	if err == nil {
		commands = view.RuleProgram{Commands: []view.RuleCommand{{Syntax: action.Syntax(), Binding: b, Auth: auth}}}
		err = stored.VisitRuleModifiers(b, func(definition *plan.CTEDefinition, mutation *analyze.Binding) error {
			commands.Commands = append(commands.Commands, view.RuleCommand{Syntax: definition.Statement, Binding: *mutation, Auth: auth})
			return nil
		})
	}
	var refs []ids.ObjectRef
	if err == nil {
		refs, err = e.admitRuleCommandsRelock(s, action.Syntax(), &commands)
	}
	if err == nil && len(commands.Commands) > 1 {
		refs, err = s.admitSQLRoutineCTETargetsRelock(&commands, refs)
	}
	if err == nil && len(refs) != 0 {
		_, err = s.AcquireDataViewsLocked(e, refs)
	}
	if err == nil {
		s.installSQLRoutineCommandLocked(action, commands)
	}
	e.Mu.Unlock()
	return err
}

// captureSQLRoutineCommandLocked checks that the frozen command still matches
// the routine body, authorizes it and refreshes its binding and rule sources
// against the current catalog.
func (s *StatementScope) captureSQLRoutineCommandLocked(
	d *catalog.Procedure,
	program *stored.RoutineProgram,
	index int,
) (stored.RuleAction, AuthorizationView, analyze.Binding, error) {
	if index < 0 || index >= program.Len() || index >= len(d.SQL.Statements) || program.Action(index).Syntax() != d.SQL.Statements[index] {
		return stored.RuleAction{}, AuthorizationView{}, analyze.Binding{}, fmt.Errorf("stuntgres: mismatched SQL-standard command capture")
	}
	auth, err := s.statementAuthorizationLocked(program.Action(index).Syntax())
	if err != nil {
		return stored.RuleAction{}, AuthorizationView{}, analyze.Binding{}, err
	}
	if err = program.ValidateAction(auth.Catalog, index); err != nil {
		return stored.RuleAction{}, AuthorizationView{}, analyze.Binding{}, err
	}
	action := program.Action(index)
	b := action.Binding()
	if b.Relation != nil {
		current, ok := auth.Catalog.Relation(b.Ref.Address)
		if !ok {
			return stored.RuleAction{}, AuthorizationView{}, analyze.Binding{}, ids.ErrCatalogReplaced
		}
		b, err = stored.RefreshRuleBinding(auth.Catalog, b, current)
		if err != nil {
			return stored.RuleAction{}, AuthorizationView{}, analyze.Binding{}, err
		}
		b.Storage = auth.StorageLocked(b.Ref.Address)
	}
	err = stored.ValidateRoutineCallIdentities(auth.Catalog, b)
	if err != nil {
		return stored.RuleAction{}, AuthorizationView{}, analyze.Binding{}, err
	}
	b, err = view.RefreshRuleSources(auth, b)
	if err == nil {
		b, err = view.RefreshRuleActionCTEs(auth, b)
	}
	if err == nil {
		b, err = s.lowerSQLRoutineWritesLocked(auth, action.Syntax(), b)
	}
	if err != nil {
		return stored.RuleAction{}, AuthorizationView{}, analyze.Binding{}, err
	}
	if err := s.routineReadOnlyEligibility(action.Syntax(), auth.Catalog, b.QuerySources, b.Query); err != nil {
		return stored.RuleAction{}, AuthorizationView{}, analyze.Binding{}, err
	}
	return action, auth, b, nil
}

// lowerSQLRoutineWritesLocked lowers the command's writes through views, and
// gives the sources that the views add their storage and their reader.
func (s *StatementScope) lowerSQLRoutineWritesLocked(auth AuthorizationView, syntax parser.Statement, b analyze.Binding) (analyze.Binding, error) {
	e := s.Engine()
	b, err := view.LowerRoutineWrites(&e.Catalog.Owner, auth, syntax, b)
	if err != nil {
		return b, err
	}
	if b.ViewWrite != nil {
		if err := e.attachViewWriteSourcesLocked(s, &b); err != nil {
			return b, err
		}
	}
	return b, stored.VisitRuleModifiers(b, func(_ *plan.CTEDefinition, mutation *analyze.Binding) error {
		if mutation.ViewWrite == nil {
			return nil
		}
		return e.attachViewWriteSourcesLocked(s, mutation)
	})
}

// sqlRoutineOwnSources returns the sources of the command itself: execution
// adds those of the views that it writes through, as for any statement.
func sqlRoutineOwnSources(commands []view.RuleCommand) []exec.Leaf {
	own := commands[0].Binding.QuerySources
	for _, command := range commands {
		if w := view.ViewWriteOf(command.Binding.ViewWrite); w != nil {
			own = own[:min(len(own), len(w.Logical.QuerySources))]
		}
	}
	return slices.Clip(own)
}

// installSQLRoutineCommandLocked installs the admitted command's scratch (a
// single command only) and its binding for the routine body.
func (s *StatementScope) installSQLRoutineCommandLocked(action stored.RuleAction, commands view.RuleProgram) {
	b := commands.Commands[0].Binding
	if len(commands.Commands) == 1 {
		physical := view.PhysicalBinding(b)
		s.installRuleScratch(
			newCommandState(
				StatementMutation{Statement: action.Syntax()},
				physical.Ref,
				physical.Relation,
				physical.Storage,
				view.ViewWriteOf(b.ViewWrite),
				sqlRoutineOwnSources(commands.Commands),
			),
		)
	}
	s.sqlRoutineDemand().binding = &b
}

// Query demand is selected before opening producers. Sort/aggregate semantics
// remain query-owned; only unnecessary later projected output is not requested.
func finalizeSQLRoutineQuery(
	ctx context.Context,
	root plan.Node,
	source *exec.Source,
	parameters []sqltype.Value,
	scalar bool,
) (rows exec.RowResult, count int, err error) {
	defer source.Close()
	defer func() {
		finishErr := exec.FinishForeignSources(ctx, source)
		if err == nil {
			err = finishErr
		}
	}()
	project, ok := root.(*plan.ProjectNode)
	if !ok {
		return nil, 0, fmt.Errorf("invalid SQL routine projection")
	}
	if scalar && len(project.Schema()) != 1 {
		return nil, 0, fmt.Errorf("invalid scalar SQL routine projection")
	}
	exec.AdmitScan(root, source)
	state := exec.State{
		Source:     source,
		SourceMode: exec.SourceReusable,
		Parameters: parameters,
		Locking:    source.Locks != nil,
		HashFilter: exec.HashQueryFilter(root),
	}
	state.CapturePlannerAdmission()
	defer state.ReleaseMemberships()
	if scope := ScopeOf(source.LiveHost()); scope != nil {
		state.Input, state.Output = scope.Input, scope.Output
	}
	stage, err := exec.OpenQueryProjectStage(ctx, &state, project)
	if err != nil {
		return nil, 0, err
	}
	defer func() {
		closeErr := stage.Close()
		if err == nil {
			err = closeErr
		}
	}()
	row := make([]sqltype.Value, len(project.Schema()))
	present, err := stage.NextProjected(ctx, row)
	if err != nil {
		return nil, 0, err
	}
	if present {
		count = 1
	}
	result := exec.NewFinalRows(project.Schema(), count)
	result.Output = state.Output
	if present {
		result.Values = row
	}
	return result, count, nil
}

var _ expr.Composite = plan.SQLRoutineExpr{}
