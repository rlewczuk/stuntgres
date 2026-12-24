package core

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/fdw"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/remote"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
	"stuntgres/internal/util"

	"stuntgres/internal/sqlstate"
)

type EndResult struct{ Committed bool }

// clearTransaction empties t. ticket is the lock ticket of its transaction, which
// the caller ends afterwards; nil if it has none any more.
func clearTransaction(t *session.TransactionOwner, ticket *lock.Ticket, committed bool) {
	statsTransactionStopped(t)
	statsTransactionOutcome(t, committed)
	if t.Session.Sepgsql != nil {
		t.Session.Sepgsql.Finish(committed)
	}
	if !committed {
		discardStatementStatsPortals(t)
		e := EngineOf(t.Session)
		e.Mu.Lock()
		e.discardWritesLocked(t.Ref, ticket, t.Journal(), t.Writes, nil, nil, nil)
		e.Mu.Unlock()
	}
	if committed && t.Journal() != nil {
		e := EngineOf(t.Session)
		e.Mu.Lock()
		e.settleHeapDiscardsLocked(t.Ref, t.Journal().DiscardedHeaps, nil, nil)
		e.Mu.Unlock()
	}
	releaseReplicationOrigins(t)
	settleStatsLedger(EngineOf(t.Session), t.Session, &t.Stats, false)
	retireStatsObjects(EngineOf(t.Session), t.Session, t.Ref.Epoch(), committed, t.Journal())
	clearTransactionContents(t)
}

// clearTransactionContents also serves PREPARE's engine-locked ownership
// transfer, where the prepared entry retains the old incarnation's exclusions.
func clearTransactionContents(t *session.TransactionOwner) {
	if p := PayloadOf(t.Session); p != nil {
		p.statsReader.Clear()
	}
	ownerExtensionOf(t).retireForeign()
	ownerExtensionOf(t).largeObjects = largeObjectDescriptors{}
	ownerExtensionOf(t).largeObjectBase = nil
	ownerExtensionOf(t).uniqueKeys = nil
	if PayloadOf(t.Session).Cursors != nil {
		ownerExtensionOf(t).detachCursors(PayloadOf(t.Session).Cursors.endTransaction(t.Ref))
	}
	retireTransactionPortals(PayloadOf(t.Session).PreparedSQL, t.Ref, nil)
	ownerExtensionOf(t).constraintModes = index.ConstraintModes{}
	t.Clear()
}

// transactionSessionEnd is the owner seen as its session's Transaction
// resource. It is a pointer conversion of the owner, so attaching it
// allocates nothing.
type transactionSessionEnd session.TransactionOwner

func (r *transactionSessionEnd) EndSession(token ids.SessionToken, _ session.EndReason) error {
	return endTransactionSession((*session.TransactionOwner)(r), token)
}

// endTransactionSession aborts t's transaction and releases its locks,
// cursors and TEMP session state when the session ends.
func endTransactionSession(t *session.TransactionOwner, token ids.SessionToken) error {
	if err := t.AcquireAdmission(context.Background(), nil); err != nil {
		return err
	}
	defer t.Admission.Unlock()
	t.Mu.Lock()
	if token != t.Session.SessionToken {
		t.Mu.Unlock()
		return errors.New("stuntgres: foreign transaction session")
	}
	EngineOf(t.Session).endSerializable(t.Ref, false)
	e := EngineOf(t.Session)
	e.Mu.Lock()
	e.Cluster.releaseOriginSessionLocked(t.Session, token)
	e.Cluster.releaseSessionSlotsLocked(token)
	e.Mu.Unlock()
	t.Session.Settings.FinishTransaction(false)
	clearTransaction(t, t.Ticket, false)
	t.Session.RetireTransactionTimeout()
	ticket := t.Ticket
	t.Ticket = nil
	t.Mu.Unlock()
	EngineOf(t.Session).EndLockOwner(ticket)
	cleanupErr := drainCursorCleanup(t, context.Background(), nil)
	// Collation-bearing namespaces are retained for lawful runner teardown after
	// this callback releases admission. Other TEMP cleanup retains its owner path.
	if err := EngineOf(t.Session).endTemporarySession(t.Session); cleanupErr == nil {
		cleanupErr = err
	}
	return cleanupErr
}

