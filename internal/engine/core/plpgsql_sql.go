package core

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
	"stuntgres/internal/util"
)

// Command borrows the existing statement journal and ordinary binder/executor.
// Its activation owns all producers and reached binding scratch, never a root
// completion, connection, transaction or independently selected procedure.
func (h *plHost) Command(run *proc.PLRun, f *proc.PLFrame, in proc.PLInstruction) (err error) {
	s := h.s
	raw, checked := in.Syntax.SQL, in.SQL
	set := checked.Kind == parser.PLReturnQuerySQL
	identity := s.sqlRoutineDemandOrZero().plDiagnostic
	restore := s.ActivateSQLRoutine(nil, h.read)
	r := s.sqlRoutineDemand()
	r.scalar, r.rows = false, true
	r.plDiagnostic = identity
	statement := checked.Query
	lexical := true
	switch statement.(type) {
	case *parser.Set, *parser.Reset, *parser.Show, *parser.TransactionCharacteristics, *parser.Do, *parser.SetConstraints:
		// Utility names/values are SQL syntax, not PL expression positions.
		lexical = false
	}
	if lexical {
		r.lexical = f
	}
	action := plIntoAction
	if checked.Kind == parser.PLPerformSQL {
		action = "at PERFORM"
	}
	if checked.Kind == parser.PLCallSQL {
		action = "at CALL"
	}
	if set {
		action = "at RETURN QUERY"
	}
	previousOrigin := h.setOrigin(proc.PLOrigin{Position: in.Syntax.Pos, Action: action})
	defer func() { h.live.origin = previousOrigin }()
	origin := s.plNoticeOrigin(f, in.Syntax.Pos, action)
	noticeStart := len(s.Op.Notices)
	text := strings.TrimRight(raw.Text, " \t\r\n")
	if checked.Kind == parser.PLPerformSQL {
		text = "SELECT" + text[len("perform"):]
	}
	s.stmtStats.source, s.stmtStats.offset = text, raw.Start.Offset
	diagnostic := proc.PLDiagnosticQuery{Text: text, Offset: raw.Start.Character - 1, Callback: proc.PLSQLCallback}
	if checked.Kind == parser.PLPerformSQL {
		s.stmtStats.offset++
		diagnostic.Offset++
	}
	failure := func(cause error) error {
		return s.plRuntimeQueryError(cause, h.read, h.d, in.Syntax.Pos, action, diagnostic)
	}
	runtimeFailure := func(cause error) error {
		return s.plRuntimeQueryError(cause, h.read, h.d, in.Syntax.Pos, action, proc.PLDiagnosticQuery{})
	}
	live := routineLive{parent: s.invocation.live, query: text}
	liveActive := false
	defer func() {
		if liveActive {
			s.invocation.live = live.parent
			live = routineLive{}
		}
	}()
	var result Result
	sinkStart := 0
	var finishCommand func(error) error
	defer util.FinishDeferred(&err, func(err error) error {
		err = closePLCapture(result, err, failure)
		if finishCommand != nil {
			if completed := finishCommand(err); err == nil && completed != nil {
				err = failure(completed)
			}
		}
		s.appendPLNoticeContext(noticeStart, origin)
		err = restore(err)
		if set && err == nil {
			publishPLSetStatus(run, f, sinkStart)
		}
		return err
	})
	s.sqlRoutineDemand().plPlanning = true
	traits := session.StatementTraits(statement)
	noTuples := func() error { return failure(plNoTuples(statement)) }
	if set {
		if plWithoutResult(statement) {
			return noTuples()
		}
	} else if err = s.parallelExecutionEligibility(statement); err != nil {
		return failure(err)
	}
	var e error
	finishCommand, e = s.BeginRoutineCommand()
	if e != nil {
		return e
	}
	if !set {
		if err = s.routineUtilityEligibility(statement); err != nil {
			return runtimeFailure(err)
		}
	}
	var finishEvent func(error) error
	defer util.FinishDeferred(&err, func(err error) error {
		if finishEvent != nil {
			return finishEvent(err)
		}
		return err
	})
	beginEvent := func() error {
		if e := s.utilityEligibility(statement); e != nil {
			return e
		}
		tag, eligible := traits.EventCommand()
		if !eligible {
			return nil
		}
		previous, e := s.BeginEventCommand(tag)
		if e != nil {
			return e
		}
		finishEvent = func(primary error) error { return s.FinishEventCommand(previous, primary) }
		return nil
	}
	describeOnly := false
	if set {
		switch query := statement.(type) {
		case *parser.Select:
			// Bind SELECT INTO as query-derived creation, not as a nested INTO.
			if source, target := plSetSelectIntoSource(query); target != nil {
				statement = &parser.CreateQueryTable{Name: *target, Query: source, Pos: query.Pos, Form: parser.SelectInto}
				traits = session.StatementTraits(statement)
				describeOnly = true
			}
		case *parser.CreateQueryTable, *parser.DeclareCursor:
			// Their sources need analysis but cannot supply a result descriptor.
			describeOnly = true
		case *parser.Insert, *parser.Update, *parser.Delete, *parser.Merge:
			// Bind DML even when it cannot supply a result descriptor.
			describeOnly = !session.ProtocolHasRows(statement, nil)
		}
	} else if e = beginEvent(); e != nil {
		return failure(e)
	}
	if err = s.AcquireRelation(statement, !describeOnly); err != nil {
		return failure(err)
	}
	s.sqlRoutineDemand().plDescribeOnly = describeOnly
	description, e := s.Engine().describeOperation(s, statement)
	s.sqlRoutineDemand().plDescribeOnly = false
	if e != nil {
		return failure(e)
	}
	if set {
		if describeOnly || !session.ProtocolHasRows(statement, description.Results) {
			return noTuples()
		}
		if e = s.routineUtilityEligibility(statement); e != nil {
			return runtimeFailure(e)
		}
		// DML RETURNING may evaluate projections eagerly, and opening an event
		// command can run DDL triggers. Reject an incompatible descriptor first.
		if e = h.checkPLSetShape(run, description.Results); e != nil {
			return failure(e)
		}
		sinkStart = len(*run.Values)
		if e = beginEvent(); e != nil {
			return failure(e)
		}
	}
	s.Expected = &description
	var outputs []analyze.PLCallOutput
	if checked.Kind == parser.PLCallSQL {
		callBinding := s.sqlRoutineDemandOrZero().plCallBinding
		if callBinding == nil {
			return fmt.Errorf("stuntgres: missing selected PL CALL binding")
		}
		outputs = callBinding.PLCallOutputs
		if e = validatePLCallOutputs(f, outputs); e != nil {
			return runtimeFailure(e)
		}
	}
	// Execute the reached command's signature, not the enclosing routine's
	// formal count. Utilities consume no arguments; bound commands retain the
	// lexical formal signature supplied by their ordinary description.
	count := description.Parameters.Count
	s.invocation.live = &live
	liveActive = true
	result, e = s.Engine().executeStatement(
		s,
		statement,
		count,
		func(_ context.Context, _ analyze.ParameterInfo, dst []sqltype.Value, _ sqltype.InputEnvironment) error {
			for i := range dst {
				dst[i] = f.Parameter(i)
			}
			return nil
		},
	)
	if e != nil {
		return failure(e)
	}
	present := false
	var processed int64
	var returned []sqltype.Value
	if result.Rows != nil {
		switch checked.Kind {
		case parser.PLReturnQuerySQL:
			_, e = h.consumePLSetRows(run, result.Rows)
		case parser.PLCallSQL:
			returned, present, e = consumePLCall(h.Context(), result.Rows)
		default:
			processed, e = drainPLSQL(h.Context(), result.Rows)
			present = processed != 0
		}
		if e != nil {
			return failure(e)
		}
	}
	for _, rows := range result.RowSets {
		if set {
			_, e = h.consumePLSetRows(run, rows)
		} else {
			_, e = drainPLSQL(h.Context(), rows)
		}
		if e != nil {
			return failure(e)
		}
	}
	hasDescriptor := result.Rows != nil || len(result.RowSets) != 0
	closeErr := closePLCapture(result, nil, failure)
	result.Rows, result.RowSets = nil, nil
	if closeErr != nil {
		return closeErr
	}
	if finishEvent != nil {
		complete := finishEvent
		finishEvent = nil
		if e = complete(nil); e != nil {
			return failure(e)
		}
	}
	complete := finishCommand
	finishCommand = nil
	if e = complete(nil); e != nil {
		return failure(e)
	}
	s.invocation.live = live.parent
	live = routineLive{}
	liveActive = false
	switch checked.Kind {
	case parser.PLReturnQuerySQL:
		// Publish only after the activation and all its cleanup succeed.
		return nil
	case parser.PLPerformSQL:
		f.SetRowCount(processed)
		f.SetFound(present)
	case parser.PLCallSQL:
		at := proc.PLOrigin{Position: in.Syntax.Pos, Action: action}
		if e := h.publishPLCallOutputs(f, outputs, returned, present, at); e != nil {
			return runtimeFailure(e)
		}
	default:
		if e := publishPLCommandStatus(f, statement, processed, present, result.Count, hasDescriptor); e != nil {
			return runtimeFailure(e)
		}
	}
	return nil
}

