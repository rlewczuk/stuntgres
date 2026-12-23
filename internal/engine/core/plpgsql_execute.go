package core

import (
	"context"
	"fmt"
	"slices"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"

	"stuntgres/internal/sqlstate"
)

// All three finite handler routes reach this entry, not a scalar
// pseudo-interface. The caller owns routine admission, depth and root operation;
// this entry publishes the routine's diagnostic identity around the walk.
func (s *StatementScope) invokePLRoutine(
	d *catalog.Procedure,
	input *proc.Frame,
	read catalog.Read,
	collation sqltype.CollationRef,
	values *[]sqltype.Value,
) (sqltype.Value, error) {
	restoreRelations := s.installNamedRelations(nil)
	defer restoreRelations()
	if d.SQL.PL == nil {
		e := s.Engine()
		e.Mu.Lock()
		auth, err := s.RoutineAuthorizationLocked()
		if err == nil {
			d, err = e.PreparePLRoutineLocked(s.Op, auth, d)
		}
		e.Mu.Unlock()
		if err != nil {
			return sqltype.Value{}, err
		}
	}
	identity, err := s.plDiagnosticIdentityFor(d, read)
	if err != nil {
		return sqltype.Value{}, err
	}
	defer s.pushPLDiagnostic(identity)()
	if err := s.refreshPLPresentation(); err != nil {
		return sqltype.Value{}, err
	}
	run := s.newPLRun(d, nil, read)
	run.Values = values
	return run.Invoke(input, collation)
}

// Admission and the real executor handoff are shared by scalar expressions and
// bound-argument row projections. Destinations never participate in binding the
// argument projection, so every output is evaluated before formal conversion.
func (s *StatementScope) executePLExpressionQuery(f *proc.PLFrame, statement *parser.Select, assignment *analyze.PLAssignment) (Result, error) {
	previousAtomic := s.invocation.atomic
	s.invocation.atomic = true
	defer func() { s.invocation.atomic = previousAtomic }()
	// PL scalar cardinality is checked by its consumer, not SQL functions'
	// one-column first-row demand. Only plArgumentRow requests a first row.
	r := s.sqlRoutineDemand()
	r.scalar = false
	r.plPlanning = true
	r.assignment = assignment
	admission := statement
	if assignment != nil && assignment.Raw != nil {
		copy := *statement
		copy.Targets = append(slices.Clone(statement.Targets), assignment.Raw)
		admission = &copy
	}
	if err := s.AcquireRelation(admission, true); err != nil {
		return Result{}, &proc.PLExpressionPlanningError{Err: err}
	}
	if admission != statement {
		s.QueryLockAdmission.SelectQuery = statement
		if root := s.QueryLockAdmission.Queries[admission]; root != nil {
			root.SelectQuery = statement
			s.QueryLockAdmission.Queries[statement] = root
		}
	}
	result, err := s.Engine().executeStatement(
		s,
		statement,
		f.Program.FormalCount,
		func(_ context.Context, _ analyze.ParameterInfo, dst []sqltype.Value, _ sqltype.InputEnvironment) error {
			for i := range dst {
				dst[i] = f.Parameter(i)
			}
			return nil
		},
	)
	s.publishPLTemplate(r.plTemplate)
	if err != nil {
		if routine := s.sqlRoutineDemandOrZero(); routine.plTemplate != nil && routine.plTemplate.hit {
			// PostgreSQL runs a planned simple expression without its SPI query
			// callback, so no failure after the reuse is a planning failure.
			if _, reached := err.(*proc.PLExpressionExecutionError); !reached {
				err = &proc.PLExpressionExecutionError{Err: err, Simple: !routine.plExpressionFallback}
			}
			return Result{}, err
		}
		if s.sqlRoutineDemandOrZero().plPlanning {
			return Result{}, &proc.PLExpressionPlanningError{Err: err}
		}
		return Result{}, err
	}
	return result, nil
}

// evaluatePLSite evaluates an expression site of the compiled program, reusing
// its analysis. The statement must belong to the program: its address is the key.
func (s *StatementScope) evaluatePLSite(
	f *proc.PLFrame,
	statement *parser.Select,
	read catalog.Read,
	assignment *analyze.PLAssignment,
	span parser.PLExpression,
	origin plNoticeOrigin,
) (sqltype.Value, sqltype.Usage, bool, error) {
	live := s.invocation.live
	if live == nil || live.host == nil || live.host.run.Frame != f {
		return s.evaluatePLExpression(f, statement, read, assignment, span, origin, nil)
	}
	e := s.Engine()
	e.Mu.Lock()
	use := &plTemplateUse{set: live.host.templatesLocked(f), site: statement}
	e.Mu.Unlock()
	if assignment == nil {
		if value, usage, done, err := s.evaluatePLDirect(f, use, origin); done {
			return value, usage, err == nil, err
		}
	}
	return s.evaluatePLExpression(f, statement, read, assignment, span, origin, use)
}