func (e *Engine) beginOwnerHeld(op *session.Operation, t *session.TransactionOwner, state session.TxState, start time.Time) error {
	if t.Next == ids.TxID(^uint64(0)) {
		return errors.New("stuntgres: transaction identity exhausted")
	}
	sess := op.Session
	e.Mu.Lock()
	defer e.Mu.Unlock()
	settings := sess.Settings
	settings.Mu.Lock()
	defer settings.Mu.Unlock()
	sess.Mu.Lock()
	defer sess.Mu.Unlock()
	if err := PublishOperationLocked(e, op); err != nil {
		return err
	}
	diagnostic, err := e.Visibility.NextDiagnosticTxLocked()
	if err != nil {
		return err
	}
	t.Next++
	t.Ref = e.Catalog.Domain.Tx(t.Session.SessionToken, t.Next, e.Catalog.State.Epoch(), t, diagnostic)
	PayloadOf(sess).notifications.Busy = true
	t.BeginLocked(settings, state, start)
	e.enrollSerializableLocked(t.Ref, t.Isolation)
	sess.BeginTimeoutLocked(t.Ref, state == session.TxActive, start)
	return nil
}

func (e *Engine) Begin(op *session.Operation, options session.TxOptions) (ids.TxRef, error) {
	start := time.Now().UTC().Truncate(time.Microsecond)
	if options.Isolation > session.Serializable {
		return ids.TxRef{}, errors.New("stuntgres: unsupported transaction isolation level")
	}
	if err := e.transactionAdmission(op); err != nil {
		return ids.TxRef{}, err
	}
	t := op.Session.Transactions
	if err := t.AcquireAdmission(op.Context(), op); err != nil {
		return ids.TxRef{}, err
	}
	defer t.Admission.Unlock()
	defer statsIdle(op.Session, false)
	ref, err := e.beginAdmitted(op, t, start)
	if err == nil {
		t.Mu.Lock()
		if options.Isolation != session.DefaultIsolation {
			t.Isolation = options.Isolation
		}
		t.ReadOnly = options.ReadOnly
		if options.DeferrableSet {
			t.Deferrable = options.Deferrable
		}
		syncCharacteristics(t)
		t.Mu.Unlock()
	}
	return ref, err
}

// drainUnwoundEnd is deferred around endAdmitted. An end that panicked leaves its
// resources to this drain.
func drainUnwoundEnd(t *session.TransactionOwner, op *session.Operation, ended *bool) {
	if !*ended {
		util.CleanUpUnwound(func() { _ = drainCursorCleanup(t, op.Context(), nil) })
	}
}

func (e *Engine) Rollback(op *session.Operation, ref ids.TxRef) (EndResult, error) {
	if err := e.transactionAdmission(op); err != nil {
		return EndResult{}, err
	}
	t := op.Session.Transactions
	if err := t.AcquireAdmission(op.Context(), op); err != nil {
		return EndResult{}, err
	}
	defer t.Admission.Unlock()
	defer statsIdle(op.Session, false)
	op.SnapshotNoticeThreshold()
	ended := false
	defer drainUnwoundEnd(t, op, &ended)
	result, err := e.endAdmitted(op, t, ref, false, restartNone, false, time.Time{}, nil)
	ended = true
	if cleanupErr := drainCursorCleanupReporting(t, op.Context(), nil, op); err == nil {
		err = cleanupErr
	}
	return result, err
}

func (e *Engine) Commit(op *session.Operation, ref ids.TxRef) (EndResult, error) {
	admissionErr := e.transactionAdmission(op)
	if admissionErr != nil && !errors.Is(admissionErr, context.Canceled) && !errors.Is(admissionErr, context.DeadlineExceeded) {
		return EndResult{}, admissionErr
	}
	t := op.Session.Transactions
	if err := t.AcquireAdmission(op.Context(), op); err != nil {
		return EndResult{}, err
	}
	defer t.Admission.Unlock()
	defer statsIdle(op.Session, false)
	ended := false
	defer drainUnwoundEnd(t, op, &ended)
	result, err := e.endAdmitted(op, t, ref, true, restartNone, false, time.Time{}, nil)
	ended = true
	if cleanupErr := drainCursorCleanup(t, op.Context(), nil); err == nil {
		err = cleanupErr
	}
	return result, err
}