// plSetSelectIntoSource strips the destination only on the leftmost set leaf.
// The checked AST remains immutable; copy just the path to the changed leaf.
// plWithoutResult reports, from syntax alone, that a command has no result, so
// it needs no binding. Its admission can already have effects (for example LOCK
// TABLE), so RETURN QUERY refuses it first.
func plWithoutResult(statement parser.Statement) bool {
	switch statement.(type) {
	case *parser.TransactionControl, *parser.SavepointControl:
		// The root owns the empty descriptions of transaction controls.
		return true
	}
	traits := session.StatementTraits(statement)
	return traits.EmptyDescription || traits.Describe == session.DescribeEmpty
}

// plNoTuples is RETURN QUERY's refusal of a command without a result.
func plNoTuples(statement parser.Statement) error {
	traits := session.StatementTraits(statement)
	tag, _, _, _ := traits.Completion(session.TxIdle)
	if _, ok := statement.(*parser.CreateQueryTable); ok {
		// Query-table creation can complete with SELECT, but is a utility.
		tag = traits.ModifyingTag()
	}
	return sqlstate.New("42601", tag+" query does not return tuples")
}

func plSetSelectIntoSource(query *parser.Select) (*parser.Select, *parser.ObjectName) {
	if query.Set == nil {
		if query.Into == nil {
			return query, nil
		}
		copy := *query
		copy.Into = nil
		return &copy, query.Into
	}
	left, target := plSetSelectIntoSource(query.Set.Left)
	if target == nil {
		return query, nil
	}
	arms, copy := *query.Set, *query
	arms.Left, copy.Set = left, &arms
	return &copy, target
}

