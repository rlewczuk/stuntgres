package core

import (
	"errors"
	"fmt"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func syncCharacteristics(t *session.TransactionOwner) {
	settings := t.Session.Settings
	settings.Mu.Lock()
	settings.CurrentIsolation = session.IsolationText(t.Isolation)
	settings.CurrentReadOnly = t.ReadOnly
	settings.CurrentDeferrable = t.Deferrable
	settings.Mu.Unlock()
	e := EngineOf(t.Session)
	e.Mu.Lock()
	defer e.Mu.Unlock()
	if !t.SnapshotSet && (t.State == session.TxActive || t.State == session.TxImplicit) {
		e.enrollSerializableLocked(t.Ref, t.Isolation)
	}
}
func assignModes(t *session.TransactionOwner, modes []parser.TransactionMode) error {
	if err := t.AssignModes(modes); err != nil {
		return err
	}
	syncCharacteristics(t)
	return nil
}

func (e *Engine) applyCurrentCharacteristic(op *session.Operation, d settings.Definition, input *string) (string, error) {
	if input == nil {
		return "", sqlstate.New("0A000", fmt.Sprintf(`parameter "%s" cannot be reset`, d.Name))
	}
	value, err := d.Parse(*input)
	if err != nil {
		return "", err
	}
	if op.Restricted != nil {
		if err := op.AssignInvocationModes([]parser.TransactionMode{session.CharacteristicMode(d.Name, d.Format(value))}); err != nil {
			return "", err
		}
		result, _ := op.Setting(d.Name)
		return result, nil
	}
	t := op.Session.Transactions
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if err := e.endPreflight(op); err != nil {
		return "", err
	}
	mode := session.CharacteristicMode(d.Name, d.Format(value))
	if err := assignModes(t, []parser.TransactionMode{mode}); err != nil {
		return "", err
	}
	return t.Characteristic(d.Name), nil
}
func (s *StatementScope) executeCharacteristics(stmt *parser.TransactionCharacteristics, count int) (Result, error) {
	if count != 0 {
		return Result{}, errors.New("stuntgres: transaction characteristics take no arguments")
	}
	if err := parallelSettingCommandEligibility(s.executionContext(), stmt); err != nil {
		return Result{}, err
	}
	e, t := s.Engine(), s.Owner
	if !s.Op.CommandAdmission {
		s.Op.SnapshotNoticeThreshold()
	}
	if stmt.Session {
		for _, mode := range stmt.Modes {
			name, value := session.SessionCharacteristicSetting(mode)
			e.Mu.Lock()
			d := e.Settings.Definitions()[name]
			e.Mu.Unlock()
			if _, err := e.applySetting(s.executionContext(), s.Op, s.Op.EffectiveSettings(), d, &value, session.SettingSet, ""); err != nil {
				return Result{}, err
			}
		}
		s.CompleteUtility()
		return Result{}, nil
	}
	if s.Op.Restricted != nil && stmt.Snapshot == nil {
		err := s.Op.AssignInvocationModes(stmt.Modes)
		if err == nil {
			s.CompleteUtility()
		}
		return Result{}, err
	}
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if err := e.endPreflight(s.Op); err != nil {
		return Result{}, err
	}
	if !t.InTransactionBlock() && s.invocation.depth == 0 {
		s.Op.EmitNotice(
			session.LevelWarning,
			sqlstate.Error{Severity: "WARNING", SeverityUnlocalized: "WARNING", Code: "25P01", Message: "SET TRANSACTION can only be used in transaction blocks"},
		)
	}
	if stmt.Snapshot != nil {
		err := s.importSnapshot(*stmt.Snapshot)
		if err == nil {
			s.CompleteUtility()
		}
		return Result{}, err
	}
	err := assignModes(t, stmt.Modes)
	if err == nil {
		s.CompleteUtility()
	}
	return Result{}, err
}

// Analysis can establish a transaction-stable snapshot, but RC analysis must
// not select the later command's execution frontier.
func (s *StatementScope) snapshotAnalysisPhase(stmt parser.Statement) error {
	if !s.Owner.Isolation.Stable() {
		return nil
	}
	return s.snapshotPhase(stmt)
}

// Most utilities enter before internal execution waits. CTAS first acquires
// its analysis-time source grants; ordinary RC queries also capture after grants.
func (s *StatementScope) snapshotExecutionAdmission(stmt parser.Statement) error {
	switch command := stmt.(type) {
	case *parser.CreateQueryTable:
		// Parser analysis acquires CTAS/MVAS source locks before the utility
		// executor/event snapshot. Keep stable analysis, but no early RC cut.
		return s.snapshotAnalysisPhase(stmt)
	case *parser.RefreshMaterializedView:
		return s.snapshotRefreshPhase(command)
	default:
		return s.snapshotAnalysisPhase(stmt)
	}
}

func (s *StatementScope) snapshotPhase(stmt parser.Statement) error {
	traits := session.StatementTraits(stmt)
	if !traits.SnapshotStatement {
		return nil
	}
	previous := s.snap.targetAdmission
	s.snap.targetAdmission = traits.SnapshotTargetAdmission
	defer func() { s.snap.targetAdmission = previous }()
	return s.snapshotDataPhaseForUtility(stmt)
}

// Fastpath has no SQL AST but obtains the same transaction snapshot before
// reading its function identity or invoking argument/result codecs.
func (s *StatementScope) snapshotDataPhase() error {
	return s.snapshotDataPhaseForUtility(nil)
}

func (s *StatementScope) snapshotDataPhaseForUtility(statement parser.Statement) error {
	t, e := s.Owner, s.Engine()
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if err := s.AcquireSerializableSnapshot(); err != nil {
		return err
	}
	if t.SnapshotSet && !t.NeedsSnapshotProjection(t.Roots) && s.snap.current != nil {
		return nil
	}
	sess := s.Op.Session
	e.Mu.Lock()
	if refresh, ok := statement.(*parser.RefreshMaterializedView); ok {
		s.installRefreshExportDemandLocked(refresh)
	}
	s.installUtilityEventExportDemandLocked(statement)
	sess.Mu.Lock()
	pending, done, err := s.captureUtilitySnapshotLocked()
	sess.Mu.Unlock()
	e.Mu.Unlock()
	if err != nil || done {
		return err
	}
	// Raw roots remain the committed authority. Dense private projections are
	// prepared outside metadata locks and attached only after final admission.
	projected, err := session.ProjectPrivateSnapshotRoots(s.Op.Context(), pending.catalog, pending.roots)
	if err != nil {
		return err
	}
	e.Mu.Lock()
	sess.Mu.Lock()
	err = s.utilitySnapshotCurrentLocked()
	if err == nil {
		t.Catalog = projected
		t.Roots, t.Frontier = pending.roots, pending.frontier
		t.SequenceCatalog = pending.sequenceCatalog
		t.SnapshotSet = true
		err = e.captureStatementSnapshotLocked(s)
	}
	sess.Mu.Unlock()
	e.Mu.Unlock()
	return err
}

// utilitySnapshot is the committed snapshot of a utility statement that still
// needs its dense private projection, prepared outside metadata locks.
type utilitySnapshot struct {
	roots           map[ids.ObjectAddress]visibility.Root
	frontier        ids.CommitSeq
	sequenceCatalog *catalog.State
	catalog         *session.Journal
}

// utilitySnapshotCurrentLocked publishes the operation and fences the
// transaction's incarnation. Engine.Mu and the session mutex are held.
func (s *StatementScope) utilitySnapshotCurrentLocked() error {
	t, e := s.Owner, s.Engine()
	if err := PublishOperationLocked(e, s.Op); err != nil {
		return err
	}
	if t.Ref != s.TxRef || t.Ref.Epoch() != e.Catalog.State.Epoch() {
		return ids.ErrCatalogReplaced
	}
	return nil
}

// captureUtilitySnapshotLocked takes the transaction snapshot of a utility
// statement. done reports that the snapshot needed no projection and is set;
// otherwise the caller projects the returned roots. Engine.Mu and the session
// mutex are held.
func (s *StatementScope) captureUtilitySnapshotLocked() (utilitySnapshot, bool, error) {
	t, e := s.Owner, s.Engine()
	if err := s.utilitySnapshotCurrentLocked(); err != nil {
		return utilitySnapshot{}, false, err
	}
	if !t.SnapshotSet && t.Isolation.Stable() {
		if _, err := e.VisibilitySnapshotLocked(t.Ref, false); err != nil {
			return utilitySnapshot{}, false, err
		}
		if err := e.retainTransactionSnapshotLocked(t); err != nil {
			return utilitySnapshot{}, false, err
		}
	}
	roots, frontier := t.Roots, t.Frontier
	sequenceCatalog := t.SequenceCatalog
	if !t.NeedsSnapshotProjection(roots) {
		t.Roots, t.Frontier = roots, frontier
		t.SequenceCatalog = sequenceCatalog
		t.SnapshotSet = true
		return utilitySnapshot{}, true, e.captureStatementSnapshotLocked(s)
	}
	return utilitySnapshot{roots: roots, frontier: frontier, sequenceCatalog: sequenceCatalog, catalog: t.Catalog}, false, nil
}

// captureStatementSnapshotLocked installs the command's immutable public value
// and tuple frontier together. Engine.mu is held, and stable owner acquisition
// (including any SSI safe-snapshot wait) has already completed.
func (e *Engine) captureStatementSnapshotLocked(s *StatementScope) error {
	if s.snap.current != nil {
		return nil
	}
	t := s.Owner
	if t.Isolation.Stable() {
		if !t.SnapshotSet || t.CurrentSnapshot == nil {
			return sqlstate.New("55000", "no active transaction snapshot")
		}
		s.snap.current, s.snap.frontier = t.CurrentSnapshot, t.Frontier
		e.advertiseActivitySnapshotLocked(t.Ref, s.snap.current)
		if s.snap.exportRootDemand {
			s.snap.exportCapture = &exportedSnapshot{
				roots:    t.Roots,
				catalog:  t.SequenceCatalog,
				frontier: t.Frontier,
				snapshot: t.CurrentSnapshot,
				xmin:     e.Visibility.Entries[t.Ref].Xmin,
			}
		}
		return nil
	}
	snapshot, err := e.Visibility.CurrentSnapshotLocked(t.Ref)
	if err != nil {
		return err
	}
	s.snap.current, s.snap.frontier = snapshot, e.Visibility.CommitSeq()
	e.advertiseActivitySnapshotLocked(t.Ref, snapshot)
	if s.snap.exportRootDemand {
		xmin, err := e.Visibility.SnapshotLocked(t.Ref, false)
		if err != nil {
			return err
		}
		s.snap.exportCapture = &exportedSnapshot{
			roots:    session.CommittedRoots(e.Catalog.State, &e.Storage),
			catalog:  e.Catalog.State,
			frontier: s.snap.frontier,
			snapshot: snapshot,
			xmin:     xmin,
		}
	}
	s.retainSnapshotTargetRootsLocked(e)
	// RC retains the command pair and admitted target roots, not transaction-wide
	// roots. Snapshot acquisition closes the transaction-characteristics window.
	t.SnapshotSet = true
	return nil
}

// MaintenanceSnapshotCheckpoint saves the caller's lexical snapshot pair and
// its provenance without retaining transaction or view state.
type MaintenanceSnapshotCheckpoint struct {
	current          *sqltype.Snapshot
	frontier         ids.CommitSeq
	maintenancePhase bool
}

// PushMaintenanceSnapshotLocked installs an active snapshot for maintenance
// expressions and returns the matching tuple frontier. Engine.Mu is held.
// The pair belongs only to statement scratch, not the transaction owner.
func (s *StatementScope) PushMaintenanceSnapshotLocked() (ids.CommitSeq, MaintenanceSnapshotCheckpoint, error) {
	e := s.Engine()
	snapshot, err := e.Visibility.CurrentSnapshotLocked(s.TxRef)
	if err != nil {
		return 0, MaintenanceSnapshotCheckpoint{}, err
	}
	frontier := e.Visibility.CommitSeq()
	previous := MaintenanceSnapshotCheckpoint{s.snap.current, s.snap.frontier, s.snap.maintenancePhase}
	s.snap.current, s.snap.frontier, s.snap.maintenancePhase = snapshot, frontier, true
	return frontier, previous, nil
}

// Restore reinstalls the caller's lexical snapshot without advertising it.
func (c MaintenanceSnapshotCheckpoint) Restore(s *StatementScope) {
	s.snap.current, s.snap.frontier, s.snap.maintenancePhase = c.current, c.frontier, c.maintenancePhase
}

// retainTransactionSnapshotLocked selects all stable owner state in one
// Engine.mu window. SSI uses the same acquisition for each safe candidate;
// SnapshotSet is installed only after that candidate/projection is accepted.
func (e *Engine) retainTransactionSnapshotLocked(t *session.TransactionOwner) error {
	snapshot, err := e.Visibility.CurrentSnapshotLocked(t.Ref)
	if err != nil {
		return err
	}
	t.CurrentSnapshot, t.Frontier = snapshot, e.Visibility.CommitSeq()
	t.Roots, t.SequenceCatalog = session.CommittedRoots(e.Catalog.State, &e.Storage), e.Catalog.State
	ownerExtensionOf(t).largeObjectBase = e.Catalog.State
	return nil
}

// Parallel execution prohibits reached writes even when support declarations
// claim SAFE. Unlike transaction read-only mode, TEMP writes are not exempt,
// and backend-local utility state need not be synchronized with workers.
// Keep the released utility permission boundary here, separate from ModifyingTag's
// read-only-transaction meaning, before ordinary command lookup and effects.
func (s *StatementScope) parallelExecutionEligibility(stmt parser.Statement) error {
	if !exec.InParallelOperation(s.executionContext()) {
		return nil
	}
	tag := session.StatementTraits(stmt).ModifyingTag()
	switch command := stmt.(type) {
	case *parser.Set, *parser.Reset, *parser.TransactionCharacteristics, *parser.RoleSelection, *parser.SessionAuthorization,
		*parser.PrepareSQL, *parser.ExecuteSQL, *parser.DeallocateSQL, *parser.Discard,
		*parser.DeclareCursor, *parser.FetchCursor, *parser.CloseCursor,
		*parser.Listen, *parser.Unlisten, *parser.Notify, *parser.SetConstraints,
		*parser.Load, *parser.SecurityLabel, *parser.Vacuum, *parser.Cluster, *parser.Analyze:
		// REL_18_6 utility.c denies these utilities parallel-mode permission.
		// DO and SHOW remain allowed; commands reached inside DO check here.
		tag = RoutineCommandTag(stmt)
	case *parser.Copy:
		if command.From {
			// Parallel utility diagnostics use COPY, not the read-only COPY FROM tag.
			tag = RoutineCommandTag(stmt)
		}
	case *parser.LockTable:
		if command.Mode > parser.LockRowExclusive {
			tag = RoutineCommandTag(stmt)
		}
	case *parser.TransactionControl:
		switch command.Kind {
		case parser.KindPrepareTransaction, parser.KindCommitPrepared, parser.KindRollbackPrepared:
			tag = RoutineCommandTag(stmt)
		}
	}
	if tag != "" {
		return sqlstate.New("25000", "cannot execute "+tag+" during a parallel operation")
	}
	return nil
}

func (s *StatementScope) readOnlyUtilityEligibility(stmt parser.Statement) error {
	if session.StatementTraits(stmt).ReadOnlyExempt {
		return nil
	}
	t := s.Owner
	t.Mu.Lock()
	defer t.Mu.Unlock()
	return session.ReadOnlyRefusal(stmt, s.Op.EffectiveReadOnly())
}

// Concurrent utility guards distinguish the initial physical extended
// transaction from a real block even after entering a nested routine.
func (s *StatementScope) concurrentUtilityEligibility(command, subtransactionLabel string) error {
	t := s.Owner
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if t.InBlock() && !(t.State == session.TxImplicit && s.invocation.initialExtended) {
		return sqlstate.New("25001", command+" cannot run inside a transaction block")
	}
	for _, mark := range t.Savepoints {
		if mark.Internal {
			return sqlstate.New("25001", command+" cannot run inside a "+subtransactionLabel)
		}
	}
	if s.invocation.depth != 0 {
		return sqlstate.New("25001", command+" cannot be executed from a function")
	}
	return nil
}

func (s *StatementScope) executionEligibility(stmt parser.Statement) error {
	if !session.StatementTraits(stmt).ExplicitUtility ||
		session.StatementTraits(stmt).TransactionalSchemaUtility ||
		transactionalIndexMaintenance(stmt) ||
		transactionalRoleUtility(stmt) ||
		s.partitionIndexTransaction(stmt) {
		return nil
	}
	if index, ok := stmt.(*parser.CreateIndex); ok && index.Concurrent.Character == 0 {
		return nil
	}
	t := s.Owner
	t.Mu.Lock()
	defer t.Mu.Unlock()
	switch stmt.(type) {
	case *parser.CreateDatabaseStmt, *parser.DropDatabaseStmt:
		return session.ExplicitUtilityRefusal(stmt, t.State, s.InOutsideBlockUtilityBlock())
	case *parser.CreateIndex:
		// SQL EXECUTE can unwrap a wire definition here. Only a portal whose
		// own body is the concurrent CREATE gets first-Execute admission.
		if portal := s.protocolOrZero().execute; portal != nil && portal.Entry.Body == stmt {
			return session.ExplicitUtilityRefusal(stmt, t.State, s.InOutsideBlockUtilityBlock())
		}
	}
	return session.ExplicitUtilityRefusal(stmt, t.State, t.InBlock())
}

// DROP INDEX applies its concurrent block guard during acquisition, after
// ddl_command_start. CREATE and REINDEX retain their own admission boundaries.
func transactionalIndexMaintenance(stmt parser.Statement) bool {
	switch s := stmt.(type) {
	case *parser.DropIndex:
		return true
	case *parser.AlterIndex:
		return s.Action == parser.AlterIndexActionRename || s.Action == parser.AlterIndexActionSet || s.Action == parser.AlterIndexActionReset
	case *parser.Reindex:
		return true
	}
	return false
}

func transactionalRoleUtility(stmt parser.Statement) bool {
	switch stmt.(type) {
	case *parser.CreateRole,
		*parser.AlterRole,
		*parser.RenameRole,
		*parser.AlterRoleSettings,
		*parser.AlterDatabaseSettings,
		*parser.DropRole,
		*parser.RoleMembership,
		*parser.SessionAuthorization:
		return true
	}
	return false
}