func (e *Engine) StartStatement(op *session.Operation) (*StatementScope, error) {
	start := op.StatementStart()
	if err := e.transactionAdmission(op); err != nil {
		return nil, e.finishStatementAdmissionError(op, err, false)
	}
	t := op.Session.Transactions
	if err := t.AcquireAdmission(op.Context(), op); err != nil {
		return nil, e.finishStatementAdmissionError(op, err, false)
	}
	if err := e.transactionAdmission(op); err != nil {
		return nil, e.finishStatementAdmissionError(op, err, true)
	}
	s := newAdmittedStatementScope(op, t, start)
	s.outcome.topLevel = true
	return s, nil
}

// Held-cursor precommit borrows a fresh current operation/presentation scope
// without starting a new admitted statement or provisional timeout.
func newStatementScope(op *session.Operation, owner *session.TransactionOwner, start time.Time) *StatementScope {
	s := &StatementScope{Owner: owner, Op: op, statementStart: start, outcome: statementOutcome{statsIdle: owner.State == session.TxIdle}}
	s.statsCommand()
	s.self = s
	s.lease.Statement = s
	s.Stage.scope = s
	s.Stage.self = &s.Stage
	s.Input, s.Output = op.EffectiveSettings().Presentation()
	s.Input.XMLInput = session.XMLInput{Op: op}
	// Only private Restore INSERT replay owns this authority. The same input
	// flows to literal analysis and execution-time coercions; ordinary scopes
	// (including statements after Restore) retain normal BOX normalization.
	s.Input.RawBoxReplay = OperationReplayOrZero(op).Ambient.InsertAuthority
	settings := op.EffectiveSettings()
	settings.Mu.Lock()
	s.RowSecurity = settings.Value("row_security") == "on"
	s.PlannerMethods = op.PlannerMethods
	if op.Restricted != nil || !op.CommandAdmission {
		s.PlannerMethods = settings.PlannerMethodsLocked()
	}
	settings.Mu.Unlock()
	return s
}

func (s *StatementScope) Active() error {
	if s == nil || s.self != s || s.Finished {
		return errors.New("stuntgres: inactive statement scope")
	}
	return s.Engine().validateOperation(s.Op)
}

func (s *StatementScope) Gate(stmt parser.Statement) error {
	if err := s.Active(); err != nil {
		return err
	}
	if stmt == nil {
		return nil
	}
	s.outcome.worked = true
	if control, ok := stmt.(*parser.SavepointControl); ok {
		return s.gateSavepoint(control)
	}
	if control, ok := stmt.(*parser.TransactionControl); ok {
		s.Owner.Mu.Lock()
		defer s.Owner.Mu.Unlock()
		if s.outcome.message {
			if err := s.admitTransactionLocked(s.Engine()); err != nil {
				return err
			}
		}
		if err := s.Engine().endPreflight(s.Op); err != nil {
			return err
		}
		if s.Owner.State == session.TxAborted && !session.AbortedControlAllowed(control) {
			return session.AbortedError()
		}
		return nil
	}
	t := s.Owner
	e := s.Engine()
	// Admission serializes this session, so the idle classification stays valid
	// while reserving replacement admission outside transaction synchronization.
	t.Mu.Lock()
	idle := t.State == session.TxIdle
	t.Mu.Unlock()
	if idle && session.StatementTraits(stmt).ReplacementRead {
		e.ReplacementMu.RLock()
		s.ReplacementRead = true
	}
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if err := s.admitTransactionLocked(e); err != nil {
		return err
	}
	e.Mu.Lock()
	stale := t.Ref.Epoch() != e.Catalog.State.Epoch()
	e.Mu.Unlock()
	if stale {
		return ids.ErrCatalogReplaced
	}
	if t.State == session.TxAborted {
		return session.AbortedError()
	}
	if t.Command == ids.CommandID(^uint64(0)) {
		return errors.New("stuntgres: command identity exhausted")
	}
	return nil
}