func (s *StatementScope) evaluatePLExpression(
	f *proc.PLFrame,
	statement *parser.Select,
	read catalog.Read,
	assignment *analyze.PLAssignment,
	span parser.PLExpression,
	origin plNoticeOrigin,
	use *plTemplateUse,
) (value sqltype.Value, usage sqltype.Usage, present bool, err error) {
	if live := s.invocation.live; live != nil && origin.action != "" {
		previous := live.origin
		live.origin = proc.PLOrigin{Position: origin.position, Action: origin.action}
		defer func() { live.origin = previous }()
	}
	noticeStart := len(s.Op.Notices)
	restore := s.ActivateSQLRoutine(nil, read)
	defer func() {
		err = restore(err)
		s.appendPLNoticeContext(noticeStart, origin)
	}()
	// Reentry belongs to the operation and the immutable expression SITE, never
	// to a shared program or every invocation of a recursive routine.
	for active := s.invocation.expression; active != nil; active = active.parent {
		if active.site == statement {
			s.sqlRoutineDemand().plExpressionFallback = true
			break
		}
	}
	if live := s.invocation.live; live != nil && live.host != nil {
		node := &live.host.expression
		*node = plExpressionLive{parent: s.invocation.expression, site: statement}
		s.invocation.expression = node
		defer func() { s.invocation.expression = node.parent; *node = plExpressionLive{} }()
	}
	s.sqlRoutineDemand().lexical, s.sqlRoutineDemand().plTemplate = f, use
	s.stmtStats.source = parser.PLExpressionSource(f.Program.Source, span.Start, span.End)
	s.stmtStats.offset = span.Start.Offset
	result, err := s.executePLExpressionQuery(f, statement, assignment)
	if err != nil {
		return value, usage, false, err
	}
	if result.Rows == nil {
		return value, usage, false, fmt.Errorf("stuntgres: PL expression has no output")
	}
	defer func() {
		err = closePLCapture(result, err, func(cause error) error { return cause })
	}()
	schema := result.Rows.Schema()
	if len(schema) != 1 {
		return value, usage, false, sqlstate.New("42601", "query returned more than one column")
	}
	usage = schema[0].Usage
	var row [1]sqltype.Value
	present, err = result.Rows.Next(s.executionContext(), row[:])
	if err != nil {
		return value, usage, false, err
	}
	if !present {
		if !s.sqlRoutineDemandOrZero().plSimpleExpression {
			f.SetRowCount(0)
		}
		return sqltype.Null(usage.Type), usage, false, nil
	}
	value = row[0]
	more, err := result.Rows.Next(s.executionContext(), row[:])
	if err != nil {
		return value, usage, false, err
	}
	if !s.sqlRoutineDemandOrZero().plSimpleExpression {
		if more {
			f.SetRowCount(2)
		} else {
			f.SetRowCount(1)
		}
	}
	if more {
		return sqltype.Value{}, usage, false, &proc.PLCardinalityError{Err: sqlstate.New("21000", "query returned more than one row")}
	}
	return value, usage, true, nil
}

func (s *StatementScope) convertPLValue(value sqltype.Value, target sqltype.Usage) (sqltype.Value, error) {
	if !value.IsNull() && value.Type() == target.Type && target.Typmod < 0 && !target.Type.IsDomain() {
		return value, nil
	}
	if shape := target.Type.BaseType(); shape.IsComposite() {
		if value.Type() == nil || value.IsNull() {
			return s.finishPLComposite(sqltype.Null(shape), target.Type)
		}
		if value.Type().BaseType().IsComposite() {
			return s.convertPLRow(value.CompositeLen(), value.CompositeField, target)
		}
	}
	return s.convertPLTargetValue(value, target)
}

