package core

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/copyfmt"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/fdw"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/util"
)

func (s *StatementScope) Copy(syntax *parser.Copy, source io.Reader, destination io.Writer) (count int64, err error) {
	return s.copyProtocol(syntax, source, destination, CopyProtocolHooks{})
}

// copyProtocol shares the native stream executor. Hooks run at reserved I/O
// boundaries, never while admission or publication locks are held.
func (s *StatementScope) copyProtocol(syntax *parser.Copy, source io.Reader, destination io.Writer, hooks CopyProtocolHooks) (count int64, err error) {
	if err = s.Gate(syntax); err != nil {
		return
	}
	if err = s.beginUtilityStatementStats(syntax); err != nil {
		return 0, err
	}
	// Both the direct native API and wire execution reach this same completion
	// boundary. The frame's reported fence prevents the outer Execute hook from
	// charging it again; Finish still owns terminal/publication acceptance.
	defer func() {
		result := Result{Count: count, UtilityRows: count}
		s.statementStatsReturned(&result, err)
	}()
	previousUtility := s.stmtStats.utilityBody
	s.stmtStats.utilityBody = true
	defer func() { s.stmtStats.utilityBody = previousUtility }()
	if err = s.beginProtocolSimplePortal(); err != nil {
		return 0, err
	}
	if syntax.Endpoint != parser.CopyStdin && syntax.Endpoint != parser.CopyStdout {
		return 0, CopyBoundary(syntax)
	}
	var options copyfmt.Options
	if syntax.Query != nil {
		options, err = copyfmt.ParseOptions(syntax)
		if err != nil {
			return 0, err
		}
	}
	if err = s.snapshotExecutionAdmission(syntax); err != nil {
		return
	}
	if err = s.AcquireRelation(syntax, true); err != nil {
		return
	}
	if syntax.Query != nil {
		return s.copyQueryTo(syntax, options, hooks, destination)
	}
	b, auth, options, err := s.bindCopyTable(syntax)
	if err != nil {
		return 0, err
	}
	if !syntax.From {
		return s.copyTableTo(b, auth, options, hooks, destination)
	}
	return s.copyTableFrom(syntax, b, auth, options, hooks, source)
}

// copyQueryTo runs COPY (query) TO: the nested SELECT owns its own statement
// statistics frame for the stream's lifetime.
func (s *StatementScope) copyQueryTo(syntax *parser.Copy, options copyfmt.Options, hooks CopyProtocolHooks, destination io.Writer) (count int64, err error) {
	// COPY analyzes and executes a genuine nested SELECT. Only statistics
	// ownership changes here: protocol, source, snapshot and execution
	// scratch retain their existing stream lifetime.
	parent, depth, utilityBody := s.stmtStats.frame, s.stmtStats.depth, s.stmtStats.utilityBody
	ancestor := s.stmtStats.parent
	if parent != nil {
		s.stmtStats.parent = parent
	}
	s.stmtStats.frame, s.stmtStats.depth, s.stmtStats.utilityBody = nil, depth+1, false
	var rows exec.RowResult
	completed := false
	defer func() {
		defer func() {
			s.stmtStats.frame, s.stmtStats.depth, s.stmtStats.utilityBody = parent, depth, utilityBody
			s.stmtStats.parent = ancestor
		}()
		if rows != nil {
			closeErr := rows.Close()
			if err == nil {
				err = closeErr
			}
		}
		s.captureStatementStatsTerminal(s.stmtStats.frame)
		s.stmtStats.frame.finish(completed && err == nil)
	}()
	rows, err = s.prepareCopyQueryRows(syntax.Query)
	if err != nil {
		return 0, err
	}
	if rows == nil {
		return 0, errors.New("stuntgres: COPY query has no row result")
	}
	if err = options.BindForces(nil, nil, rows.Schema()); err != nil {
		return 0, err
	}
	if err = s.prepareCopyEncoding(&options, false); err != nil {
		return 0, err
	}
	if err = s.reserveCopy(); err != nil {
		return 0, err
	}
	s.beginCopyProgress(0, false)
	if err = s.startProtocolCopy(hooks, false, options, len(rows.Schema())); err != nil {
		return 0, err
	}
	count, err = s.copyOutput(rows, options, destination)
	completed = err == nil
	return count, err
}