// The transaction owner mutex is held; admission protects the projected roots.
func (s *StatementScope) attachTransactionLocked() {
	t := s.Owner
	s.LockTicket = t.Ticket
	s.TxRef = t.Ref
	s.implicit = t.State == session.TxImplicit
	s.Input.TransactionStart = t.Start
	s.CommandID = t.Command
	s.statsCommand()
	s.OwnWrites = t.Writes
	s.OwnDeletes = t.Deletes
}

func (s *StatementScope) ResolutionCatalog() catalog.Read {
	if err := s.Active(); err != nil {
		panic(err)
	}
	return s.Engine().CatalogRead()
}

func (s *StatementScope) Writes() *WriteStage { return &s.Stage }

// Apply takes immutable payload ownership only after provenance and capacity
// checks. The binder supplied the original ObjectRef, not a reconstructed name.
func (w *WriteStage) Apply(ref ids.ObjectRef, rows [][]sqltype.Value) error {
	if w == nil || w.self != w || w.scope == nil {
		return errors.New("stuntgres: foreign or missing write stage")
	}
	s := w.scope
	if err := s.Active(); err != nil {
		return err
	}
	ctx := s.ActivateRuntime(s.executionContext())
	batch := index.WriteBatch{Values: rows[:0]}
	for _, row := range rows {
		candidate := index.WriteCandidate{Values: row}
		if err := dml.CheckUniqueRow(ctx, s.WriteHost(), ref, &candidate, nil, batch); err != nil {
			return err
		}
		batch.Append(candidate)
	}
	return dml.ApplyValidated(ctx, s.WriteHost(), ref, batch)
}

func (s *StatementScope) Describe(stmt parser.Statement) (Description, error) {
	if err := s.Gate(stmt); err != nil {
		return Description{}, err
	}
	if copy, ok := stmt.(*parser.Copy); ok {
		return Description{}, CopyBoundary(copy)
	}
	if _, ok := stmt.(*parser.SavepointControl); ok {
		s.outcome.control = controlDescribed
		return Description{}, nil
	}
	if _, ok := stmt.(*parser.TransactionControl); ok {
		s.outcome.control = controlDescribed
		return Description{}, nil
	}
	if transactionalRoleUtility(stmt) {
		// Selected role utilities have no preparation-time authority effects.
		return Description{}, nil
	}
	traits := session.StatementTraits(stmt)
	switch traits.Describe {
	case session.DescribeEmpty:
		return Description{}, nil
	case session.DescribeOperation:
		return s.Engine().describeOperation(s, stmt)
	}
	if traits.TransactionalSchemaUtility {
		if _, queryCreation := stmt.(*parser.CreateQueryTable); !queryCreation {
			return s.Engine().describeOperation(s, stmt)
		}
	}
	_, queryCreation := stmt.(*parser.CreateQueryTable)
	if queryCreation {
		if err := s.executionEligibility(stmt); err != nil {
			return Description{}, err
		}
	}
	if err := s.snapshotAnalysisPhase(stmt); err != nil {
		return Description{}, err
	}
	if traits.DescribeAfterSnapshot {
		// Definition utilities have no result signature. Resolve ownership, read-only
		// precedence and persistent-DDL exclusions only when actually executing.
		return s.Engine().describeOperation(s, stmt)
	}
	standalone := traits.EarlyStandaloneUtility
	if !queryCreation && s.Owner.State == session.TxActive && traits.ExplicitUtility && !standalone {
		return Description{}, session.UnsupportedInBlockError()
	}
	if err := s.AcquireRelation(stmt, false); err != nil {
		return Description{}, err
	}
	return s.Engine().describeOperation(s, stmt)
}

func (s *StatementScope) Execute(stmt parser.Statement, count int, importFrame FrameImporter) (result Result, err error) {
	return s.execute(stmt, count, importFrame, nil)
}