func plFoundSQL(statement parser.Statement) bool {
	switch dml.StatementCTERoot(statement).(type) {
	case *parser.Insert, *parser.Update, *parser.Delete, *parser.Merge:
		return true
	}
	return false
}

// publishPLCommandStatus publishes a plain command's row-count/FOUND status and
// then enforces the missing-destination rule. Status is written before the
// diagnostic so a caught 42601 observes the already-updated frame.
func publishPLCommandStatus(f *proc.PLFrame, statement parser.Statement, processed int64, present bool, count int64, hasDescriptor bool) error {
	root := dml.StatementCTERoot(statement)
	_, selecting := root.(*parser.Select)
	if selecting {
		f.SetRowCount(processed)
		f.SetFound(present)
	} else {
		f.SetRowCount(count)
		if plFoundSQL(statement) {
			f.SetFound(count != 0)
		}
	}
	if hasDescriptor {
		diagnostic := sqlstate.New("42601", "query has no destination for result data")
		if selecting {
			diagnostic.Hint = "If you want to discard the results of a SELECT, use PERFORM instead."
		}
		return diagnostic
	}
	return nil
}

func validatePLCallOutputs(f *proc.PLFrame, outputs []analyze.PLCallOutput) error {
	for _, output := range outputs {
		if output.Target.Slot < 0 {
			name := fmt.Sprintf("%d", output.Formal)
			if output.Name != "" {
				name = fmt.Sprintf("%q", output.Name)
			}
			return sqlstate.New("42601", "procedure parameter "+name+" is an output parameter but corresponding argument is not writable")
		}
		variable := f.Program.Variables[output.Target.Slot]
		if variable.Constant {
			return sqlstate.New("22005", fmt.Sprintf("variable %q is declared CONSTANT", variable.Name))
		}
	}
	return nil
}