// bindCopyTable binds a table COPY in one Engine.Mu window, then checks the
// snapshot, read-only state, relation kind and temporary storage, and processes
// the options. Table COPY validates its target before options; query COPY does not.
func (s *StatementScope) bindCopyTable(syntax *parser.Copy) (analyze.Binding, AuthorizationView, copyfmt.Options, error) {
	var options copyfmt.Options
	e := s.Engine()
	s.Input.LockedDomainInput = s
	e.Mu.Lock()
	b, auth, err := e.bindCopyLocked(s, syntax)
	if err == nil && syntax.From {
		s.installCopyExportDemand(auth.Catalog, &b)
	}
	e.Mu.Unlock()
	s.Input.DomainChecks = s
	s.Domains.InputCatalog = auth.Catalog
	if err != nil {
		return b, auth, options, err
	}
	if err = s.snapshotPhase(syntax); err != nil {
		return b, auth, options, err
	}
	if syntax.From {
		s.Owner.Mu.Lock()
		readOnly := s.Op.EffectiveReadOnly()
		s.Owner.Mu.Unlock()
		if readOnly && !temporaryDataTarget(auth, &b, syntax) {
			return b, auth, options, sqlstate.New("25006", "cannot execute COPY FROM in a read-only transaction")
		}
	} else if err = dml.CopyRelationKind(b.Relation, false); err != nil {
		return b, auth, options, err
	}
	if err := access.CheckTemporaryStorageAccess(auth.Catalog, b.Relation, s.Op.Session.SessionToken); err != nil {
		return b, auth, options, err
	}
	options, err = copyfmt.ParseOptions(syntax)
	if err != nil {
		return b, auth, options, err
	}
	if err = options.BindForces(b.Relation, b.Targets, nil); err != nil {
		return b, auth, options, err
	}
	if err = s.prepareCopyEncoding(&options, syntax.From); err != nil {
		return b, auth, options, err
	}
	return b, auth, options, nil
}

// copyTableTo runs COPY table TO.
func (s *StatementScope) copyTableTo(
	b analyze.Binding,
	auth AuthorizationView,
	options copyfmt.Options,
	hooks CopyProtocolHooks,
	destination io.Writer,
) (count int64, err error) {
	rows, rowErr := s.copyTableRows(b, auth)
	if rowErr != nil {
		return 0, rowErr
	}
	defer func() {
		closeErr := rows.Close()
		if err == nil {
			err = closeErr
		}
	}()
	if err = s.reserveCopy(); err != nil {
		return 0, err
	}
	s.beginCopyProgress(b.Ref.Address.ObjectID, false)
	if err = s.startProtocolCopy(hooks, false, options, len(rows.Schema())); err != nil {
		return 0, err
	}
	return s.copyOutput(rows, options, destination)
}

// copyRowCursor reads COPY FROM input rows and positions their diagnostics.
type copyRowCursor interface {
	exec.RowCursor
	Diagnostic(error) error
}