// One canonical resolver/importer/executor serves embedded and protocol callers.
func (s *StatementScope) execute(stmt parser.Statement, count int, importFrame FrameImporter, stream *protocolCopyExecution) (result Result, err error) {
	var before session.TxState
	if s != nil && s.Owner != nil {
		s.Owner.Mu.Lock()
		before = s.Owner.State
		s.Owner.Mu.Unlock()
	}
	// Adapter argument normalization precedes scope admission.
	execute, wrapped := stmt.(*parser.ExecuteSQL)
	if wrapped {
		if s != nil {
			expected, previous := s.Expected, s.invocation.sqlExecute
			defer func() { s.Expected, s.invocation.sqlExecute = expected, previous }()
			s.invocation.sqlExecute = true
		}
		stmt, count, importFrame, err = s.unwrapExecuteSQL(execute, count, importFrame, stream)
		if err != nil {
			return Result{}, err
		}
	}
	base, counted, insert, ok := session.StatementTraits(stmt).Completion(before)
	if control, ok := stmt.(*parser.TransactionControl); ok && control.Kind == parser.KindPrepareTransaction {
		if state := s.prepareTransactionState(before); state == session.TxIdle || state == session.TxAborted {
			base = "ROLLBACK"
		}
	}
	if !ok {
		return Result{}, sqlstate.New("0A000", "statement command tag is not supported")
	}
	defer func() {
		if err != nil || result.CommandTag != "" {
			return
		}
		if insert {
			result.CommandTag = base + " 0 " + strconv.FormatInt(result.Count, 10)
		} else if counted {
			result.CommandTag = base + " " + strconv.FormatInt(result.Count, 10)
		} else {
			result.CommandTag = base
		}
	}()
	if err := s.Gate(stmt); err != nil {
		return Result{}, err
	}
	if err := s.beginUtilityStatementStats(stmt); err != nil {
		return Result{}, err
	}
	defer func() { s.statementStatsReturned(&result, err) }()
	defer func() { s.autoExp.autoExplainReturned(&result, err) }()
	if err := s.parallelExecutionEligibility(stmt); err != nil {
		return Result{}, err
	}
	if s.protocolOrZero().simpleStreaming && !wrapped && session.ProtocolPlainSelect(stmt) {
		p := newProtocolPortal(PreparedDefinition{Body: stmt}, s.TxRef)
		s.protocol().simplePortal, s.protocol().bind = p, p
		if count == 0 && importFrame == nil {
			importFrame = func(context.Context, analyze.ParameterInfo, []sqltype.Value, sqltype.InputEnvironment) error {
				return nil
			}
		}
	}
	if !session.StatementTraits(stmt).ProtocolPlanned {
		if err := s.beginProtocolSimplePortal(); err != nil {
			return Result{}, err
		}
	}
	if res, handled, controlErr := s.executeControlOrSpecial(stmt, count, importFrame, stream, wrapped); handled {
		return res, controlErr
	}
	admission, admitErr := s.admitStatementExecution(stmt, count, importFrame)
	if admission.eventStarted {
		previousEvent := admission.previousEvent
		defer util.FinishDeferred(&err, func(err error) error { return s.FinishEventCommand(previousEvent, err) })
	}
	if admission.handled {
		return admission.result, admitErr
	}
	if admitErr != nil {
		return Result{}, admitErr
	}
	return s.Engine().executeStatement(s, stmt, count, importFrame)
}