// publishPLCallOutputs copies a successful CALL row back into the caller's
// destinations in output-formal order. Each successful assignment publishes
// immediately: repeated/overlapping roots reread the current slot, and a failed
// candidate leaves preceding writes intact for an exception handler.
func (h *plHost) publishPLCallOutputs(f *proc.PLFrame, outputs []analyze.PLCallOutput, returned []sqltype.Value, present bool, at proc.PLOrigin) error {
	if len(outputs) != 0 && (!present || len(returned) != len(outputs)) {
		return sqlstate.New("XX000", "procedure returned no output row")
	}
	for i, output := range outputs {
		if err := h.AssignValue(f, output.Target, returned[i], at); err != nil {
			return err
		}
	}
	return nil
}

// One reusable row buffer drains every projection, including late failures.
// No scalar/capture demand and no history of discarded rows is retained.
func drainPLSQL(ctx context.Context, rows exec.RowResult) (int64, error) {
	return drainPLRows(ctx, rows, nil)
}

func drainPLRows(ctx context.Context, rows exec.RowResult, receive func([]sqltype.Value) error) (int64, error) {
	row := make([]sqltype.Value, len(rows.Schema()))
	var processed int64
	for {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		present, err := rows.Next(ctx, row)
		if err != nil {
			return 0, err
		}
		if !present {
			return processed, ctx.Err()
		}
		if receive != nil {
			if err := receive(row); err != nil {
				return 0, err
			}
		}
		processed++
	}
}

func publishPLSetStatus(run *proc.PLRun, f *proc.PLFrame, start int) {
	processed := int64(len(*run.Values) - start)
	f.SetRowCount(processed)
	f.SetFound(processed != 0)
}

func (h *plHost) consumePLSetRows(run *proc.PLRun, rows exec.RowResult) (int64, error) {
	if err := h.checkPLSetShape(run, rows.Schema()); err != nil {
		return 0, err
	}
	result := run.Definition.Result.Type
	composite := result.BaseType().IsComposite()
	return drainPLRows(h.Context(), rows, func(row []sqltype.Value) error {
		var value sqltype.Value
		if composite {
			var err error
			value, err = sqltype.OwnedCompositeValue(result, slices.Clone(row))
			if err != nil {
				return err
			}
		} else {
			value = row[0]
		}
		*run.Values = append(*run.Values, value)
		return nil
	})
}

func (h *plHost) checkPLSetShape(run *proc.PLRun, columns []catalog.Column) error {
	if run.Values == nil {
		return fmt.Errorf("stuntgres: missing PL set result sink")
	}
	result := run.Definition.Result
	shape := result.Type.BaseType()
	width := 1
	if shape.IsComposite() {
		width = shape.CompositeLen()
	}
	mismatch := func(detail string) error {
		return &sqlstate.Error{
			Severity:            "ERROR",
			SeverityUnlocalized: "ERROR",
			Code:                "42804",
			Message:             "structure of query does not match function result type",
			Detail:              detail,
		}
	}
	if len(columns) != width {
		return mismatch(fmt.Sprintf("Number of returned columns (%d) does not match expected column count (%d).", len(columns), width))
	}
	for i, column := range columns {
		usage, name := result, ""
		if shape.IsComposite() {
			member := shape.CompositeMember(i)
			usage, name = member.Usage, member.Name
		}
		if column.Usage.Type.ID() != usage.Type.ID() || usage.Typmod >= 0 && column.Usage.Typmod != usage.Typmod {
			return mismatch(
				fmt.Sprintf(
					"Returned type %s does not match expected type %s in column %q (position %d).",
					exec.ResultUsageName(column.Usage, h.TypeName),
					exec.ResultUsageName(usage, h.TypeName),
					name,
					i+1,
				),
			)
		}
	}
	return nil
}

func consumePLCall(ctx context.Context, rows exec.RowResult) ([]sqltype.Value, bool, error) {
	row := make([]sqltype.Value, len(rows.Schema()))
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	present, err := rows.Next(ctx, row)
	if err != nil || !present {
		return nil, present, err
	}
	// executeBound's common CALL handler emits exactly one already detached
	// tuple, not a lazy SELECT projection. Its producer closes before copyback.
	return row, true, ctx.Err()
}