// copyTableFrom runs COPY table FROM: plan the target, authorize the insert,
// then read, assemble and apply the input rows.
func (s *StatementScope) copyTableFrom(
	syntax *parser.Copy,
	b analyze.Binding,
	auth AuthorizationView,
	options copyfmt.Options,
	hooks CopyProtocolHooks,
	source io.Reader,
) (count int64, err error) {
	e := s.Engine()
	var foreign *fdw.Modification
	if b.Relation.RelationKind == catalog.ForeignRelation {
		foreign, err = s.planCopyForeignInsert(&b)
		if err != nil {
			return 0, err
		}
	}
	e.Mu.Lock()
	if err = s.ValidateLockedRelation(); err == nil {
		err = e.initCopyInputLocked(s, &b, auth)
	}
	e.Mu.Unlock()
	if err != nil {
		return 0, err
	}
	evaluation := exec.Context{
		EvalStatement: exec.EvalStatement{Context: s.ActivateRuntime(s.executionContext()), Input: s.Input, Output: s.Output, Host: HostOf(s), Catalog: auth.Catalog},
	}
	if err = s.planCopyDefaults(&evaluation, &b, auth, options); err != nil {
		return 0, err
	}
	if err = dml.CopyRelationKind(b.Relation, true); err != nil {
		return 0, err
	}
	var schema string
	e.Mu.Lock()
	auth, schema, err = s.authorizeCopyInsertLocked(syntax, &b, foreign != nil)
	e.Mu.Unlock()
	if err != nil {
		return
	}
	if err = s.readmitPreparedPrograms(auth); err != nil {
		return 0, err
	}
	unique := &index.UniqueWriteBinding{}
	if foreign == nil {
		unique, err = dml.BindUniqueWrite(s.WriteHost(), b.Ref)
		if err != nil {
			return 0, err
		}
	}
	if err = s.reserveCopy(); err != nil {
		return
	}
	s.beginCopyProgress(b.Ref.Address.ObjectID, true)
	h := s.WriteHost()
	if err = dml.BeforeStatement(h, b, stored.TriggerInsert); err != nil {
		return 0, err
	}
	if err = dml.RegisterAfterStatement(h, b, stored.TriggerInsert); err != nil {
		return 0, err
	}
	defer util.FinishDeferred(&err, func(err error) error {
		if err == nil {
			err = h.CompleteAfterStatement(b.Ref, stored.TriggerInsert)
			if err != nil {
				count = 0
			}
		}
		return err
	})
	if foreign == nil {
		dml.BeginInsertReturning(h, b)
		if s.InsertReturning != nil {
			defer s.InsertReturning.Rows.Close()
		}
	}
	state := &dml.CopyFromState{Options: options, Predicate: b.Predicate, Progress: &s.progress.copying.tuples}
	if e.Sepgsql != nil {
		state.InputIO = &evaluation
		defer func() { state.InputIO = nil }()
	}
	if options.OnError == copyfmt.Ignore {
		state.InputChecks = exec.InputDomainChecks(s.Input.DomainChecks, s.Domains.InputCatalog)
	}
	s.CopyFrom = state
	var cursor copyRowCursor
	input := &copyReader{scope: s, source: source, start: protocolCopyStart(hooks, true, options, len(b.Targets))}
	if options.Format == copyfmt.Binary {
		cursor = dml.NewCopyBinaryCursor(h, b, copyfmt.NewBinaryReader(bufio.NewReader(input)))
	} else {
		converted := sqltype.NewEncodingReader(input, options.Conversion, s.Op.Context, evaluation.FunctionInput().Conversion)
		cursor = dml.NewCopyCursor(h, b, copyfmt.NewLineReader(options, bufio.NewReader(converted), dml.CopyLineTargets(b)), state)
	}
	rows, err := s.assembleCopyRows(h, b, cursor, schema, len(unique.Keys) != 0 || unique.Checked)
	if err != nil {
		return 0, err
	}
	if hooks.FinishInput != nil {
		_, err = s.copyIO(func() (int, error) { return 0, hooks.FinishInput() })
		if err != nil {
			return 0, cursor.Diagnostic(err)
		}
	}
	if foreign != nil {
		// Terminal input/FinishInput acceptance precedes all provider mutation.
		return s.insertCopyForeignRows(foreign, h, &b, rows, cursor)
	}
	if s.InsertReturning != nil {
		return int64(s.InsertReturning.Rows.Count), nil
	}
	n, err := dml.ApplyInsertValidated(evaluation.Context, h, b.Ref, rows)
	if err != nil {
		return 0, cursor.Diagnostic(err)
	}
	return int64(n), nil
}

// planCopyForeignInsert captures a foreign COPY target and plans its insert.
func (s *StatementScope) planCopyForeignInsert(b *analyze.Binding) (*fdw.Modification, error) {
	e := s.Engine()
	e.Mu.Lock()
	target, err := e.captureForeignSourceLocked(s, b.Ref, b.Relation, authorization.PrincipalRef{}, nil, plan.RowMark{})
	e.Mu.Unlock()
	if err != nil {
		return nil, err
	}
	s.ReleaseReplacementRead()
	if err := target.Foreign.InitializeHandler(HostOf(s)); err != nil {
		return nil, err
	}
	return fdw.PlanModification(s.Op.Context(), target.Foreign, catalog.ForeignInsert, true)
}