func (s *StatementScope) unwrapExecuteSQL(execute *parser.ExecuteSQL, count int, importFrame FrameImporter, stream *protocolCopyExecution) (parser.Statement, int, FrameImporter, error) {
	stmt := parser.Statement(execute)
	preparedInvocation := false
	if s != nil {
		expected := s.Expected
		preparedInvocation = s.protocolOrZero().command && expected != nil && importFrame != nil && expected.Parameters.Count == count
	}
	var utilityFrame []sqltype.Value
	for execute != nil {
		if err := s.Active(); err != nil {
			return nil, 0, nil, err
		}
		if err := s.parallelExecutionEligibility(stmt); err != nil {
			return nil, 0, nil, err
		}
		if count != 0 && !preparedInvocation {
			return nil, 0, nil, fmt.Errorf("stuntgres: got %d arguments, want 0", count)
		}
		if count != 0 || stream != nil && s.protocolOrZero().simple {
			// SQL EXECUTE is an outer utility: its portal exists before the
			// prepared-name lookup, actual arguments and inner planning.
			if err := s.Gate(stmt); err != nil {
				return nil, 0, nil, err
			}
			if stream != nil && s.protocolOrZero().simple {
				if err := s.beginProtocolSimplePortal(); err != nil {
					return nil, 0, nil, err
				}
			}
		}
		if count != 0 {
			// This invocation owns its utility formals. Evaluate/import them
			// once before the next lookup; nested utility $n remains unbound.
			formal := s.Expected.Parameters
			if cap(utilityFrame) < formal.Count {
				utilityFrame = make([]sqltype.Value, formal.Count)
			} else {
				utilityFrame = utilityFrame[:formal.Count]
			}
			environment, importErr := s.borrowParameterInput(formal.Types)
			if importErr == nil {
				importErr = importFrame(s.executionContext(), formal, utilityFrame, environment)
			}
			clear(utilityFrame)
			if importErr != nil {
				return nil, 0, nil, importErr
			}
		}
		entry := PayloadOf(s.Op.Session).PreparedSQL.Lookup(execute.Name.Text)
		if entry == nil {
			// Establish the ordinary failed-command transaction boundary too.
			if err := s.Gate(stmt); err != nil {
				return nil, 0, nil, err
			}
			return nil, 0, nil, missingSQLPrepared(execute.Name.Text)
		}
		stmt = entry.Body
		s.stmtStats.source = entry.Source
		s.Expected = &entry.Description
		count = entry.Description.Parameters.Count
		_, copyBody := stmt.(*parser.Copy)
		nextExecute, executeBody := stmt.(*parser.ExecuteSQL)
		importFrame = s.sqlExecuteImporter(execute, executeBody || stream != nil && copyBody)
		preparedInvocation = true
		execute = nextExecute
	}
	return stmt, count, importFrame, nil
}

func (s *StatementScope) executeControlOrSpecial(stmt parser.Statement, count int, importFrame FrameImporter, stream *protocolCopyExecution, wrapped bool) (Result, bool, error) {
	switch stmt := stmt.(type) {
	case *parser.Copy:
		if stream == nil {
			return Result{}, true, CopyBoundary(stmt)
		}
		if wrapped && count != 0 {
			formal := s.Expected.Parameters
			frame := make([]sqltype.Value, formal.Count)
			environment, captureErr := s.borrowParameterInput(formal.Types)
			if captureErr != nil {
				return Result{}, true, captureErr
			}
			if err := importFrame(s.executionContext(), formal, frame, environment); err != nil {
				return Result{}, true, err
			}
		}
		copied, copyErr := s.copyProtocol(stmt, stream.source, stream.destination, stream.hooks)
		return Result{Count: copied, UtilityRows: copied}, true, copyErr
	case *parser.SavepointControl:
		res, err := s.executeSavepoint(stmt, count)
		return res, true, err
	case *parser.TransactionControl:
		res, err := s.executeControl(stmt, count)
		return res, true, err
	case *parser.TransactionCharacteristics:
		res, err := s.executeCharacteristics(stmt, count)
		return res, true, err
	case *parser.SetConstraints:
		res, err := s.executeSetConstraints(stmt, count)
		return res, true, err
	case *parser.Vacuum:
		// VACUUM owns option-first admission and never takes a data snapshot.
		res, err := s.Engine().executeStatement(s, stmt, count, importFrame)
		return res, true, err
	case *parser.Cluster:
		if err := s.parallelExecutionEligibility(stmt); err != nil {
			return Result{}, true, err
		}
		// Target work chooses its grant-time frontier; bare CLUSTER must not
		// retain one database-wide statement snapshot or journal.
		res, err := s.Engine().executeStatement(s, stmt, count, importFrame)
		return res, true, err
	case *parser.AlterSystem:
		res, err := s.executeAlterSystem()
		return res, true, err
	case *parser.CreateDatabaseStmt:
		// Cluster creation has no local data snapshot. Reject read-only mode
		// before explicit or retained-message blocks, then resolve options and
		// authority only in the executor.
		if err := s.utilityEligibility(stmt); err != nil {
			return Result{}, true, err
		}
		res, err := s.Engine().executeStatement(s, stmt, count, importFrame)
		return res, true, err
	case *parser.DropDatabaseStmt:
		if err := s.utilityEligibility(stmt); err != nil {
			return Result{}, true, err
		}
		res, err := s.Engine().executeStatement(s, stmt, count, importFrame)
		return res, true, err
	case *parser.AlterDatabaseStmt:
		if !stmt.SetsTablespace() {
			return Result{}, false, nil
		}
		if err := s.readOnlyUtilityEligibility(stmt); err != nil {
			return Result{}, true, err
		}
		// The executor validates the option list once before applying the
		// TABLESPACE block restriction, without resolving a target or snapshot.
		res, err := s.Engine().executeStatement(s, stmt, count, importFrame)
		return res, true, err
	default:
		return Result{}, false, nil
	}
}