// Named rows take the available fields by ordinal, not by cast of the
// source tuple as a whole. Missing fields have no source type.
func (s *StatementScope) convertPLRow(width int, field func(int) sqltype.Value, target sqltype.Usage) (sqltype.Value, error) {
	shape := target.Type.BaseType()
	fields := make([]sqltype.Value, shape.CompositeLen())
	for i := range fields {
		var source sqltype.Value
		if i < width {
			source = field(i)
		}
		converted, err := s.convertPLTargetValue(source, shape.CompositeMember(i).Usage)
		if err != nil {
			return sqltype.Value{}, err
		}
		fields[i] = converted
	}
	candidate, err := sqltype.OwnedCompositeValue(shape, fields)
	if err != nil {
		return sqltype.Value{}, err
	}
	return s.finishPLComposite(candidate, target.Type)
}

// Scalar slots and row members use assignment casts and absent-path
// textual conversion, including composite-valued members.
func (s *StatementScope) convertPLTargetValue(value sqltype.Value, target sqltype.Usage) (sqltype.Value, error) {
	if target.Typmod < 0 && !target.Type.IsDomain() {
		switch value.Type() {
		case nil:
			return sqltype.Null(target.Type), nil
		case target.Type:
			return value, nil
		}
	}
	e := s.Engine()
	e.Mu.Lock()
	auth, err := e.AuthorizationLocked(s.Op)
	if err != nil {
		e.Mu.Unlock()
		return sqltype.Value{}, err
	}
	binder := NewExpressionBinder(s.executionContext(), e, s.Input, s.Op, nil)
	binder.Query.Auth = &auth
	node, err := binder.PLAssignment(value, target)
	e.Mu.Unlock()
	if err != nil {
		return sqltype.Value{}, err
	}
	var evaluation exec.Context
	s.initPLAssignmentEvaluation(&evaluation, binder, &auth)
	return evalPLAssignmentValue(&evaluation, node)
}

// The candidate has the physical base descriptor. Validate fresh reconstructed
// input before attaching a domain tag or publishing any activation slot.
func (s *StatementScope) finishPLComposite(candidate sqltype.Value, target *sqltype.Descriptor) (sqltype.Value, error) {
	if !target.IsDomain() {
		return candidate, nil
	}
	if target.HasDomainConstraints() {
		e := s.Engine()
		e.Mu.Lock()
		auth, err := e.AuthorizationLocked(s.Op)
		if err != nil {
			e.Mu.Unlock()
			return sqltype.Value{}, err
		}
		binder := NewExpressionBinder(s.executionContext(), e, s.Input, s.Op, nil)
		binder.Query.Auth = &auth
		err = binder.CaptureTypeDiagnosticInput(target)
		e.Mu.Unlock()
		if err != nil {
			return sqltype.Value{}, err
		}
		ctx := s.ActivateRuntime(s.executionContext())
		evaluation := exec.Context{
			EvalStatement: exec.EvalStatement{Context: ctx, Host: HostOf(s), Catalog: auth.Catalog, Input: binder.Input, Output: s.Output},
			EvalAdmission: exec.EvalAdmission{RoutineAuthority: &auth},
		}
		evaluation.Input.DomainChecks = &evaluation
		if err := target.CheckDomainInput(ctx, candidate, evaluation.Input); err != nil {
			return sqltype.Value{}, &plan.AssignmentDomainError{Err: err}
		}
	}
	return target.Wrap(candidate)
}

func (s *StatementScope) plRoutineDiagnosticIdentity(read catalog.Read, d *catalog.Procedure) string {
	if identity := s.sqlRoutineDemandOrZero().plDiagnostic; identity != "" {
		return identity
	}
	return formatPLDiagnosticIdentity(read, nil, nil, d)
}

// plIdentity defers the routine identity to the diagnostic formatter.
func (s *StatementScope) plIdentity(read catalog.Read, d *catalog.Procedure) func() string {
	return func() string { return s.plRoutineDiagnosticIdentity(read, d) }
}

func (s *StatementScope) plRuntimeError(
	err error,
	read catalog.Read,
	d *catalog.Procedure,
	start, end, origin parser.Position,
	action string,
	expression bool,
) error {
	return proc.PLRuntimeError(err, d.SQL, s.plIdentity(read, d), start, end, origin, action, expression)
}

func (s *StatementScope) plRuntimeQueryError(
	err error,
	read catalog.Read,
	d *catalog.Procedure,
	origin parser.Position,
	action string,
	query proc.PLDiagnosticQuery,
) error {
	return proc.PLRuntimeQueryError(s.Op.CommandError(err), d.SQL, s.plIdentity(read, d), origin, action, query)
}