// planCopyDefaults preflights the WHERE predicate and folds the default of
// every input column that COPY does not supply.
func (s *StatementScope) planCopyDefaults(evaluation *exec.Context, b *analyze.Binding, auth AuthorizationView, options copyfmt.Options) error {
	if b.Predicate != nil {
		var err error
		b.Predicate, _, err = exec.PreflightCoercionsWithPolicy(evaluation, b.Predicate, true)
		if err == nil {
			err = view.ValidateExpressionJoinExecution(evaluation, b.Predicate, auth.Catalog)
		}
		if err != nil {
			return err
		}
	}
	selected := make([]bool, len(b.Relation.Columns))
	for _, target := range b.Targets {
		selected[target] = true
	}
	binaryInput := options.Format == copyfmt.Binary && (s.protocolOrZero().command || s.protocolOrZero().simple)
	inputColumns := len(b.Insert.Defaults)
	if binaryInput {
		inputColumns = len(b.Relation.Columns)
	}
	for i := range inputColumns {
		if binaryInput {
			// The live descriptor excludes dropped attributes, but includes
			// omitted COPY targets. Resolve each receive provider before that
			// attribute's default planning and before CopyInResponse.
			if err := b.Relation.Columns[i].Usage.Type.CheckBinaryInputDeclaration(); err != nil {
				return err
			}
		}
		if i >= len(b.Insert.Defaults) {
			continue
		}
		expression := b.Insert.Defaults[i]
		if expression == nil {
			continue
		}
		if selected[i] && !options.HasDefault {
			b.Insert.Defaults[i] = nil
			continue
		}
		folded, planErr := dml.FoldDefault(evaluation, b, i, expression, auth.Catalog, view.ValidateExpressionJoinExecution)
		if planErr != nil {
			return planErr
		}
		b.Insert.Defaults[i] = folded
		if constant, ok := folded.(plan.LiteralExpr); ok && constant.Value.IsNull() && view.BindingDefaultOrigin(b, i).Definition.Expression == nil {
			b.Insert.Defaults[i] = nil
		}
	}
	return nil
}

// authorizeCopyInsertLocked revalidates the COPY FROM target and its insert
// privileges, then records the routine authority. It returns the current
// authorization and the target's schema name.
func (s *StatementScope) authorizeCopyInsertLocked(syntax *parser.Copy, b *analyze.Binding, foreign bool) (AuthorizationView, string, error) {
	e := s.Engine()
	var auth AuthorizationView
	err := s.ValidateLockedRelation()
	if err == nil {
		auth, err = e.StatementAuthorizationLocked(s.Op, syntax)
	}
	if err == nil {
		err = auth.CheckColumns(b.Ref, b.Relation, authorization.InsertPrivilege, b.Targets)
		if err == nil && b.SystemAttributeRead {
			err = auth.Check(access.Requirement{Object: b.Ref, Privileges: authorization.SelectPrivilege})
		}
		if err == nil && (len(b.UsedColumns) != 0 || b.SystemAttributeRead || b.WholeRowRead) {
			err = auth.Check(
				access.Requirement{
					Object:        b.Ref,
					Privileges:    authorization.SelectPrivilege,
					Columns:       b.UsedColumns,
					SystemColumns: b.SystemColumns,
					ColumnDemand:  true,
					WholeRow:      b.WholeRowRead,
				},
			)
		}
	}
	if err == nil {
		err = e.VisibilityWriteLocked(s.TxRef)
	}
	if err == nil {
		err = e.CaptureCheckCommentSnapshotLocked(s, b.Relation)
	}
	if err == nil && !foreign {
		err = s.capturePartitionInsertLocked(auth, b.Relation)
	}
	if err != nil {
		return auth, "", err
	}
	schema := auth.Catalog.Get(b.Relation.Namespace()).Name()
	s.RoutineAuth = auth
	e.markTemporaryAccessLocked(s, b.Ref, temporaryOwnAccess)
	return auth, schema, nil
}

// assembleCopyRows reads every input row through cursor. Protocol COPY holds
// the CopyInResponse state while it reads.
func (s *StatementScope) assembleCopyRows(h *statementHost, b analyze.Binding, cursor copyRowCursor, schema string, unique bool) (index.WriteBatch, error) {
	if s.protocolOrZero().command || s.protocolOrZero().simple {
		s.Op.CopyInput.Active.Store(true)
		// CopyInResponse permits immediate frontend cancellation. Install
		// the first-record hold before the first input read sends it.
		s.Op.CopyInput.Decoding.Store(true)
		defer s.Op.StopCopyInput()
	}
	rows, err := dml.AssembleInsertRows(s.Op.Context(), dml.AssembleInsertRowsInput{
		Binding:    b,
		Cursor:     cursor,
		Count:      -1,
		Schema:     schema,
		Input:      s.Input,
		Output:     s.Output,
		Host:       h,
		Unique:     unique,
		Parameters: nil,
		Query:      nil,
		Occurrence: exec.DefaultOccurrence{},
	})
	if err == nil {
		err = s.Op.PendingCopyInputError()
	}
	if err != nil {
		err = cursor.Diagnostic(err)
	}
	return rows, err
}