type statementAdmission struct {
	result        Result
	handled       bool
	eventStarted  bool
	previousEvent *EventCommand
}

func (s *StatementScope) admitStatementExecution(stmt parser.Statement, count int, importFrame FrameImporter) (statementAdmission, error) {
	var admission statementAdmission
	_, queryCreation := stmt.(*parser.CreateQueryTable)
	if queryCreation && !session.StatementTraits(stmt).TransactionalSchemaUtility {
		// Rejected creation utilities must not enter a deferrable safe-snapshot wait.
		if err := s.utilityEligibility(stmt); err != nil {
			return admission, err
		}
	}
	if _, ok := stmt.(*parser.RefreshMaterializedView); ok {
		if err := s.utilityEligibility(stmt); err != nil {
			return admission, err
		}
	}
	if err := s.snapshotExecutionAdmission(stmt); err != nil {
		return admission, err
	}
	if _, ok := stmt.(*parser.LockTable); ok && count != 0 {
		return admission, errors.New("stuntgres: LOCK TABLE takes no arguments")
	}
	if _, ok := stmt.(*parser.Truncate); ok && count != 0 {
		return admission, errors.New("stuntgres: TRUNCATE TABLE takes no arguments")
	}
	// Utility read-only restrictions precede object resolution, ACL checks and
	// locks. DML keeps its separate analysis-before-read-only execution gate.
	if !queryCreation {
		if err := s.readOnlyUtilityEligibility(stmt); err != nil {
			return admission, err
		}
	}
	switch stmt.(type) {
	case *parser.CreateTablespace, *parser.DropTablespace:
		if err := s.executionEligibility(stmt); err != nil {
			return admission, err
		}
		res, err := s.Engine().executeStatement(s, stmt, count, importFrame)
		admission.result = res
		admission.handled = true
		return admission, err
	}
	standalone := session.StatementTraits(stmt).EarlyStandaloneUtility
	_, refreshing := stmt.(*parser.RefreshMaterializedView)
	earlyEligibility := standalone || queryCreation || refreshing
	if earlyEligibility && !queryCreation {
		if err := s.executionEligibility(stmt); err != nil {
			return admission, err
		}
	}
	if queryCreation {
		// CTAS/MVAS source locks belong to analysis, before the utility's
		// active snapshot and ddl_command_start callbacks. Acquire once,
		// retaining the existing unbound-recipe conservative demand.
		if err := s.AcquireRelation(stmt, true); err != nil {
			return admission, err
		}
		s.snap.exportRootDemand = true
		if err := s.snapshotPhase(stmt); err != nil {
			return admission, err
		}
	}
	if tag, eligible := session.StatementTraits(stmt).EventCommand(); eligible {
		if !earlyEligibility {
			if err := s.executionEligibility(stmt); err != nil {
				return admission, err
			}
			earlyEligibility = true
		}
		if !queryCreation {
			s.admitted = stmt
		}
		if !queryCreation && count != 0 {
			return admission, fmt.Errorf("stuntgres: got %d arguments, want 0", count)
		}
		previous, beginErr := s.BeginEventCommand(tag)
		if beginErr != nil {
			return admission, beginErr
		}
		admission.previousEvent = previous
		admission.eventStarted = true
	}
	if !queryCreation {
		if err := s.AcquireRelation(stmt, true); err != nil {
			return admission, err
		}
	}
	// SELECT (including cursor and query COPY sources) acquires its RC pair
	// in final source admission. Other commands need it before any expression.
	switch stmt.(type) {
	case *parser.Select, *parser.DeclareCursor, *parser.Insert, *parser.Update, *parser.Delete, *parser.Merge, *parser.Call:
	default:
		if err := s.snapshotPhase(stmt); err != nil {
			return admission, err
		}
	}
	if _, ok := stmt.(*parser.LockTable); ok {
		admission.handled = true
		return admission, nil
	}
	if !earlyEligibility {
		if err := s.executionEligibility(stmt); err != nil {
			return admission, err
		}
	}
	if !queryCreation && session.StatementTraits(stmt).ModifyingTag() != "" {
		index, concurrent := stmt.(*parser.CreateIndex)
		if !concurrent || index.Concurrent.Character == 0 {
			e := s.Engine()
			e.Mu.Lock()
			err := e.VisibilityWriteLocked(s.TxRef)
			e.Mu.Unlock()
			if err != nil {
				return admission, err
			}
		}
	}
	return admission, nil
}