// insertCopyForeignRows hands the assembled rows to the foreign table's
// provider, firing row AFTER triggers per accepted row where needed.
func (s *StatementScope) insertCopyForeignRows(
	foreign *fdw.Modification,
	h *statementHost,
	b *analyze.Binding,
	rows index.WriteBatch,
	cursor copyRowCursor,
) (int64, error) {
	if err := foreign.Begin(s.Op.Context(), s.foreignWrites()); err != nil {
		return 0, err
	}
	rowByRow := s.needsAfterRow(b.Ref, b.Relation, stored.TriggerInsert)
	accept := func(actual []sqltype.Value) error {
		s.progress.copying.tuples.Processed.Add(1)
		if rowByRow {
			return h.AfterRow(dml.BeforeRow{Relation: b.Ref, Event: dml.BeforeInsert, New: actual})
		}
		return nil
	}
	n, err := foreign.InsertRows(s.Op.Context(), s.foreignWrites(), rows.Values, rowByRow, accept)
	if err != nil {
		return 0, cursor.Diagnostic(err)
	}
	return n, nil
}

func (e *Engine) bindCopyLocked(s *StatementScope, syntax *parser.Copy) (b analyze.Binding, auth AuthorizationView, err error) {
	if err = s.RefreshRelationGrantsLocked(); err != nil {
		return
	}
	auth, err = e.StatementAuthorizationLocked(s.Op, syntax)
	if err != nil {
		return
	}
	s.RoutineAuth = auth
	b.Ref = s.LockedRef
	b.Relation, _ = auth.Catalog.Relation(b.Ref.Address)
	if b.Relation == nil {
		err = ids.ErrCatalogReplaced
		return
	}
	b.Storage = auth.StorageLocked(b.Ref.Address)
	var predicateVisibilitySnapshot bool
	if syntax.Where != nil {
		binder := NewExpressionBinder(s.Op.Context(), e, s.Input, s.Op, nil)
		binder.Query.Auth = &auth
		binder.Target.Relation, binder.Target.Ref = b.Relation, b.Ref
		binder.Target.Name = b.Relation.Name()
		// Read actual pre-generation row values. Generated references are
		// rejected using captured uses before any preflight folding.
		binder.Consumer.CopyWhere = true
		binder.Query.Frame = 1
		namespace := analyze.RelationNamespace(auth.Catalog, b.Relation, b.Ref, analyze.QueryTargetLeaf)
		binder.Query.Namespace = &namespace
		b.Predicate, err = binder.BindBoolean(syntax.Where, analyze.FilterContext, "WHERE")
		if err != nil {
			return
		}
		for _, slot := range binder.Target.Uses {
			if _, generated := b.Relation.ColumnMeta.Generations[b.Relation.Attributes[slot]]; generated {
				record := sqlstate.New("42P10", "generated columns are not supported in COPY FROM WHERE conditions")
				record.Detail = fmt.Sprintf("Column \"%s\" is a generated column.", b.Relation.Columns[slot].Name)
				err = record
				return
			}
		}
		b.UsedColumns, b.Dependencies = binder.Target.Uses, binder.Dependencies
		b.SystemAttributeRead, b.SystemColumns, b.WholeRowRead = binder.Target.SystemAttributeRead, binder.Target.SystemColumns, binder.Target.WholeRowRead
		s.Input = binder.Input
		s.RoutineDependencies = b.Dependencies
		predicateVisibilitySnapshot = binder.Consumer.VisibilitySnapshot
		s.snap.exportRootDemand = s.snap.exportRootDemand || binder.Consumer.ExportRoots
	}
	b.Targets, err = copyfmt.ResolveColumns(b.Relation, syntax.Columns)
	if err != nil {
		return
	}
	privilege := authorization.SelectPrivilege
	if syntax.From {
		privilege = authorization.InsertPrivilege
	}
	err = auth.CheckColumns(b.Ref, b.Relation, privilege, b.Targets)
	if err == nil && b.SystemAttributeRead {
		err = auth.Check(access.Requirement{Object: b.Ref, Privileges: authorization.SelectPrivilege})
	}
	if err == nil && (len(b.UsedColumns) != 0 || b.SystemAttributeRead || b.WholeRowRead) {
		err = auth.Check(
			access.Requirement{
				Object:        b.Ref,
				Privileges:    authorization.SelectPrivilege,
				Columns:       b.UsedColumns,
				SystemColumns: b.SystemColumns,
				ColumnDemand:  true,
				WholeRow:      b.WholeRowRead,
			},
		)
	}
	if err == nil && predicateVisibilitySnapshot {
		// Capture only after target and predicate-column authorization. Retained
		// write recipes may add demand later; their capture cannot replace this
		// statement-owned frontier before predicate preflight.
		err = e.captureVisibilitySnapshotLocked(s)
	}
	return
}

func (e *Engine) initCopyInputLocked(s *StatementScope, b *analyze.Binding, auth AuthorizationView) error {
	binder := NewExpressionBinder(s.Op.Context(), e, s.Input, s.Op, nil)
	binder.Query.Auth = &auth
	binder.Target.InsertTarget = b.Relation
	analyze.BindInsertDefaults(&e.Catalog.Owner, b, auth.Catalog, parser.OverrideSystem)
	if err := binder.CaptureRetainedWriteInput(b.Insert.Defaults, b.Relation.ColumnMeta.Generations, b.Relation.Constraints.Check); err != nil {
		return err
	}
	s.Input = binder.Input
	s.snap.exportRootDemand = s.snap.exportRootDemand || binder.Consumer.ExportRoots
	s.installExportDemand(b)
	if binder.Consumer.VisibilitySnapshot {
		if err := e.captureVisibilitySnapshotLocked(s); err != nil {
			return err
		}
	}
	for _, target := range b.Targets {
		var err error
		usage := b.Relation.Columns[target].Usage
		if usage.Type.ContainsRegclass() && s.Input.Regclass == nil {
			s.Input.Regclass, err = captureRegclassInput(auth)
		}
		if err == nil && (usage.Type.ContainsRegtype() || usage.Type.ContainsRegproc()) && s.Input.Regtype == nil {
			s.Input.Regtype, err = CaptureRegtypeInput(auth, s.Op)
		}
		if err == nil && usage.Type.ContainsRegrole() && s.Input.Regrole == nil {
			s.Input.Regrole = regobj.RoleInput{Roles: auth.Roles}
		}
		if err == nil && usage.Type.ContainsOperatorAlias() && s.Input.Operator == nil {
			s.Input.Operator, err = captureOperatorInput(auth, s.Op)
		}
		if err == nil && usage.Type.ContainsRegproc() && s.Input.Regproc == nil {
			s.Input.Regproc, err = CaptureRoutineInput(auth, s.Input.Regtype.(regobj.TypeInput))
		}
		if err == nil && usage.Type.ContainsRegObject() && (s.Input.Regcollation == nil || s.Input.Regnamespace == nil) {
			var input regobj.ObjectInput
			input, err = captureRegObjectInput(auth)
			if err == nil {
				s.Input.Regcollation, s.Input.Regnamespace = input, input
			}
		}
		if err == nil && usage.Type.ContainsRegTS() && s.Input.RegTS == nil {
			s.Input.RegTS, err = CaptureRegTSInput(auth)
		}
		if err == nil {
			err = binder.CaptureTypeDiagnosticInput(usage.Type)
		}
		if err != nil {
			return err
		}
	}
	if binder.Input.ACLItem != nil {
		s.Input.ACLItem = binder.Input.ACLItem
	}
	if binder.Input.FTS != nil {
		s.Input.FTS = binder.Input.FTS
	}
	if binder.Input.TypeDiagnosticName != nil {
		s.Input.TypeDiagnosticName = binder.Input.TypeDiagnosticName
	}
	return nil
}
func (s *StatementScope) copyTableRows(b analyze.Binding, auth AuthorizationView) (*exec.FinalRows, error) {
	e := s.Engine()
	e.Mu.Lock()
	view, err := s.acquireDataViewLocked(e, b.Ref)
	if err == nil {
		e.markTemporaryAccessLocked(s, b.Ref, temporaryOwnAccess)
	}
	e.Mu.Unlock()
	if err != nil {
		return nil, err
	}
	source, err := exec.CapturePrefix(view, b.Ref)
	if err != nil {
		return nil, err
	}
	e.Mu.Lock()
	e.initializeTemporarySourceLocked(s, source)
	e.Mu.Unlock()
	borrowQueryAuthority(source, s)
	if err = exec.SelectQuerySources(s.Op.Context(), source); err != nil {
		return nil, err
	}
	schema := make([]catalog.Column, len(b.Targets))
	for i, target := range b.Targets {
		schema[i] = b.Relation.Columns[target]
	}
	rows := exec.NewFinalRows(schema, source.Count())
	rows.Source = source
	rows.Slots = b.Targets
	rows.Output = s.Output
	if err = e.captureRegclassOutput(s.Op, rows); err != nil {
		rows.Close()
		return nil, err
	}
	return rows, nil
}