func drainCursorCleanup(t *session.TransactionOwner, ctx context.Context, scope *StatementScope) error {
	var noticeOp *session.Operation
	if scope != nil {
		noticeOp = scope.Op
	}
	return drainCursorCleanupReporting(t, ctx, scope, noticeOp)
}

func drainCursorCleanupReporting(t *session.TransactionOwner, ctx context.Context, scope *StatementScope, noticeOp *session.Operation) error {
	if PayloadOf(t.Session).externalSQL != nil {
		ctx = remote.CleanupContext(ctx, t.Session.Token())
	}
	t.Mu.Lock()
	x := ownerExtensionOf(t)
	cursors, failures, participants := x.cursorCleanup, x.cursorFailure, x.foreign.TakeCleanup()
	x.cursorCleanup, x.cursorFailure = nil, nil
	t.Mu.Unlock()
	unwound := true
	defer func() {
		if unwound {
			util.CleanUpUnwound(
				func() { _ = cleanupSQLCursors(ctx, failures, scope, true) },
				func() { _ = fdw.Rollback(ctx, participants) },
			)
		}
	}()
	wire := scope != nil && (scope.protocolOrZero().command || scope.protocolOrZero().simple)
	var err error
	cleanup := func() error {
		failure := disposeSQLCursors(ctx, cursors, scope)
		if producerErr := cleanupSQLCursors(ctx, failures, scope, true); failure == nil {
			failure = producerErr
		}
		return failure
	}
	if wire && (len(cursors) != 0 || len(failures) != 0) {
		err = scope.protocolTerminalIO(cleanup)
	} else {
		err = cleanup()
	}
	var emit func(sqlstate.Error)
	if len(participants) != 0 && noticeOp != nil {
		emit = func(diagnostic sqlstate.Error) { noticeOp.EmitNotice(session.LevelWarning, diagnostic) }
	}
	if failure := fdw.RollbackReporting(ctx, participants, emit); err == nil {
		err = failure
	}
	unwound = false
	if PayloadOf(t.Session).PreparedSQL == nil {
		return err
	}
	for name, p := range PayloadOf(t.Session).PreparedSQL.Bindings() {
		if p.Retired {
			PayloadOf(t.Session).PreparedSQL.RemoveBinding(name)
			var failure error
			if wire {
				failure = scope.protocolTerminalIO(func() error { return p.Close(ctx) })
			} else {
				failure = p.Close(ctx)
			}
			if err == nil {
				err = failure
			}
		}
	}
	return err
}

// ScopeOfLease returns the statement scope that holds l, or nil.
func ScopeOfLease(l *session.StatementLease) *StatementScope {
	if l == nil {
		return nil
	}
	s, _ := l.Statement.(*StatementScope)
	return s
}

// ActiveScopeOfLease returns only unfinished statement authority. A finished
// lease remains available for protocol/timeout bookkeeping, not catalog mutation.
func ActiveScopeOfLease(l *session.StatementLease) *StatementScope {
	s := ScopeOfLease(l)
	if s == nil || s.Finished {
		return nil
	}
	return s
}
